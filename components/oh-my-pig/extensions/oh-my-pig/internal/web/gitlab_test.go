package web

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// gitlabFake routes every request through fn and records it. It is the shared
// client's transport, with the production redirect policy.
type gitlabFake struct {
	mu       sync.Mutex
	requests []*http.Request
	fn       func(req *http.Request) (status int, contentType, body string, location string)
}

func (f *gitlabFake) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.mu.Unlock()
	status, contentType, body, location := f.fn(req)
	header := http.Header{"Content-Type": []string{contentType}}
	if location != "" {
		header.Set("Location", location)
	}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func (f *gitlabFake) urls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.requests))
	for i, req := range f.requests {
		out[i] = req.URL.String()
	}
	return out
}

func gitlabRun(t *testing.T, token, target string, fn func(req *http.Request) (int, string, string, string)) (*scraperResult, *gitlabFake) {
	t.Helper()
	for _, name := range gitlabTokenEnvVars {
		t.Setenv(name, "")
	}
	t.Setenv("GITLAB_TOKEN", token)
	prevGlab := runGlab
	runGlab = func(time.Duration, ...string) (string, bool) { return "", false }
	t.Cleanup(func() { runGlab = prevGlab })
	fake := &gitlabFake{fn: fn}
	client := &http.Client{Transport: fake, CheckRedirect: checkSafeRedirect}
	return runSiteScrapers(context.Background(), client, target), fake
}

func jsonReply(body string) (int, string, string, string) { return 200, "application/json", body, "" }
func textReply(body string) (int, string, string, string) { return 200, "text/plain", body, "" }

const (
	gitlabProject    = "https://gitlab.com/group/project"
	gitlabProjectAPI = "https://gitlab.com/api/v4/projects/group%2Fproject"
	gitlabRepoAPI    = "https://gitlab.com/api/v4/projects/42/repository"
)

// upstream: crates/web/src/sites/gitlab.rs: "repository_routes_read_metadata_tree_or_raw_file"
func TestGitLabRepositoryRoutes(t *testing.T) {
	repo, _ := gitlabRun(t, "", gitlabProject, func(req *http.Request) (int, string, string, string) {
		if req.URL.String() == gitlabProjectAPI {
			return jsonReply(`{"name":"Project","description":"A widget","star_count":1500,"forks_count":7,"open_issues_count":3,"visibility":"public","default_branch":"main","topics":["widgets"],"created_at":"2026-10-01T10:00:00Z","last_activity_at":"2026-10-02T10:00:00Z","readme_url":"https://gitlab.com/group/project/-/raw/main/README.md"}`)
		}
		if got := req.URL.String(); got != gitlabProject+"/-/raw/main/README.md" {
			t.Errorf("readme request = %s", got)
		}
		return textReply("Setup instructions")
	})
	if repo == nil || repo.method != "gitlab-repo" {
		t.Fatalf("repo = %+v", repo)
	}
	if !strings.Contains(repo.content, "**Stars:** 1.5K · **Forks:** 7 · **Issues:** 3") || !strings.Contains(repo.content, "## README\n\nSetup instructions") ||
		!strings.Contains(repo.content, "**Created:** 2026-10-01 · **Last Activity:** 2026-10-02") {
		t.Fatalf("repo markdown:\n%s", repo.content)
	}

	for path, heading := range map[string]string{"": "/", "/src/lib": "src/lib"} {
		tree, _ := gitlabRun(t, "", gitlabProject+"/-/tree/main"+path, func(req *http.Request) (int, string, string, string) {
			if req.URL.String() == gitlabProjectAPI {
				return jsonReply(`{"id":42}`)
			}
			if want := gitlabRepoAPI + "/tree?ref=main&path=" + strings.TrimPrefix(path, "/") + "&per_page=100"; req.URL.String() != want {
				t.Errorf("tree request = %s, want %s", req.URL, want)
			}
			return jsonReply(`[{"type":"blob","name":"lib.rs"},{"type":"tree","name":"widgets"}]`)
		})
		want := "# Directory: " + heading + "\n\n**Ref:** main\n\n## Directories (1)\n\n- 📁 widgets/\n\n## Files (1)\n\n- 📄 lib.rs\n"
		if tree == nil || tree.method != "gitlab-tree" || tree.content != want {
			t.Fatalf("tree %q = %+v", path, tree)
		}
	}

	file, _ := gitlabRun(t, "", gitlabProject+"/-/blob/main/src/lib.rs", func(req *http.Request) (int, string, string, string) {
		if req.URL.String() == gitlabProjectAPI {
			return jsonReply(`{"id":42}`)
		}
		if want := gitlabRepoAPI + "/files/src%2Flib.rs/raw?ref=main"; req.URL.String() != want {
			t.Errorf("file request = %s, want %s", req.URL, want)
		}
		return textReply("pub mod widgets;")
	})
	if file == nil || file.method != "gitlab-raw" || file.content != "pub mod widgets;" {
		t.Fatalf("file = %+v", file)
	}
}

