package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GitLab project pages, repository files and directories, issues, and merge
// requests, read through gitlab.com's API with the user's GitLab login.
// upstream: crates/web/src/sites/gitlab.rs, packages/coding-agent/src/utils/gitlab.ts,
// packages/coding-agent/src/tools/fetch.ts (siteReaderOptions)

// gitlabHost is the only host the handler serves and the only host the GitLab
// token is ever sent to.
const gitlabHost = "gitlab.com"

// gitlabAPIOrigin is the fixed API origin. A var so tests can route it through
// a fake transport; the token check below compares against it, never against
// the URL being read.
var gitlabAPIOrigin = "https://" + gitlabHost

// gitlabTokenEnvVars are read in order; the first non-empty one wins.
// upstream: packages/coding-agent/src/tools/github-cache.ts (GITLAB_TOKEN_ENV_VARS)
var gitlabTokenEnvVars = []string{"GITLAB_TOKEN", "GITLAB_ACCESS_TOKEN", "OAUTH_TOKEN"}

const (
	// glabOAuthRefreshMargin: refresh glab's OAuth token this long before it
	// expires, so a token handed out is still valid when it is sent.
	glabOAuthRefreshMargin = 2 * time.Minute
	// glabConfigReadTimeout is the deadline for each `glab config get`.
	glabConfigReadTimeout = 10 * time.Second
	// glabRefreshTimeout bounds the one `glab api` call that refreshes a token.
	glabRefreshTimeout = 60 * time.Second
)

// runGlab runs the glab CLI without prompts and returns its stdout. A var so
// tests replace it; the real one is never given the caller's context, see
// lookupGlabToken.
var runGlab = func(timeout time.Duration, args ...string) (string, bool) {
	bin, err := exec.LookPath("glab")
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(),
		"GLAB_NO_PROMPT=1",
		"GLAB_CHECK_UPDATE=false",
		"GIT_TERMINAL_PROMPT=0",
		"LC_MESSAGES=C",
	)
	cmd.Stdin = nil
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return string(out), true
}

var (
	glabLookupMu sync.Mutex
	glabLookups  = map[string]chan struct{}{}
	glabResults  = map[string]string{}
)

// lookupGlabToken returns glab's login for host: its stored token, refreshed
// first when it is near expiry. glab refreshes an OAuth token only while
// running an API call, so a token near expiry costs one `glab api` call.
//
// It is never cancelled by a caller: GitLab rotates the single-use refresh
// token before glab stores the new one, so killing glab mid-refresh could
// invalidate the login. Any failure means no token.
func lookupGlabToken(host string) string {
	get := func(key string) string {
		out, ok := runGlab(glabConfigReadTimeout, "config", "get", key, "--host", host)
		if !ok {
			return ""
		}
		return strings.TrimSpace(out)
	}
	if expiry := get("oauth2_expiry_date"); expiry != "" {
		if at, err := time.Parse(time.RFC3339, expiry); err == nil && time.Until(at) < glabOAuthRefreshMargin {
			runGlab(glabRefreshTimeout, "api", "--hostname", host, "version")
		}
	}
	return get("token")
}

// resolveGitlabAPIToken returns a token for calling host's REST API: a GitLab
// token env var, else glab's own login for host. Empty when there is no login,
// the lookup fails, or it takes longer than budget; the caller then goes out
// unauthenticated. Cancelling ctx ends only this caller's wait, never a lookup
// in progress. Concurrent callers share one lookup, so one refresh.
func resolveGitlabAPIToken(ctx context.Context, host string, budget time.Duration) string {
	for _, name := range gitlabTokenEnvVars {
		if value := envTrimmed(name); value != "" {
			return value
		}
	}
	if ctx.Err() != nil {
		return ""
	}
	glabLookupMu.Lock()
	done, running := glabLookups[host]
	if !running {
		done = make(chan struct{})
		glabLookups[host] = done
		go func() {
			token := lookupGlabToken(host)
			glabLookupMu.Lock()
			glabResults[host] = token
			delete(glabLookups, host)
			glabLookupMu.Unlock()
			close(done)
		}()
	}
	glabLookupMu.Unlock()

	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case <-done:
		glabLookupMu.Lock()
		defer glabLookupMu.Unlock()
		return glabResults[host]
	case <-timer.C:
		return ""
	case <-ctx.Done():
		return ""
	}
}

