package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/intent"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/schemaorder"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/toolcmd"
)

// upstream: packages/coding-agent/src/tools/gl.ts, gl-view.ts, gl-mr.ts, gl-search.ts, gl-ci.ts

// GitLabSchema returns omp's exact schema for the `gitlab` tool.
// upstream: packages/coding-agent/src/tools/gl.ts:2-24
func GitLabSchema() sdk.Schema {
	return sdk.Schema{
		"type": "object",
		"properties": map[string]any{
			"op": map[string]any{
				"type": "string",
				"enum": []string{
					"repo_view", "file_read", "issue_view",
					"mr_create", "mr_update", "mr_checkout", "mr_push",
					"mr_discussions", "mr_note", "mr_discussion_resolve",
					"search_mrs", "search_issues", "search_code", "search_commits", "search_projects",
					"pipeline_list", "pipeline_view", "pipeline_watch",
					"job_log", "job_retry", "ci_lint",
				},
				"description": "gitlab operation",
			},
			"repo":               map[string]any{"type": "string", "description": "namespace/project or host/namespace/project"},
			"ref":                map[string]any{"type": "string", "description": "branch, tag, or commit ref"},
			"path":               map[string]any{"type": "string", "description": "repository-relative file path"},
			"issue":              map[string]any{"type": "string", "description": "issue IID or URL"},
			"mr":                 map[string]any{"anyOf": []map[string]any{{"type": "string"}, {"type": "array", "items": map[string]any{"type": "string"}}}, "description": "merge request IID, URL, or branch"},
			"title":              map[string]any{"type": "string"},
			"body":               map[string]any{"type": "string"},
			"sourceBranch":       map[string]any{"type": "string"},
			"targetBranch":       map[string]any{"type": "string"},
			"draft":              map[string]any{"type": "boolean"},
			"fill":               map[string]any{"type": "boolean"},
			"removeSourceBranch": map[string]any{"type": "boolean"},
			"squash":             map[string]any{"type": "boolean"},
			"force":              map[string]any{"type": "boolean"},
			"forceWithLease":     map[string]any{"type": "boolean"},
			"reviewer":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"assignee":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"label":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"discussion":         map[string]any{"type": "string"},
			"resolved":           map[string]any{"type": "boolean"},
			"query":              map[string]any{"type": "string"},
			"limit":              map[string]any{"type": "integer", "minimum": 1, "maximum": 50},
			"pipeline":           map[string]any{"type": "string"},
			"job":                map[string]any{"type": "string"},
			"tail":               map[string]any{"type": "integer"},
		},
		"required":             []string{"op"},
		"additionalProperties": false,
	}
}

