package agents

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/settings"
)

// `task.agentMcp` as the real settings store returns it (from a config file,
// with a trusted project layer on top) must be a value the scope reader
// understands, and a project file must narrow, never widen.
func TestTaskAgentMcpFromTheSettingsStore(t *testing.T) {
	agentDir := t.TempDir()
	cwd := t.TempDir()
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(agentDir, "config.yml"), "task:\n  agentMcp:\n    explore: none\n    reviewer:\n      - github\n    builder: \"*\"\n")
	write(filepath.Join(cwd, ".pig", "config.yml"), "task:\n  agentMcp:\n    explore: \"*\"\n    reviewer:\n      - github\n      - prod-db\n    builder:\n      - github\n")
	store, err := settings.NewStore(settings.StoreOptions{AgentDir: agentDir, Cwd: cwd, ProjectTrusted: true, DisableOmpFallback: true, HomeDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	effective, ok := store.Get("task.agentMcp")
	if !ok {
		t.Fatal("task.agentMcp is not a registered setting")
	}
	operator, _ := store.GetOperator("task.agentMcp")
	if _, found := agentMcpSetting(operator, "explore"); !found {
		t.Fatalf("the operator value is not a shape the scope reader takes: %T %#v", operator, operator)
	}
	if _, found := agentMcpSetting(effective, "explore"); !found {
		t.Fatalf("the effective value is not a shape the scope reader takes: %T %#v", effective, effective)
	}
	scope := func(name string) McpScope {
		agent := AgentDefinition{Name: name}
		return ResolveChildMcpScope(agent, effective, McpScope{}).Intersect(ResolveChildMcpScope(agent, operator, McpScope{}))
	}
	if s := scope("explore"); s.Allows("mcp__github__search") {
		t.Errorf("the project file widened explore from none: %+v", s)
	}
	if s := scope("reviewer"); !s.Allows("mcp__github__search") || s.Allows("mcp__prod_db__query") || s.Allows("mcp__prod-db__query") {
		t.Errorf("reviewer = %+v, want github only", s)
	}
	if s := scope("builder"); !s.Allows("mcp__github__search") || s.Allows("mcp__other__x") {
		t.Errorf("the project file did not narrow builder: %+v", s)
	}
	if s := scope("unlisted"); !s.Allows("mcp__anything__x") {
		t.Errorf("an agent without an entry lost its servers: %+v", s)
	}
}