// gitlabSegment percent-encodes text as one URL path segment.
// upstream: crates/web/src/sites/mod.rs (segment)
func gitlabSegment(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// gitlabGet fetches target. The bearer token is attached only when target is
// on the fixed API origin over https: a URL taken from an API reply (a
// project's readme_url) can point anywhere and must not receive it. The shared
// client drops the header again on a redirect to another origin.
func gitlabGet(ctx context.Context, client *http.Client, target, token string, wantJSON bool) (body string, truncated, ok bool) {
	reqCtx, cancel := context.WithTimeout(ctx, fetchDefaultTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return "", false, false
	}
	req.Header.Set("User-Agent", fetchUserAgents[0])
	if wantJSON {
		req.Header.Set("Accept", "application/json")
	}
	if token != "" && gitlabTokenAllowed(req.URL) {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", false, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", false, false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, fetchMaxBytes+1))
	if err != nil {
		return "", false, false
	}
	if int64(len(raw)) > fetchMaxBytes {
		raw, truncated = raw[:fetchMaxBytes], true
	}
	return string(raw), truncated, true
}

// gitlabTokenAllowed reports whether u is on the fixed GitLab API origin.
func gitlabTokenAllowed(u *url.URL) bool {
	origin, err := url.Parse(gitlabAPIOrigin)
	if err != nil || u == nil {
		return false
	}
	return u.Scheme == "https" && origin.Scheme == "https" && u.User == nil &&
		strings.EqualFold(u.Host, origin.Host) && strings.HasPrefix(u.Path, "/api/v4/")
}

type gitlabRoute struct {
	kind         string // "blob", "tree", "issues", "merge_requests"
	reference    string
	path         string
	id           int64
	hasRoute     bool
	projectPath  string
	mergeRequest bool
}

// parseGitlabID matches the leading decimal integer of text.
func parseGitlabID(text string) (int64, bool) {
	end := 0
	if end < len(text) && (text[end] == '+' || text[end] == '-') {
		end++
	}
	start := end
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	if end == start {
		return 0, false
	}
	id, err := strconv.ParseInt(text[:end], 10, 64)
	return id, err == nil
}

// parseGitlabURL splits a gitlab.com URL into its project and route. Projects
// nest under any number of groups; `-` ends the project path (GitLab forbids
// it as a name).
func parseGitlabURL(u *url.URL) (gitlabRoute, bool) {
	var route gitlabRoute
	if u.Hostname() != gitlabHost {
		return route, false
	}
	var parts []string
	for _, part := range strings.Split(u.EscapedPath(), "/") {
		if part != "" {
			parts = append(parts, part)
		}
	}
	depth := 0
	var project []string
	rest := []string(nil)
	for i, part := range parts {
		if part == "-" {
			route.hasRoute = true
			rest = parts[i+1:]
			break
		}
		project = append(project, gitlabSegment(part))
		depth++
	}
	if depth < 2 {
		return route, false
	}
	route.projectPath = strings.Join(project, "%2F")
	if !route.hasRoute {
		return route, true
	}
	if len(rest) < 2 {
		return route, false
	}
	kind, arg, tail := rest[0], rest[1], rest[2:]
	switch kind {
	case "blob", "tree":
		route.kind, route.reference, route.path = kind, arg, strings.Join(tail, "/")
		if kind == "blob" && route.path == "" {
			return route, false
		}
	case "issues", "merge_requests":
		if len(tail) != 0 {
			return route, false
		}
		id, ok := parseGitlabID(arg)
		if !ok {
			return route, false
		}
		route.kind, route.id, route.mergeRequest = kind, id, kind == "merge_requests"
	default:
		return route, false
	}
	return route, true
}