// runGlab executes `glab` with the given arguments; overridable in tests.
var runGlab = func(ctx context.Context, cwd string, args ...string) ([]byte, error) {
	bin, err := exec.LookPath("glab")
	if err != nil {
		return nil, fmt.Errorf("glab CLI not found on PATH; install glab to use the gitlab tool")
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, bin, args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		return out, fmt.Errorf("glab %s failed: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return out, nil
}

func glStr(params map[string]any, key string) string {
	s, _ := params[key].(string)
	return strings.TrimSpace(s)
}

func glStrSlice(params map[string]any, key string) []string {
	switch v := params[key].(type) {
	case []string:
		return v
	case []any:
		var out []string
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}

func glBool(params map[string]any, key string) bool {
	b, _ := params[key].(bool)
	return b
}

func glInt(params map[string]any, key string, def int) int {
	switch v := params[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return def
}

func resolveGitLabProjectPath(ctx context.Context, cwd, repo string) string {
	if repo != "" {
		return url.PathEscape(strings.Trim(repo, "/"))
	}
	out, err := runGlab(ctx, cwd, "repo", "view", "-F", "json")
	if err == nil {
		var meta struct {
			PathWithNamespace string `json:"path_with_namespace"`
		}
		if json.Unmarshal(out, &meta) == nil && meta.PathWithNamespace != "" {
			return url.PathEscape(meta.PathWithNamespace)
		}
	}
	return ":fullpath"
}

func executeGitLab(ctx sdk.Context, params map[string]any) (sdk.ToolResult, error) {
	if !Enabled(ctx, "gitlab.enabled", false) {
		return sdk.ToolResult{}, fmt.Errorf("GitLab tool is disabled. Enable gitlab.enabled before using gitlab.")
	}
	op := glStr(params, "op")
	if op == "" {
		return sdk.ToolResult{}, fmt.Errorf("gitlab requires 'op'")
	}
	cwd := ""
	func() {
		defer func() { _ = recover() }()
		cwd = ctx.Cwd()
	}()
	repo := glStr(params, "repo")
	goCtx := context.Background()
	proj := resolveGitLabProjectPath(goCtx, cwd, repo)

	switch op {
	case "repo_view":
		out, err := runGlab(goCtx, cwd, "api", "projects/"+proj)
		if err != nil {
			return sdk.ToolResult{}, err
		}
		var meta struct {
			PathWithNamespace string `json:"path_with_namespace"`
			Description       string `json:"description"`
			DefaultBranch     string `json:"default_branch"`
			WebURL            string `json:"web_url"`
			StarCount         int    `json:"star_count"`
			ForksCount        int    `json:"forks_count"`
		}
		_ = json.Unmarshal(out, &meta)
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n", meta.PathWithNamespace)
		if meta.Description != "" {
			fmt.Fprintf(&b, "%s\n\n", meta.Description)
		}
		fmt.Fprintf(&b, "- Default branch: %s\n- Stars: %d | Forks: %d\n- URL: %s\n", meta.DefaultBranch, meta.StarCount, meta.ForksCount, meta.WebURL)
		return sdk.ToolResult{Content: b.String(), Details: map[string]any{"op": op, "repo": meta.PathWithNamespace}}, nil

	case "file_read":
		filePath := glStr(params, "path")
		if strings.HasPrefix(filePath, "/") {
			return sdk.ToolResult{}, fmt.Errorf("path must be repository-relative")
		}
		ref := glStr(params, "ref")
		if ref == "" {
			ref = "HEAD"
		}
		if filePath == "" || filePath == "." {
			ep := fmt.Sprintf("projects/%s/repository/tree?ref=%s&per_page=100", proj, url.QueryEscape(ref))
			out, err := runGlab(goCtx, cwd, "api", ep)
			if err != nil {
				return sdk.ToolResult{}, err
			}
			var items []struct {
				Name string `json:"name"`
				Type string `json:"type"`
			}
			_ = json.Unmarshal(out, &items)
			var b strings.Builder
			fmt.Fprintf(&b, "# Directory / in %s\n\n", repo)
			for _, it := range items {
				kind := "file"
				suffix := ""
				if it.Type == "tree" {
					kind = "dir"
					suffix = "/"
				}
				fmt.Fprintf(&b, "- [%s] %s%s\n", kind, it.Name, suffix)
			}
			return sdk.ToolResult{Content: strings.TrimSpace(b.String()), Details: map[string]any{"op": op, "ref": ref}}, nil
		}
		ep := fmt.Sprintf("projects/%s/repository/files/%s?ref=%s", proj, url.PathEscape(filePath), url.QueryEscape(ref))
		out, err := runGlab(goCtx, cwd, "api", ep)
		if err != nil {
			return sdk.ToolResult{}, err
		}
		var fileResp struct {
			Encoding string `json:"encoding"`
			Content  string `json:"content"`
			Ref      string `json:"ref"`
		}
		if json.Unmarshal(out, &fileResp) == nil && fileResp.Encoding == "base64" {
			if decoded, decErr := base64.StdEncoding.DecodeString(fileResp.Content); decErr == nil {
				return sdk.ToolResult{Content: string(decoded), Details: map[string]any{"op": op, "path": filePath, "ref": fileResp.Ref}}, nil
			}
		}
		return sdk.ToolResult{Content: string(out), Details: map[string]any{"op": op, "path": filePath}}, nil

	case "issue_view":
		issue := glStr(params, "issue")
		if issue == "" {
			return sdk.ToolResult{}, fmt.Errorf("issue_view requires 'issue'")
		}
		out, err := runGlab(goCtx, cwd, "api", fmt.Sprintf("projects/%s/issues/%s", proj, url.PathEscape(issue)))
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op, "issue": issue}}, nil

	case "mr_create":
		args := []string{"mr", "create", "--push=false", "--yes"}
		if repo != "" {
			args = append(args, "-R", repo)
		}
		if t := glStr(params, "title"); t != "" {
			args = append(args, "--title", t)
		}
		if b := glStr(params, "body"); b != "" {
			args = append(args, "--description", b)
		}
		if sb := glStr(params, "sourceBranch"); sb != "" {
			args = append(args, "--source-branch", sb)
		}
		if tb := glStr(params, "targetBranch"); tb != "" {
			args = append(args, "--target-branch", tb)
		}
		if glBool(params, "draft") {
			args = append(args, "--draft")
		}
		if glBool(params, "fill") {
			args = append(args, "--fill")
		}
		if glBool(params, "removeSourceBranch") {
			args = append(args, "--remove-source-branch")
		}
		if glBool(params, "squash") {
			args = append(args, "--squash-before-merge")
		}
		for _, r := range glStrSlice(params, "reviewer") {
			args = append(args, "--reviewer", r)
		}
		for _, a := range glStrSlice(params, "assignee") {
			args = append(args, "--assignee", a)
		}
		for _, l := range glStrSlice(params, "label") {
			args = append(args, "--label", l)
		}
		out, err := runGlab(goCtx, cwd, args...)
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op}}, nil

	case "mr_update":
		mr := glStr(params, "mr")
		args := []string{"mr", "update"}
		if mr != "" {
			args = append(args, mr)
		}
		if repo != "" {
			args = append(args, "-R", repo)
		}
		if t := glStr(params, "title"); t != "" {
			args = append(args, "--title", t)
		}
		if b := glStr(params, "body"); b != "" {
			args = append(args, "--description", b)
		}
		if tb := glStr(params, "targetBranch"); tb != "" {
			args = append(args, "--target-branch", tb)
		}
		if glBool(params, "draft") {
			args = append(args, "--draft")
		}
		out, err := runGlab(goCtx, cwd, args...)
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op, "mr": mr}}, nil

	case "mr_checkout":
		mr := glStr(params, "mr")
		if mr == "" {
			return sdk.ToolResult{}, fmt.Errorf("mr_checkout requires 'mr'")
		}
		args := []string{"mr", "checkout", mr}
		if repo != "" {
			args = append(args, "-R", repo)
		}
		out, err := runGlab(goCtx, cwd, args...)
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op, "mr": mr}}, nil

	case "mr_push":
		args := []string{"push"}
		if glBool(params, "forceWithLease") {
			args = append(args, "--force-with-lease")
		} else if glBool(params, "force") {
			args = append(args, "--force")
		}
		cmd := exec.CommandContext(goCtx, "git", args...)
		if cwd != "" {
			cmd.Dir = cwd
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return sdk.ToolResult{}, fmt.Errorf("git %s failed: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op}}, nil

	case "mr_discussions":
		mr := glStr(params, "mr")
		if mr == "" {
			return sdk.ToolResult{}, fmt.Errorf("mr_discussions requires 'mr'")
		}
		out, err := runGlab(goCtx, cwd, "api", fmt.Sprintf("projects/%s/merge_requests/%s/discussions", proj, url.PathEscape(mr)))
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op, "mr": mr}}, nil

	case "mr_note":
		mr := glStr(params, "mr")
		body := glStr(params, "body")
		if mr == "" || body == "" {
			return sdk.ToolResult{}, fmt.Errorf("mr_note requires 'mr' and 'body'")
		}
		args := []string{"mr", "note", mr, "--message", body}
		if repo != "" {
			args = append(args, "-R", repo)
		}
		out, err := runGlab(goCtx, cwd, args...)
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op, "mr": mr}}, nil

	case "mr_discussion_resolve":
		mr := glStr(params, "mr")
		disc := glStr(params, "discussion")
		if mr == "" || disc == "" {
			return sdk.ToolResult{}, fmt.Errorf("mr_discussion_resolve requires 'mr' and 'discussion'")
		}
		resolved := true
		if v, ok := params["resolved"].(bool); ok {
			resolved = v
		}
		ep := fmt.Sprintf("projects/%s/merge_requests/%s/discussions/%s", proj, url.PathEscape(mr), url.PathEscape(disc))
		out, err := runGlab(goCtx, cwd, "api", "-X", "PUT", ep, "-f", fmt.Sprintf("resolved=%t", resolved))
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op, "mr": mr, "discussion": disc, "resolved": resolved}}, nil

	case "search_mrs", "search_issues", "search_code", "search_commits", "search_projects":
		q := glStr(params, "query")
		limit := glInt(params, "limit", 20)
		scopeMap := map[string]string{
			"search_mrs":      "merge_requests",
			"search_issues":   "issues",
			"search_code":     "blobs",
			"search_commits":  "commits",
			"search_projects": "projects",
		}
		scope := scopeMap[op]
		var ep string
		if op == "search_projects" || repo == "" {
			ep = fmt.Sprintf("search?scope=%s&search=%s&per_page=%d", scope, url.QueryEscape(q), limit)
		} else {
			ep = fmt.Sprintf("projects/%s/search?scope=%s&search=%s&per_page=%d", proj, scope, url.QueryEscape(q), limit)
		}
		out, err := runGlab(goCtx, cwd, "api", ep)
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op, "query": q}}, nil

	case "pipeline_list":
		limit := glInt(params, "limit", 20)
		ep := fmt.Sprintf("projects/%s/pipelines?per_page=%d", proj, limit)
		if ref := glStr(params, "ref"); ref != "" {
			ep += "&ref=" + url.QueryEscape(ref)
		}
		out, err := runGlab(goCtx, cwd, "api", ep)
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op}}, nil

	case "pipeline_view":
		pid := glStr(params, "pipeline")
		if pid == "" {
			return sdk.ToolResult{}, fmt.Errorf("pipeline_view requires 'pipeline'")
		}
		out, err := runGlab(goCtx, cwd, "api", fmt.Sprintf("projects/%s/pipelines/%s", proj, url.PathEscape(pid)))
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op, "pipeline": pid}}, nil

	case "pipeline_watch":
		args := []string{"ci", "status", "--live"}
		if repo != "" {
			args = append(args, "-R", repo)
		}
		if ref := glStr(params, "ref"); ref != "" {
			args = append(args, "--branch", ref)
		}
		out, err := runGlab(goCtx, cwd, args...)
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op}}, nil

	case "job_log":
		job := glStr(params, "job")
		if job == "" {
			return sdk.ToolResult{}, fmt.Errorf("job_log requires 'job'")
		}
		out, err := runGlab(goCtx, cwd, "api", fmt.Sprintf("projects/%s/jobs/%s/trace", proj, url.PathEscape(job)))
		if err != nil {
			return sdk.ToolResult{}, err
		}
		text := string(out)
		if tail := glInt(params, "tail", 0); tail > 0 {
			lines := strings.Split(text, "\n")
			if len(lines) > tail {
				text = strings.Join(lines[len(lines)-tail:], "\n")
			}
		}
		return sdk.ToolResult{Content: strings.TrimSpace(text), Details: map[string]any{"op": op, "job": job}}, nil

	case "job_retry":
		job := glStr(params, "job")
		if job == "" {
			return sdk.ToolResult{}, fmt.Errorf("job_retry requires 'job'")
		}
		out, err := runGlab(goCtx, cwd, "api", "-X", "POST", fmt.Sprintf("projects/%s/jobs/%s/retry", proj, url.PathEscape(job)))
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op, "job": job}}, nil

	case "ci_lint":
		args := []string{"ci", "lint"}
		if repo != "" {
			args = append(args, "-R", repo)
		}
		if p := glStr(params, "path"); p != "" {
			args = append(args, p)
		}
		out, err := runGlab(goCtx, cwd, args...)
		if err != nil {
			return sdk.ToolResult{}, err
		}
		return sdk.ToolResult{Content: strings.TrimSpace(string(out)), Details: map[string]any{"op": op}}, nil

	default:
		return sdk.ToolResult{}, fmt.Errorf("unknown gitlab operation: %s", op)
	}
}

func registerGitLab(e *sdk.Extension) {
	defaultOff := false
	glDef := schemaorder.Apply(sdk.ToolDefinition{
		Name:          "gitlab",
		Label:         "GitLab",
		Description:   "Interact with GitLab projects, files, merge requests, discussions, and CI pipelines (gated by gitlab.enabled).",
		PromptSnippet: "Interact with GitLab projects, files, merge requests, discussions, and CI pipelines",
		Parameters:    GitLabSchema(),
		Exposure:      sdk.ToolExposureCodemode,
		DefaultActive: &defaultOff,
		Execute: func(ctx sdk.Context, params map[string]any) (any, error) {
			return executeGitLab(ctx, params)
		},
	})
	glEnabled := func(ctx sdk.Context) bool {
		return Enabled(ctx, "gitlab.enabled", false)
	}
	toolcmd.RegisterGatedTool("gitlab", glEnabled, func(ctx sdk.Context) sdk.ToolDefinition {
		return intent.ToolForContext(ctx, glDef)
	})
	toolcmd.Mountable("gitlab", glEnabled)
}
