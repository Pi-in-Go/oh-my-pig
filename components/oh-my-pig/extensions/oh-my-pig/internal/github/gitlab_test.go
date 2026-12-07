package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestGitLabOperationsAndGating(t *testing.T) {
	prevEnabled := Enabled
	prevRunGlab := runGlab
	defer func() {
		Enabled = prevEnabled
		runGlab = prevRunGlab
	}()

	var zero sdk.Context
	// Disabled by default.
	Enabled = func(_ sdk.Context, key string, def bool) bool { return false }
	if _, err := executeGitLab(zero, map[string]any{"op": "repo_view"}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("expected disabled error, got %v", err)
	}

	// Enabled with stubbed glab.
	Enabled = func(_ sdk.Context, key string, def bool) bool {
		return key == "gitlab.enabled"
	}
	runGlab = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(joined, "api projects/grp%2Fproj/repository/files/"):
			return json.Marshal(map[string]any{
				"encoding": "base64",
				"content":  base64.StdEncoding.EncodeToString([]byte("hello gitlab\n")),
				"ref":      "main",
			})
		case joined == "api projects/grp%2Fproj":
			return json.Marshal(map[string]any{
				"path_with_namespace": "grp/proj",
				"description":         "demo",
				"default_branch":      "main",
				"web_url":             "https://gitlab.example/grp/proj",
				"star_count":          7,
				"forks_count":         2,
			})
		case strings.Contains(joined, "/jobs/42/trace"):
			return []byte("line1\nline2\nline3\n"), nil
		case strings.HasPrefix(joined, "mr create"):
			return []byte("https://gitlab.example/grp/proj/-/merge_requests/9"), nil
		default:
			return []byte("[]"), nil
		}
	}

	rv, err := executeGitLab(zero, map[string]any{"op": "repo_view", "repo": "grp/proj"})
	if err != nil || !strings.Contains(rv.Content, "# grp/proj") {
		t.Fatalf("repo_view: %+v err=%v", rv, err)
	}
	fr, err := executeGitLab(zero, map[string]any{"op": "file_read", "repo": "grp/proj", "path": "README.md", "ref": "main"})
	if err != nil || fr.Content != "hello gitlab\n" {
		t.Fatalf("file_read: %+v err=%v", fr, err)
	}
	mc, err := executeGitLab(zero, map[string]any{"op": "mr_create", "repo": "grp/proj", "title": "feat", "draft": true})
	if err != nil || !strings.Contains(mc.Content, "merge_requests/9") {
		t.Fatalf("mr_create: %+v err=%v", mc, err)
	}
	jl, err := executeGitLab(zero, map[string]any{"op": "job_log", "repo": "grp/proj", "job": "42", "tail": 2})
	if err != nil || !strings.Contains(jl.Content, "line3") {
		t.Fatalf("job_log: %+v err=%v", jl, err)
	}
	for _, op := range []string{"issue_view", "mr_discussions", "search_mrs", "pipeline_list", "pipeline_view", "job_retry", "ci_lint"} {
		params := map[string]any{"op": op, "repo": "grp/proj", "issue": "1", "mr": "2", "query": "bug", "pipeline": "10", "job": "42"}
		if _, err := executeGitLab(zero, params); err != nil {
			t.Fatalf("op %s failed: %v", op, err)
		}
	}
}