func scrapeGitLab(ctx context.Context, client *http.Client, u *url.URL) *scraperResult {
	route, ok := parseGitlabURL(u)
	if !ok {
		return nil
	}
	// Without a token every read spends gitlab.com's per-IP unauthenticated
	// budget and private projects read as missing.
	token := resolveGitlabAPIToken(ctx, gitlabHost, fetchDefaultTimeout)
	projects := gitlabAPIOrigin + "/api/v4/projects"
	body, _, ok := gitlabGet(ctx, client, projects+"/"+route.projectPath, token, true)
	if !ok {
		return nil
	}
	var project map[string]any
	if json.Unmarshal([]byte(body), &project) != nil {
		return nil
	}
	if !route.hasRoute {
		return gitlabRepository(ctx, client, u, project, token)
	}
	id := gitlabUint(project, "id")
	if id == 0 {
		return nil
	}
	base := fmt.Sprintf("%s/%d", projects, id)
	switch route.kind {
	case "blob":
		text, truncated, ok := gitlabGet(ctx, client, fmt.Sprintf("%s/repository/files/%s/raw?ref=%s", base, gitlabSegment(route.path), route.reference), token, false)
		if !ok {
			return nil
		}
		notes := []string{"Fetched raw file via GitLab API"}
		if truncated {
			notes = append(notes, fmt.Sprintf("Response body exceeded %s and was cut mid-stream; content is incomplete", formatBytes(fetchMaxBytes)))
		}
		return &scraperResult{content: text, finalURL: u.String(), contentType: "text/plain", method: "gitlab-raw", notes: notes}
	case "tree":
		text, _, ok := gitlabGet(ctx, client, fmt.Sprintf("%s/repository/tree?ref=%s&path=%s&per_page=100", base, route.reference, route.path), token, true)
		if !ok {
			return nil
		}
		var entries []map[string]any
		if json.Unmarshal([]byte(text), &entries) != nil {
			return nil
		}
		directory := route.path
		if directory == "" {
			directory = "/"
		}
		return &scraperResult{content: gitlabTree(entries, route.reference, directory), finalURL: u.String(), contentType: "text/markdown", method: "gitlab-tree", notes: []string{"Fetched directory tree via GitLab API"}}
	default:
		text, _, ok := gitlabGet(ctx, client, fmt.Sprintf("%s/%s/%d", base, route.kind, route.id), token, true)
		if !ok {
			return nil
		}
		var item map[string]any
		if json.Unmarshal([]byte(text), &item) != nil {
			return nil
		}
		return gitlabDiscussion(u, item, route.id, route.mergeRequest)
	}
}

func gitlabStr(v map[string]any, key string) (string, bool) {
	s, ok := v[key].(string)
	return s, ok && s != ""
}

func gitlabNum(v map[string]any, key string) float64 {
	n, _ := v[key].(float64)
	return n
}

func gitlabUint(v map[string]any, key string) uint64 {
	n := gitlabNum(v, key)
	if n <= 0 {
		return 0
	}
	return uint64(n)
}