// upstream: crates/web/src/sites/gitlab.rs: "discussion_routes_render_state_and_html_descriptions"
func TestGitLabDiscussionRoutes(t *testing.T) {
	for _, tc := range [][3]string{{"issues", "gitlab-issue", "Issue #1"}, {"merge_requests", "gitlab-mr", "MR !1"}} {
		kind := tc[0]
		done, _ := gitlabRun(t, "", gitlabProject+"/-/"+kind+"/1", func(req *http.Request) (int, string, string, string) {
			if req.URL.String() == gitlabProjectAPI {
				return jsonReply(`{"id":42}`)
			}
			if want := "https://gitlab.com/api/v4/projects/42/" + kind + "/1"; req.URL.String() != want {
				t.Errorf("request = %s, want %s", req.URL, want)
			}
			return jsonReply(`{"title":"Add frobnication","description":"<p>This <strong>frobnicates</strong> the widget.</p>","state":"opened","author":{"name":"Ada","username":"ada"},"labels":["widgets"],"created_at":"2026-10-01T10:00:00Z","updated_at":"2026-10-02T10:00:00Z","upvotes":1,"downvotes":0,"user_notes_count":2,"assignees":[{"name":"Ada"}],"draft":true,"source_branch":"feat/frob","target_branch":"main","merge_status":"can_be_merged"}`)
		})
		if done == nil || done.method != tc[1] {
			t.Fatalf("%s = %+v", kind, done)
		}
		md := done.content
		for _, want := range []string{"# " + tc[2] + ": Add frobnication\n\n", "**State:** OPENED · **Author:** Ada (@ada)", "**Labels:** widgets\n**Assignees:** Ada", "## Description\n\nThis **frobnicates** the widget."} {
			if !strings.Contains(md, want) {
				t.Fatalf("%s markdown lacks %q:\n%s", kind, want, md)
			}
		}
		if kind == "merge_requests" {
			for _, want := range []string{"**[DRAFT]** **State:** OPENED", "**Branch:** feat/frob → main", "**Merge Status:** can_be_merged · **Upvotes:** 1"} {
				if !strings.Contains(md, want) {
					t.Fatalf("mr markdown lacks %q:\n%s", want, md)
				}
			}
		} else if strings.Contains(md, "**Branch:**") {
			t.Fatalf("issue shows a branch:\n%s", md)
		}
	}
}

