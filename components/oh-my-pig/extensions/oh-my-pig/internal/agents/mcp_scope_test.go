package agents

import (
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

// hostDenies applies ExcludeTools the way the host does: exact names, or
// patterns where `*` matches any characters.
func hostDenies(patterns []string, tool string) bool {
	for _, p := range patterns {
		if p == tool {
			return true
		}
		if strings.HasSuffix(p, "*") && strings.HasPrefix(tool, strings.TrimSuffix(p, "*")) {
			return true
		}
	}
	return false
}

func TestParseAgentMcpGrantsNothingOnMalformedValues(t *testing.T) {
	for _, tc := range []struct {
		name    string
		raw     any
		present bool
		want    McpScope
	}{
		{"absent", nil, false, McpScope{}},
		{"star", "*", true, McpScope{}},
		{"true", true, true, McpScope{}},
		{"none", "none", true, McpScope{Restricted: true}},
		{"false", false, true, McpScope{Restricted: true}},
		{"empty list", []any{}, true, McpScope{Restricted: true}},
		{"yaml null", nil, true, McpScope{Restricted: true}},
		{"number", 3, true, McpScope{Restricted: true}},
		{"map", map[string]any{"a": true}, true, McpScope{Restricted: true}},
		{"csv", "github, linear", true, McpScope{Restricted: true, Servers: []string{"github", "linear"}}},
		{"list", []any{"github", 7, " "}, true, McpScope{Restricted: true, Servers: []string{"github"}}},
	} {
		got := ParseAgentMcp(tc.raw, tc.present)
		if got.Restricted != tc.want.Restricted || !slices.Equal(got.Servers, tc.want.Servers) {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestMcpScopeExcludePatternsDenyEverythingOutsideTheScope(t *testing.T) {
	tools := []string{
		"mcp__github__create_issue", "mcp__git__log", "mcp__github_enterprise__x", "mcp__linear__list",
		"mcp__my_server__t", "mcp__Zed__t", "mcp__9__t", "mcp____t", "mcp__", "mcp__github", "mcp__github_",
		"mcp__github__", "mcp__githuc__t", "mcp__g", "mcp__unknown_server_nobody_listed__t",
		"list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource",
		"read", "bash", "mcpx", "task",
	}
	for _, scope := range []McpScope{
		{},
		{Restricted: true},
		{Restricted: true, Servers: []string{"github"}},
		{Restricted: true, Servers: []string{"github", "git"}},
		{Restricted: true, Servers: []string{"my-server", "linear"}},
		{Restricted: true, Servers: []string{" ", ""}},
	} {
		patterns := scope.ExcludePatterns(nil)
		for _, tool := range tools {
			if denied := hostDenies(patterns, tool); denied == scope.Allows(tool) {
				t.Errorf("scope %+v, tool %q: denied=%v but Allows=%v", scope, tool, denied, scope.Allows(tool))
			}
		}
	}
	only := McpScope{Restricted: true, Servers: []string{"github"}}
	for tool, want := range map[string]bool{
		"mcp__github__create_issue": true, "mcp__git__log": false, "mcp__github_enterprise__x": false,
		"mcp__unknown_server_nobody_listed__t": false, "read_mcp_resource": false, "read": true,
	} {
		if only.Allows(tool) != want {
			t.Errorf("Allows(%q) = %v, want %v", tool, !want, want)
		}
	}
	// A registered server whose name extends an allowed one shares its tool
	// prefix; it is denied by name.
	if p := only.ExcludePatterns([]string{"github__internal", "github"}); !hostDenies(p, "mcp__github__internal__secrets") || hostDenies(p, "mcp__github__create_issue") {
		t.Errorf("a server named github__internal was not kept out, or github was")
	}
	for _, p := range only.ExcludePatterns(nil) {
		if _, err := path.Match(p, ""); err != nil {
			t.Fatalf("bad pattern %q", p)
		}
	}
}

func TestChildMcpScopeNeverExceedsItsParent(t *testing.T) {
	old := taskAgentMcpSetting
	t.Cleanup(func() { taskAgentMcpSetting = old })

	scout := AgentDefinition{Name: "scout", Mcp: McpScope{Restricted: true, Servers: []string{"github"}}}
	plain := AgentDefinition{Name: "task"}

	// The setting replaces the declaration, for that agent only.
	got := ResolveChildMcpScope(scout, map[string]any{"scout": []any{"linear"}, "other": "*"}, McpScope{})
	if !got.Restricted || !slices.Equal(got.Servers, []string{"linear"}) {
		t.Fatalf("setting did not replace the declaration: %+v", got)
	}
	if got := ResolveChildMcpScope(scout, map[string]any{"other": "*"}, McpScope{}); !slices.Equal(got.Servers, []string{"github"}) {
		t.Fatalf("an agent without an entry lost its declaration: %+v", got)
	}
	if got := ResolveChildMcpScope(scout, map[string]any{"scout": nil}, McpScope{}); !got.Restricted || len(got.Servers) != 0 {
		t.Fatalf("a null entry widened access: %+v", got)
	}
	// `*` for a child of a restricted parent gives the parent's servers, not all.
	parent := McpScope{Restricted: true, Servers: []string{"github"}}
	if got := ResolveChildMcpScope(plain, map[string]any{"task": "*"}, parent); !got.Restricted || !slices.Equal(got.Servers, []string{"github"}) {
		t.Fatalf("child exceeded its parent: %+v", got)
	}
	if got := ResolveChildMcpScope(scout, map[string]any{"scout": []any{"linear", "github"}}, McpScope{Restricted: true}); !got.Restricted || len(got.Servers) != 0 {
		t.Fatalf("child of a parent with no server got some: %+v", got)
	}

	// Through the registry: a grandchild reads its parent's recorded scope,
	// and a subagent parent with no record gives nothing.
	reg := NewRegistry()
	reg.RegisterChildSession("child-session", ChildSessionMeta{ParentSessionID: "root", Mcp: parent})
	taskAgentMcpSetting = func(sdk.Context) (any, any) { return nil, nil }
	if got, _ := childMcpScope(RunRequest{ParentSessionID: "child-session", TaskDepth: 1, Agent: plain}, reg); !got.Restricted || !slices.Equal(got.Servers, []string{"github"}) {
		t.Fatalf("grandchild scope = %+v", got)
	}
	if got, _ := childMcpScope(RunRequest{ParentSessionID: "unrecorded", TaskDepth: 1, Agent: plain}, reg); !got.Restricted || len(got.Servers) != 0 {
		t.Fatalf("child of an unrecorded subagent parent got servers: %+v", got)
	}
	if got, _ := childMcpScope(RunRequest{ParentSessionID: "root", Agent: plain}, reg); got.Restricted {
		t.Fatalf("a top-level spawn of an undeclared agent was restricted: %+v", got)
	}
}

func TestAgentFrontmatterMcpIsParsedFailClosed(t *testing.T) {
	for body, want := range map[string]McpScope{
		"name: a\ndescription: d\n":                     {},
		"name: a\ndescription: d\nmcp: none\n":          {Restricted: true},
		"name: a\ndescription: d\nmcp:\n":               {Restricted: true},
		"name: a\ndescription: d\nmcp: [github, git]\n": {Restricted: true, Servers: []string{"github", "git"}},
		"name: a\ndescription: d\nmcp: \"*\"\n":         {},
	} {
		def, err := ParseAgent("/x/a.md", "---\n"+body+"---\nprompt", AgentSource("user"))
		if err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		if def.Mcp.Restricted != want.Restricted || !slices.Equal(def.Mcp.Servers, want.Servers) {
			t.Errorf("%q: got %+v, want %+v", body, def.Mcp, want)
		}
	}
}