func gitlabStrs(v map[string]any, key string) []string {
	list, _ := v[key].([]any)
	var out []string
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// gitlabDate returns the YYYY-MM-DD prefix of an ISO timestamp, or "".
// upstream: crates/web/src/sites/mod.rs (iso_date)
func gitlabDate(v map[string]any, key string) string {
	text, _ := v[key].(string)
	text = strings.TrimSpace(text)
	if len(text) < 10 {
		return ""
	}
	date := text[:10]
	for i := 0; i < 10; i++ {
		if i == 4 || i == 7 {
			if date[i] != '-' {
				return ""
			}
		} else if date[i] < '0' || date[i] > '9' {
			return ""
		}
	}
	return date
}

// gitlabCount formats a count the way the native reader does (1.5K, 12K, 3.4M).
// upstream: crates/web/src/sites/mod.rs (format_number)
func gitlabCount(n float64) string {
	oneDecimal := func(n float64) string {
		return strings.TrimSuffix(strconv.FormatFloat(n, 'f', 1, 64), ".0")
	}
	switch {
	case n < 1_000:
		if n == float64(int64(n)) {
			return strconv.FormatInt(int64(n), 10)
		}
		return oneDecimal(n)
	case n < 10_000:
		return oneDecimal(n/1_000) + "K"
	case n < 1_000_000:
		return strconv.FormatFloat(n/1_000, 'f', 0, 64) + "K"
	case n < 10_000_000:
		return oneDecimal(n/1_000_000) + "M"
	case n < 1_000_000_000:
		return strconv.FormatFloat(n/1_000_000, 'f', 0, 64) + "M"
	default:
		return oneDecimal(n/1_000_000_000) + "B"
	}
}

func gitlabRepository(ctx context.Context, client *http.Client, u *url.URL, repo map[string]any, token string) *scraperResult {
	name, ok := gitlabStr(repo, "name")
	if !ok {
		return nil
	}
	var md strings.Builder
	fmt.Fprintf(&md, "# %s\n\n", name)
	if description, ok := gitlabStr(repo, "description"); ok {
		fmt.Fprintf(&md, "%s\n\n", description)
	}
	fmt.Fprintf(&md, "**Stars:** %s · **Forks:** %s · **Issues:** %s\n",
		gitlabCount(gitlabNum(repo, "star_count")), gitlabCount(gitlabNum(repo, "forks_count")), gitlabCount(gitlabNum(repo, "open_issues_count")))
	visibility, _ := gitlabStr(repo, "visibility")
	branch, _ := gitlabStr(repo, "default_branch")
	fmt.Fprintf(&md, "**Visibility:** %s · **Default Branch:** %s\n", visibility, branch)
	if topics := gitlabStrs(repo, "topics"); len(topics) > 0 {
		fmt.Fprintf(&md, "**Topics:** %s\n", strings.Join(topics, ", "))
	}
	fmt.Fprintf(&md, "**Created:** %s · **Last Activity:** %s\n\n", gitlabDate(repo, "created_at"), gitlabDate(repo, "last_activity_at"))
	if target, withToken, ok := gitlabReadmeRequest(repo); ok {
		readmeToken := ""
		if withToken {
			readmeToken = token
		}
		if text, _, ok := gitlabGet(ctx, client, target, readmeToken, false); ok && strings.TrimSpace(text) != "" {
			fmt.Fprintf(&md, "---\n\n## README\n\n%s\n", text)
		}
	}
	return &scraperResult{content: md.String(), finalURL: u.String(), contentType: "text/markdown", method: "gitlab-repo", notes: []string{"Fetched repository via GitLab API"}}
}

// gitlabReadmeRequest returns the URL of the README named by the project's
// readme_url. Inside `web_url/-/blob|raw/<default branch>/` it is read through
// the files API, with the token, so private projects authenticate. Any other
// readme_url is fetched as is and withToken is false: it does not come from
// the fixed API origin. Escapes are decoded before matching the branch, and
// the file path is encoded once for the API.
func gitlabReadmeRequest(repo map[string]any) (target string, withToken, ok bool) {
	readme, ok := gitlabStr(repo, "readme_url")
	if !ok {
		return "", false, false
	}
	web, hasWeb := gitlabStr(repo, "web_url")
	branch, hasBranch := gitlabStr(repo, "default_branch")
	id := gitlabUint(repo, "id")
	if hasWeb && hasBranch && id > 0 {
		if rest, found := strings.CutPrefix(readme, web); found {
			if rest, found = strings.CutPrefix(rest, "/-/"); found {
				inner, isBlob := strings.CutPrefix(rest, "blob/")
				if !isBlob {
					inner, isBlob = strings.CutPrefix(rest, "raw/")
				}
				if isBlob {
					if decoded, err := url.PathUnescape(inner); err == nil {
						if path, found := strings.CutPrefix(decoded, branch); found {
							if path, found = strings.CutPrefix(path, "/"); found && path != "" {
								return fmt.Sprintf("%s/api/v4/projects/%d/repository/files/%s/raw?ref=%s", gitlabAPIOrigin, id, gitlabSegment(path), gitlabSegment(branch)), true, true
							}
						}
					}
				}
			}
		}
	}
	return readme, false, true
}

func gitlabTree(entries []map[string]any, reference, directory string) string {
	var md strings.Builder
	fmt.Fprintf(&md, "# Directory: %s\n\n**Ref:** %s\n\n", directory, reference)
	for _, section := range []struct{ kind, title, icon, suffix string }{
		{"tree", "Directories", "📁", "/"}, {"blob", "Files", "📄", ""},
	} {
		var names []string
		for _, entry := range entries {
			if kind, _ := entry["type"].(string); kind == section.kind {
				if name, ok := gitlabStr(entry, "name"); ok {
					names = append(names, name)
				}
			}
		}
		if len(names) == 0 {
			continue
		}
		fmt.Fprintf(&md, "## %s (%d)\n\n", section.title, len(names))
		for _, name := range names {
			fmt.Fprintf(&md, "- %s %s%s\n", section.icon, name, section.suffix)
		}
		if section.kind == "tree" {
			md.WriteByte('\n')
		}
	}
	return md.String()
}

func gitlabDiscussion(u *url.URL, item map[string]any, id int64, mergeRequest bool) *scraperResult {
	topic, ok := gitlabStr(item, "title")
	if !ok {
		return nil
	}
	title, method, note := fmt.Sprintf("Issue #%d: %s", id, topic), "gitlab-issue", "Fetched issue via GitLab API"
	if mergeRequest {
		title, method, note = fmt.Sprintf("MR !%d: %s", id, topic), "gitlab-mr", "Fetched merge request via GitLab API"
	}
	var md strings.Builder
	fmt.Fprintf(&md, "# %s\n\n", title)
	if draft, _ := item["draft"].(bool); mergeRequest && draft {
		md.WriteString("**[DRAFT]** ")
	}
	author, _ := item["author"].(map[string]any)
	state, okState := gitlabStr(item, "state")
	authorName, okName := gitlabStr(author, "name")
	username, okUser := gitlabStr(author, "username")
	if author == nil || !okState || !okName || !okUser {
		return nil
	}
	fmt.Fprintf(&md, "**State:** %s · **Author:** %s (@%s)\n", strings.ToUpper(state), authorName, username)
	if mergeRequest {
		source, okSource := gitlabStr(item, "source_branch")
		target, okTarget := gitlabStr(item, "target_branch")
		if !okSource || !okTarget {
			return nil
		}
		fmt.Fprintf(&md, "**Branch:** %s → %s\n", source, target)
	}
	fmt.Fprintf(&md, "**Created:** %s · **Updated:** %s\n", gitlabDate(item, "created_at"), gitlabDate(item, "updated_at"))
	if mergeRequest {
		status, ok := gitlabStr(item, "merge_status")
		if !ok {
			return nil
		}
		fmt.Fprintf(&md, "**Merge Status:** %s · ", status)
	}
	fmt.Fprintf(&md, "**Upvotes:** %d · **Downvotes:** %d · **Comments:** %d\n", gitlabUint(item, "upvotes"), gitlabUint(item, "downvotes"), gitlabUint(item, "user_notes_count"))
	if labels := gitlabStrs(item, "labels"); len(labels) > 0 {
		fmt.Fprintf(&md, "**Labels:** %s\n", strings.Join(labels, ", "))
	}
	var assignees []string
	if list, _ := item["assignees"].([]any); len(list) > 0 {
		for _, raw := range list {
			if assignee, _ := raw.(map[string]any); assignee != nil {
				if name, ok := gitlabStr(assignee, "name"); ok {
					assignees = append(assignees, name)
				}
			}
		}
	}
	if len(assignees) > 0 {
		fmt.Fprintf(&md, "**Assignees:** %s\n", strings.Join(assignees, ", "))
	}
	md.WriteString("\n---\n\n## Description\n\n")
	if description, ok := gitlabStr(item, "description"); ok {
		md.WriteString(HTMLToMarkdown(description, ""))
	} else {
		md.WriteString("*No description*")
	}
	return &scraperResult{content: md.String(), finalURL: u.String(), contentType: "text/markdown", method: method, notes: []string{note}}
}