// upstream: crates/web/src/sites/gitlab.rs: "nested_group_projects_and_their_readme_read_through_the_authenticated_api"
func TestGitLabNestedGroupsReadThroughAuthenticatedAPI(t *testing.T) {
	const nested = "https://gitlab.com/org/team/app"
	const nestedAPI = "https://gitlab.com/api/v4/projects/org%2Fteam%2Fapp"
	repo, fake := gitlabRun(t, "secret", nested, func(req *http.Request) (int, string, string, string) {
		if got := req.Header.Get("Authorization"); got != "Bearer secret" {
			t.Errorf("%s: Authorization = %q", req.URL, got)
		}
		if req.URL.String() == nestedAPI {
			return jsonReply(`{"id":9,"name":"App","visibility":"private","default_branch":"main","web_url":"` + nested + `","readme_url":"` + nested + `/-/blob/main/docs/README.md"}`)
		}
		return textReply("Private setup")
	})
	want := []string{nestedAPI, "https://gitlab.com/api/v4/projects/9/repository/files/docs%2FREADME.md/raw?ref=main"}
	if got := fake.urls(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	if repo == nil || !strings.Contains(repo.content, "## README\n\nPrivate setup") {
		t.Fatalf("repo = %+v", repo)
	}
}

// upstream: crates/web/src/sites/gitlab.rs: "readme_refs_and_paths_with_escapes_are_encoded_once_for_the_api"
func TestGitLabReadmeEscapesEncodedOnce(t *testing.T) {
	_, fake := gitlabRun(t, "secret", gitlabProject, func(req *http.Request) (int, string, string, string) {
		if req.URL.String() == gitlabProjectAPI {
			return jsonReply(`{"id":42,"name":"Project","default_branch":"release#2026","web_url":"` + gitlabProject + `","readme_url":"` + gitlabProject + `/-/blob/release%232026/docs/100%25%20done/README.md"}`)
		}
		if got := req.Header.Get("Authorization"); got != "Bearer secret" {
			t.Errorf("readme Authorization = %q", got)
		}
		return textReply("x")
	})
	want := "https://gitlab.com/api/v4/projects/42/repository/files/docs%2F100%25%20done%2FREADME.md/raw?ref=release%232026"
	if got := fake.urls(); len(got) != 2 || got[1] != want {
		t.Fatalf("requests = %v, want second %s", got, want)
	}
}

// The token belongs to gitlab.com's API and goes nowhere else.
// upstream: crates/web/src/sites/gitlab.rs: "readme_outside_the_project_is_fetched_without_the_token"
func TestGitLabTokenIsOnlySentToTheGitLabAPI(t *testing.T) {
	// 1. A readme_url on another host, or on gitlab.com outside the API, gets no token.
	for _, readme := range []string{
		"https://elsewhere.example/README.md",
		"https://gitlab.com.evil.example/api/v4/projects/42/x",
		"http://gitlab.com/api/v4/projects/42/repository/files/README.md/raw",
		"https://gitlab.com/other/project/-/raw/main/README.md",
		"https://user@gitlab.com/api/v4/projects/42/x",
	} {
		seen := false
		gitlabRun(t, "secret", gitlabProject, func(req *http.Request) (int, string, string, string) {
			if req.URL.String() == gitlabProjectAPI {
				return jsonReply(`{"id":42,"name":"Project","default_branch":"main","web_url":"` + gitlabProject + `","readme_url":"` + readme + `"}`)
			}
			seen = true
			// The net/http client derives a Basic header from URL userinfo; the
			// GitLab token itself must not appear.
			if got := req.Header.Get("Authorization"); strings.Contains(got, "Bearer") || strings.Contains(got, "secret") {
				t.Errorf("%s received Authorization %q", req.URL, got)
			}
			return textReply("x")
		})
		if !seen {
			t.Errorf("%s was not fetched", readme)
		}
	}

	// 2. A redirect from the API to another origin drops the token.
	leaked := ""
	gitlabRun(t, "secret", gitlabProject+"/-/blob/main/a.txt", func(req *http.Request) (int, string, string, string) {
		switch {
		case req.URL.String() == gitlabProjectAPI:
			return jsonReply(`{"id":42}`)
		case req.URL.Host == "gitlab.com":
			return 302, "text/plain", "", "https://storage.example/a.txt"
		default:
			leaked = req.Header.Get("Authorization")
			return textReply("x")
		}
	})
	if leaked != "" {
		t.Errorf("redirect target received Authorization %q", leaked)
	}

	// 3. Other hosts are not GitLab: no handler, no token lookup.
	for _, target := range []string{"https://gitlab.com.evil.example/group/project", "https://gitlab.example.com/group/project", "https://evil.example/gitlab.com/group/project"} {
		u, _ := url.Parse(target)
		if _, ok := parseGitlabURL(u); ok {
			t.Errorf("%s handled as gitlab.com", target)
		}
	}
	if gitlabTokenAllowed(mustURL("https://gitlab.com/group/project")) {
		t.Error("token allowed outside /api/v4/")
	}

	// 4. The request helper itself refuses to attach the token off the API origin,
	// whatever its caller passes.
	for target, want := range map[string]bool{
		"https://gitlab.com/api/v4/projects/42":             true,
		"https://GITLAB.com/api/v4/projects/42":             true,
		"https://gitlab.com/group/project/-/raw/main/x":     false,
		"http://gitlab.com/api/v4/projects/42":              false,
		"https://gitlab.com:8443/api/v4/projects/42":        false,
		"https://gitlab.com.evil.example/api/v4/projects/1": false,
		"https://evil.example/api/v4/projects/1":            false,
	} {
		fake := &gitlabFake{fn: func(*http.Request) (int, string, string, string) { return textReply("x") }}
		gitlabGet(context.Background(), &http.Client{Transport: fake, CheckRedirect: checkSafeRedirect}, target, "secret", false)
		if got := fake.requests[0].Header.Get("Authorization") == "Bearer secret"; got != want {
			t.Errorf("%s: token sent = %v, want %v", target, got, want)
		}
	}
}

func mustURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	return u
}

// upstream: crates/web/src/sites/gitlab.rs: "unsupported_urls_and_api_failures_fall_through"
func TestGitLabUnsupportedURLsAndFailuresFallThrough(t *testing.T) {
	for _, path := range []string{"/-/blob/main", "/-/issues/not-an-id", "/-/issues/1/edit", "/-/wikis/home"} {
		res, fake := gitlabRun(t, "", gitlabProject+path, func(*http.Request) (int, string, string, string) {
			return 500, "text/plain", "", ""
		})
		if res != nil || len(fake.urls()) != 0 {
			t.Errorf("%s: res=%+v requests=%v", path, res, fake.urls())
		}
	}
	if res, _ := gitlabRun(t, "", gitlabProject, func(*http.Request) (int, string, string, string) { return 503, "text/plain", "", "" }); res != nil {
		t.Errorf("503 produced %+v", res)
	}
	res, _ := gitlabRun(t, "", gitlabProject+"/-/issues/1", func(req *http.Request) (int, string, string, string) {
		if req.URL.String() == gitlabProjectAPI {
			return jsonReply(`{"id":42}`)
		}
		return 404, "text/plain", "", ""
	})
	if res != nil {
		t.Errorf("404 produced %+v", res)
	}
}

// upstream: packages/coding-agent/src/utils/gitlab.ts (resolveGitlabApiToken, lookupGlabToken)
func TestResolveGitlabAPIToken(t *testing.T) {
	for _, name := range gitlabTokenEnvVars {
		t.Setenv(name, "")
	}
	prev := runGlab
	t.Cleanup(func() { runGlab = prev })

	// An env token wins and glab is not run.
	t.Setenv("GITLAB_ACCESS_TOKEN", " from-env ")
	runGlab = func(time.Duration, ...string) (string, bool) { t.Error("glab run despite env token"); return "", false }
	if got := resolveGitlabAPIToken(context.Background(), gitlabHost, time.Second); got != "from-env" {
		t.Fatalf("env token = %q", got)
	}
	t.Setenv("GITLAB_ACCESS_TOKEN", "")

	// glab's login, refreshed first when near expiry; every call names the host.
	var mu sync.Mutex
	var calls []string
	expiry := time.Now().Add(30 * time.Second).UTC().Format(time.RFC3339)
	runGlab = func(_ time.Duration, args ...string) (string, bool) {
		mu.Lock()
		calls = append(calls, strings.Join(args, " "))
		mu.Unlock()
		switch args[0] + " " + args[1] {
		case "config get":
			if args[2] == "oauth2_expiry_date" {
				return expiry + "\n", true
			}
			return "glab-token\n", true
		}
		return "", true
	}
	if got := resolveGitlabAPIToken(context.Background(), gitlabHost, 5*time.Second); got != "glab-token" {
		t.Fatalf("glab token = %q", got)
	}
	want := []string{"config get oauth2_expiry_date --host gitlab.com", "api --hostname gitlab.com version", "config get token --host gitlab.com"}
	if strings.Join(calls, "|") != strings.Join(want, "|") {
		t.Fatalf("glab calls = %v, want %v", calls, want)
	}

	// A token far from expiry is not refreshed.
	calls, expiry = nil, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	resolveGitlabAPIToken(context.Background(), gitlabHost, 5*time.Second)
	if len(calls) != 2 {
		t.Fatalf("unexpected refresh: %v", calls)
	}

	// A slow lookup means no token for this read; it is not cancelled.
	release := make(chan struct{})
	finished := make(chan struct{})
	runGlab = func(_ time.Duration, args ...string) (string, bool) {
		<-release
		if args[2] == "token" {
			defer close(finished)
			return "late", true
		}
		return "", true
	}
	if got := resolveGitlabAPIToken(context.Background(), gitlabHost, 20*time.Millisecond); got != "" {
		t.Fatalf("slow lookup returned %q", got)
	}
	close(release)
	<-finished
}

// upstream: crates/web/src/sites/github.rs: "a_pull_diff_or_patch_url_reads_that_text_and_other_segments_decline"
func TestGitHubPullDiffAndPatchURLs(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "gh-secret")
	t.Setenv("GH_TOKEN", "")
	for format, accept := range map[string]string{"diff": "application/vnd.github.diff", "patch": "application/vnd.github.patch"} {
		fake := &gitlabFake{fn: func(req *http.Request) (int, string, string, string) {
			if got := req.URL.String(); got != "https://api.github.com/repos/o/r/pulls/7" {
				t.Errorf("request = %s", got)
			}
			if got := req.Header.Get("Accept"); got != accept {
				t.Errorf("Accept = %q, want %q", got, accept)
			}
			if got := req.Header.Get("Authorization"); got != "Bearer gh-secret" {
				t.Errorf("Authorization = %q", got)
			}
			return textReply("diff --git a/x b/x\n+added")
		}}
		done := runSiteScrapers(context.Background(), &http.Client{Transport: fake, CheckRedirect: checkSafeRedirect}, "https://github.com/o/r/pull/7."+format)
		if done == nil || done.method != "github-pr-diff" || !strings.Contains(done.content, "+added") {
			t.Fatalf("%s = %+v", format, done)
		}
	}
	for _, target := range []string{"https://github.com/o/r/pull/7.txt", "https://github.com/o/r/issues/7.diff"} {
		fake := &gitlabFake{fn: func(req *http.Request) (int, string, string, string) {
			if strings.Contains(req.URL.Path, "/pulls/") {
				t.Errorf("%s asked for a pull diff: %s", target, req.URL)
			}
			return 404, "text/plain", "", ""
		}}
		if done := runSiteScrapers(context.Background(), &http.Client{Transport: fake, CheckRedirect: checkSafeRedirect}, target); done != nil && done.method == "github-pr-diff" {
			t.Errorf("%s read as a pull diff", target)
		}
	}
}
