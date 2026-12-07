package ompdropin_test

import (
	"encoding/binary"
	"encoding/json"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/agents"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/ompdropin"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/prompt"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/settings"
)

func TestHarnessDiscoveryDisabledToggle(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{name: "unset", env: map[string]string{}, want: false},
		{name: "zero", env: map[string]string{"PIG_DISABLE_HARNESS_DISCOVERY": "0"}, want: false},
		{name: "false", env: map[string]string{"OMP_DISABLE_DROPIN": "false"}, want: false},
		{name: "pig_1", env: map[string]string{"PIG_DISABLE_HARNESS_DISCOVERY": "1"}, want: true},
		{name: "pig_true", env: map[string]string{"PIG_DISABLE_HARNESS_DISCOVERY": "TRUE"}, want: true},
		{name: "pig_yes", env: map[string]string{"PIG_DISABLE_HARNESS_DISCOVERY": " yes "}, want: true},
		{name: "omp_1", env: map[string]string{"OMP_DISABLE_DROPIN": "1"}, want: true},
		{name: "omp_true", env: map[string]string{"OMP_DISABLE_DROPIN": "true"}, want: true},
		{name: "omp_yes", env: map[string]string{"OMP_DISABLE_DROPIN": "Yes"}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ompdropin.HarnessDiscoveryDisabled(func(k string) string { return tc.env[k] })
			if got != tc.want {
				t.Fatalf("HarnessDiscoveryDisabled(%v) = %v, want %v", tc.env, got, tc.want)
			}
		})
	}
}

type fixturePaths struct {
	home       string
	cwd        string
	pigDir     string
	ompDir     string
	pluginRoot string
}

// buildNativeOmpFixture creates a full temp HOME and project CWD containing:
//   - ~/.omp/agent/config.yml, ~/.omp/agent/mcp.json, ~/.omp/agent/skills/user-omp-skill/SKILL.md, ~/.omp/agent/agents/omp-user.md
//   - ~/.pig/agent/config.yml, ~/.pig/agent/agents/pig-user.md
//   - <cwd>/.omp/config.yml, <cwd>/.omp/mcp.json, <cwd>/.mcp.json
//   - <cwd>/.omp/plugins/demo/.omp-plugin/plugin.json (with skills/ + mcpServers)
//   - <cwd>/.omp/agents/scout.md, <cwd>/.omp/rules/r.md, <cwd>/.omp/RULES.md
//   - <cwd>/.pig/config.yml, <cwd>/.pig/rules/pig-rule.md
func buildNativeOmpFixture(t *testing.T) fixturePaths {
	t.Helper()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	cwd := filepath.Join(tmp, "proj")
	pigAgentDir := filepath.Join(home, ".pig", "agent")
	ompAgentDir := filepath.Join(home, ".omp", "agent")
	pluginRoot := filepath.Join(cwd, ".omp", "plugins", "demo")

	mustWrite := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	// Native ~/.omp/agent/config.yml + ~/.pig/agent/config.yml
	mustWrite(filepath.Join(ompAgentDir, "config.yml"), "theme:\n  dark: from-omp-global\ncomposer:\n  predictionAlternatives: true\n")
	mustWrite(filepath.Join(pigAgentDir, "config.yml"), "theme:\n  dark: from-pig-global\n")

	// Project .omp/config.yml + .pig/config.yml
	mustWrite(filepath.Join(cwd, ".omp", "config.yml"), "includeWorkspaceTree: true\n")
	mustWrite(filepath.Join(cwd, ".pig", "config.yml"), "skillful: false\n")

	// Native ~/.omp/agent/mcp.json (stdio + http)
	mustWrite(filepath.Join(ompAgentDir, "mcp.json"), `{
  "mcpServers": {
    "global-stdio": {
      "command": "npx",
      "args": ["-y", "@example/global-mcp"],
      "env": {"API_KEY": "secret"},
      "description": "Global stdio server"
    },
    "global-http": {
      "type": "http",
      "url": "https://mcp.example.com/v1",
      "headers": {"Authorization": "Bearer tok"},
      "description": "Global HTTP server"
    },
    "disabled-srv": {
      "command": "echo",
      "disabled": true
    }
  }
}`)

	// Project <cwd>/.mcp.json and <cwd>/.omp/mcp.json (higher precedence overrides global-http)
	mustWrite(filepath.Join(cwd, ".mcp.json"), `{
  "mcpServers": {
    "root-mcp": {
      "command": "node",
      "args": ["server.js"]
    }
  }
}`)
	mustWrite(filepath.Join(cwd, ".omp", "mcp.json"), `{
  "mcpServers": {
    "global-http": {
      "type": "http",
      "url": "https://project-override.example.com/mcp"
    }
  }
}`)

	// Native plugin at <cwd>/.omp/plugins/demo/.omp-plugin/plugin.json
	mustWrite(filepath.Join(pluginRoot, ".omp-plugin", "plugin.json"), `{
  "name": "demo",
  "version": "1.0.0",
  "mcpServers": {
    "demo-plugin-mcp": {
      "command": "${OMP_PLUGIN_ROOT}/bin/demo-mcp",
      "args": ["--root", "${CLAUDE_PLUGIN_ROOT}"],
      "description": "Demo plugin MCP"
    }
  }
}`)
	mustWrite(filepath.Join(pluginRoot, "skills", "demo-skill", "SKILL.md"), `---
name: demo-skill
description: Demo plugin skill from .omp/plugins/demo
---
Use demo plugin carefully.
`)

	// Native user & project omp skills
	mustWrite(filepath.Join(ompAgentDir, "skills", "user-omp-skill", "SKILL.md"), `---
name: user-omp-skill
description: User-level native omp skill
---
User omp skill instructions.
`)
	mustWrite(filepath.Join(cwd, ".omp", "skills", "proj-omp-skill", "SKILL.md"), `---
name: proj-omp-skill
description: Project-level native omp skill
---
Project omp skill instructions.
`)

	// Native .omp/agents/scout.md + ~/.omp/agent/agents/omp-user.md + ~/.pig/agent/agents/pig-user.md
	mustWrite(filepath.Join(cwd, ".omp", "agents", "scout.md"), `---
name: scout
description: Custom omp project scout
tools: read, grep
---
Custom omp scout prompt.
`)
	mustWrite(filepath.Join(ompAgentDir, "agents", "omp-user.md"), `---
name: omp-user
description: User omp agent
tools: read
---
User omp agent prompt.
`)
	mustWrite(filepath.Join(pigAgentDir, "agents", "pig-user.md"), `---
name: pig-user
description: User pig agent
tools: read
---
User pig agent prompt.
`)

	// Native .omp/rules/r.md, .omp/RULES.md, and .pig/rules/pig-rule.md
	mustWrite(filepath.Join(cwd, ".omp", "rules", "r.md"), `---
description: Native omp project rule
---
Follow native omp rule r.
`)
	mustWrite(filepath.Join(cwd, ".omp", "RULES.md"), "Always follow native omp sticky RULES.md.\n")
	mustWrite(filepath.Join(cwd, ".pig", "rules", "pig-rule.md"), `---
description: Native pig project rule
---
Follow native pig rule.
`)

	return fixturePaths{
		home:       home,
		cwd:        cwd,
		pigDir:     pigAgentDir,
		ompDir:     ompAgentDir,
		pluginRoot: pluginRoot,
	}
}

func TestEndToEndDropInDiscoveryDefaultON(t *testing.T) {
	t.Setenv("PIG_DISABLE_HARNESS_DISCOVERY", "")
	t.Setenv("OMP_DISABLE_DROPIN", "")
	f := buildNativeOmpFixture(t)
	t.Setenv("HOME", f.home)
	t.Setenv("USERPROFILE", f.home)
	t.Setenv("PIG_CODING_AGENT_DIR", f.pigDir)
	t.Setenv("PI_CODING_AGENT_DIR", f.ompDir)
	// 1. Settings: ~/.omp/agent/config.yml + .omp/config.yml are merged under ~/.pig + .pig.
	store, err := settings.NewStore(settings.StoreOptions{
		AgentDir:       f.pigDir,
		OmpAgentDir:    f.ompDir,
		Cwd:            f.cwd,
		HomeDir:        f.home,
		ProjectTrusted: true,
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if got := store.String("theme.dark"); got != "from-pig-global" {
		t.Errorf("theme.dark = %q, want from-pig-global (pig wins)", got)
	}
	if !store.Bool("composer.predictionAlternatives") {
		t.Error("expected composer.predictionAlternatives=true from ~/.omp/agent/config.yml fallback")
	}
	if !store.Bool("includeWorkspaceTree") {
		t.Error("expected includeWorkspaceTree=true from .omp/config.yml fallback")
	}
	if store.Bool("skillful") {
		t.Error("expected skillful=false from .pig/config.yml")
	}

	// 2. Agents: .omp/agents/scout.md overrides bundled scout; ~/.omp/agent/agents/omp-user.md and ~/.pig/agent/agents/pig-user.md found.
	agRes := agents.DiscoverAgents(agents.DiscoverOptions{
		Cwd:            f.cwd,
		Home:           f.home,
		AgentDir:       f.pigDir,
		ConfigDirName:  ".pig",
		ProjectTrusted: true,
	})
	byName := map[string]agents.AgentDefinition{}
	for _, a := range agRes.Agents {
		byName[a.Name] = a
	}
	if sc, ok := byName["scout"]; !ok || sc.Source != agents.SourceProject || sc.Description != "Custom omp project scout" {
		t.Errorf("expected custom .omp/agents/scout.md to be discovered, got %+v", sc)
	}
	if _, ok := byName["omp-user"]; !ok {
		t.Error("expected ~/.omp/agent/agents/omp-user.md to be discovered")
	}
	if _, ok := byName["pig-user"]; !ok {
		t.Error("expected ~/.pig/agent/agents/pig-user.md to be discovered")
	}

	// 3. Rules: .omp/rules/r.md, .omp/RULES.md, and .pig/rules/pig-rule.md discovered.
	ruleRes := prompt.DiscoverRules(f.cwd, f.pigDir, f.home, prompt.RuleDiscoveryOptions{})
	ruleNames := map[string]bool{}
	for _, r := range ruleRes.Rulebook {
		ruleNames[r.Name] = true
	}
	if !ruleNames["r"] {
		t.Errorf("expected .omp/rules/r.md to be discovered, got %v", ruleNames)
	}
	if !ruleNames["pig-rule"] {
		t.Errorf("expected .pig/rules/pig-rule.md to be discovered, got %v", ruleNames)
	}
	sticky := prompt.DiscoverStickyRules(f.cwd, f.pigDir, f.home)
	if len(sticky) != 1 || sticky[0].Name != "RULES@project" {
		t.Errorf("expected .omp/RULES.md sticky rule, got %+v", sticky)
	}

	// 4. Native omp MCP servers, plugins, and skills.
	dropRes := ompdropin.Discover(ompdropin.DiscoverOptions{Home: f.home, Cwd: f.cwd, ProjectTrusted: true})
	if dropRes.Disabled {
		t.Fatal("expected drop-in discovery to be enabled by default")
	}
	mcpMap := map[string]ompdropin.DiscoveredMCPServer{}
	for _, srv := range dropRes.MCPServers {
		mcpMap[srv.Name] = srv
	}
	if _, ok := mcpMap["disabled-srv"]; ok {
		t.Error("disabled-srv should be skipped")
	}
	if srv, ok := mcpMap["global-stdio"]; !ok || srv.Config.Command != "npx" || srv.Config.Type != "stdio" {
		t.Errorf("global-stdio = %+v, want npx stdio", srv)
	}
	if srv, ok := mcpMap["global-http"]; !ok || srv.Config.URL != "https://project-override.example.com/mcp" {
		t.Errorf("global-http = %+v, want project .omp/mcp.json override URL", srv)
	}
	if _, ok := mcpMap["root-mcp"]; !ok {
		t.Error("expected <cwd>/.mcp.json root-mcp to be discovered")
	}
	if srv, ok := mcpMap["demo-plugin-mcp"]; !ok {
		t.Error("expected demo-plugin-mcp from .omp/plugins/demo/.omp-plugin/plugin.json")
	} else {
		wantCmd := filepath.Join(f.pluginRoot, "bin", "demo-mcp")
		if srv.Config.Command != wantCmd {
			t.Errorf("demo-plugin-mcp command = %q, want %q", srv.Config.Command, wantCmd)
		}
		if len(srv.Config.Args) != 2 || srv.Config.Args[1] != f.pluginRoot {
			t.Errorf("demo-plugin-mcp args = %v, want [--root %s]", srv.Config.Args, f.pluginRoot)
		}
	}

	skillNames := map[string]bool{}
	for _, s := range dropRes.Skills {
		skillNames[s.Name] = true
	}
	for _, want := range []string{"demo-skill", "user-omp-skill", "proj-omp-skill"} {
		if !skillNames[want] {
			t.Errorf("missing expected native omp skill %q (got %v)", want, skillNames)
		}
	}

	// 5. BridgeSessionMCP via live sdk.Extension session_start registers all discovered MCP servers.
	writeStoredTrust(t, f.pigDir, f.cwd, true)
	registered := runMCPBridgeOverFakeHost(t, f.cwd, nil)
	for _, want := range []string{"demo-plugin-mcp", "global-http", "global-stdio", "root-mcp"} {
		if !slices.Contains(registered, want) {
			t.Errorf("expected RegisterMcpServer(%q) on session_start; got %v", want, registered)
		}
	}
}

func TestEndToEndDropInOptOut(t *testing.T) {
	for _, toggleEnv := range []string{"PIG_DISABLE_HARNESS_DISCOVERY", "OMP_DISABLE_DROPIN"} {
		t.Run(toggleEnv, func(t *testing.T) {
			t.Setenv("PIG_DISABLE_HARNESS_DISCOVERY", "")
			t.Setenv("OMP_DISABLE_DROPIN", "")
			t.Setenv(toggleEnv, "1")

			f := buildNativeOmpFixture(t)
			t.Setenv("HOME", f.home)
			t.Setenv("USERPROFILE", f.home)

			// 1. Settings: ~/.omp/agent/config.yml and .omp/config.yml MUST be ignored; ~/.pig + .pig still work.
			store, err := settings.NewStore(settings.StoreOptions{
				AgentDir:       f.pigDir,
				OmpAgentDir:    f.ompDir,
				Cwd:            f.cwd,
				HomeDir:        f.home,
				ProjectTrusted: true,
			})
			if err != nil {
				t.Fatalf("NewStore: %v", err)
			}
			if got := store.String("theme.dark"); got != "from-pig-global" {
				t.Errorf("theme.dark = %q, want from-pig-global", got)
			}
			if store.Bool("composer.predictionAlternatives") {
				t.Error("opt-out failed: leaked composer.predictionAlternatives from ~/.omp/agent/config.yml")
			}
			if store.Bool("includeWorkspaceTree") {
				t.Error("opt-out failed: leaked includeWorkspaceTree from .omp/config.yml")
			}
			if store.Bool("skillful") {
				t.Error("expected .pig/config.yml skillful=false to remain active")
			}

			// 2. Agents: .omp/agents/scout.md and ~/.omp/agent/agents/omp-user.md suppressed; ~/.pig/agent/agents/pig-user.md works.
			agRes := agents.DiscoverAgents(agents.DiscoverOptions{
				Cwd:           f.cwd,
				Home:          f.home,
				AgentDir:      f.pigDir,
				ConfigDirName: ".pig",
			})
			byName := map[string]agents.AgentDefinition{}
			for _, a := range agRes.Agents {
				byName[a.Name] = a
			}
			if sc, ok := byName["scout"]; ok && sc.Source == agents.SourceProject {
				t.Errorf("opt-out failed: leaked project .omp/agents/scout.md (%+v)", sc)
			}
			if _, ok := byName["omp-user"]; ok {
				t.Error("opt-out failed: leaked ~/.omp/agent/agents/omp-user.md")
			}
			if _, ok := byName["pig-user"]; !ok {
				t.Error("expected ~/.pig/agent/agents/pig-user.md to remain active under opt-out")
			}

			// 3. Rules: .omp/rules/r.md and .omp/RULES.md suppressed; .pig/rules/pig-rule.md works.
			ruleRes := prompt.DiscoverRules(f.cwd, f.pigDir, f.home, prompt.RuleDiscoveryOptions{})
			ruleNames := map[string]bool{}
			for _, r := range ruleRes.Rulebook {
				ruleNames[r.Name] = true
			}
			if ruleNames["r"] {
				t.Error("opt-out failed: leaked .omp/rules/r.md")
			}
			if !ruleNames["pig-rule"] {
				t.Error("expected .pig/rules/pig-rule.md to remain active under opt-out")
			}
			if sticky := prompt.DiscoverStickyRules(f.cwd, f.pigDir, f.home); len(sticky) != 0 {
				t.Errorf("opt-out failed: leaked .omp/RULES.md sticky rules: %+v", sticky)
			}

			// 4. Drop-in discovery returns empty with Disabled=true.
			dropRes := ompdropin.Discover(ompdropin.DiscoverOptions{Home: f.home, Cwd: f.cwd})
			if !dropRes.Disabled {
				t.Error("expected dropRes.Disabled == true")
			}
			if len(dropRes.MCPServers) != 0 || len(dropRes.Skills) != 0 || len(dropRes.Plugins) != 0 {
				t.Errorf("opt-out failed: expected empty discovery result, got %+v", dropRes)
			}

			// 5. BridgeSessionMCP registers zero servers on session_start.
			registered := runMCPBridgeOverFakeHost(t, f.cwd, nil)
			if len(registered) != 0 {
				t.Errorf("opt-out failed: expected zero RegisterMcpServer calls, got %v", registered)
			}
		})
	}
}

func TestBridgeSessionMCPSkipsExistingServers(t *testing.T) {
	t.Setenv("PIG_DISABLE_HARNESS_DISCOVERY", "")
	t.Setenv("OMP_DISABLE_DROPIN", "")
	f := buildNativeOmpFixture(t)
	t.Setenv("HOME", f.home)
	t.Setenv("USERPROFILE", f.home)
	t.Setenv("PIG_CODING_AGENT_DIR", f.pigDir)
	t.Setenv("PI_CODING_AGENT_DIR", f.ompDir)

	writeStoredTrust(t, f.pigDir, f.cwd, true)
	registered := runMCPBridgeOverFakeHost(t, f.cwd, []string{"global-stdio"})
	if slices.Contains(registered, "global-stdio") {
		t.Errorf("expected already-registered global-stdio to be skipped, got %v", registered)
	}
	if !slices.Contains(registered, "demo-plugin-mcp") {
		t.Errorf("expected demo-plugin-mcp to be registered, got %v", registered)
	}
}

// runMCPBridgeOverFakeHost runs a minimal in-memory PiG extension wire host for
// ompdropin.Register, fires session_start, and returns the names of MCP servers
// registered via registerMcpServer.
func runMCPBridgeOverFakeHost(t *testing.T, cwd string, preExisting []string) []string {
	t.Helper()
	hostConn, extConn := net.Pipe()
	defer func() {
		_ = hostConn.Close()
		_ = extConn.Close()
	}()

	ext := sdk.New("ompdropin-test")
	ompdropin.Register(ext)

	runDone := make(chan error, 1)
	go func() {
		runDone <- ext.RunWithConn(extConn)
	}()

	type wireFrame struct {
		Type     string `json:"type"`
		ID       string `json:"id,omitempty"`
		Register *struct {
			Handlers []struct {
				Event     string `json:"event"`
				HandlerID int    `json:"handler_id"`
			} `json:"handlers"`
		} `json:"register,omitempty"`
		Call *struct {
			Method string          `json:"method"`
			Args   json.RawMessage `json:"args"`
		} `json:"call,omitempty"`
		Response *struct {
			Result json.RawMessage `json:"result"`
		} `json:"response,omitempty"`
	}

	var writeMu sync.Mutex
	writeFrame := func(v any) {
		data, err := json.Marshal(v)
		if err != nil {
			t.Errorf("marshal frame: %v", err)
			return
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = binary.Write(hostConn, binary.BigEndian, uint32(len(data)))
		_, _ = hostConn.Write(data)
	}
	readFrame := func() (wireFrame, error) {
		var n uint32
		if err := binary.Read(hostConn, binary.BigEndian, &n); err != nil {
			return wireFrame{}, err
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(hostConn, buf); err != nil {
			return wireFrame{}, err
		}
		var f wireFrame
		err := json.Unmarshal(buf, &f)
		return f, err
	}

	// Read register frame.
	reg, err := readFrame()
	if err != nil || reg.Type != "register" || reg.Register == nil {
		t.Fatalf("expected register frame, got %+v (err=%v)", reg, err)
	}
	var sessionStartHandlerID int = -1
	for _, h := range reg.Register.Handlers {
		if h.Event == sdk.EventSessionStart {
			sessionStartHandlerID = h.HandlerID
			break
		}
	}
	if sessionStartHandlerID < 0 {
		t.Fatal("ompdropin.Register did not register a session_start handler")
	}

	// Build initial replicated mcpServers list.
	var serversList []map[string]any
	for _, name := range preExisting {
		serversList = append(serversList, map[string]any{
			"name":   name,
			"config": map[string]any{"command": "existing"},
		})
	}
	if serversList == nil {
		serversList = []map[string]any{}
	}

	// Send ready frame.
	stateObj := map[string]any{
		"sessionId": "test-session",
		"session": map[string]any{
			"sessionId": "test-session",
			"cwd":       cwd,
		},
		"mcpServers": serversList,
	}
	stateRaw, _ := json.Marshal(stateObj)
	writeFrame(map[string]any{
		"type": "ready",
		"ready": map[string]any{
			"session_name": "",
			"cwd":          cwd,
			"mode":         "tui",
			"width":        80,
			"state":        json.RawMessage(stateRaw),
		},
	})

	var (
		mu         sync.Mutex
		registered []string
		doneCh     = make(chan struct{})
	)

	go func() {
		defer close(doneCh)
		for {
			f, err := readFrame()
			if err != nil {
				return
			}
			switch f.Type {
			case "call":
				if f.Call == nil {
					continue
				}
				go func(f wireFrame) {
					var args map[string]any
					_ = json.Unmarshal(f.Call.Args, &args)
					var res any = map[string]any{}
					switch f.Call.Method {
					case "isProjectTrusted":
						res = map[string]any{"trusted": true}
					case "sessionRead":
						m, _ := args["method"].(string)
						switch m {
						case "getSessionId":
							res = "test-session"
						case "getCwd":
							res = cwd
						}
					case "registerMcpServer":
						name, _ := args["name"].(string)
						mu.Lock()
						registered = append(registered, name)
						serversList = append(serversList, map[string]any{
							"name":   name,
							"config": args["config"],
						})
						snap := append([]map[string]any(nil), serversList...)
						mu.Unlock()
						res = map[string]any{"servers": snap}
					}
					rawRes, _ := json.Marshal(res)
					writeFrame(map[string]any{
						"type": "call_result",
						"id":   f.ID,
						"call_result": map[string]any{
							"result": json.RawMessage(rawRes),
						},
					})
				}(f)
			case "response":
				if f.ID == "ev-1" {
					return
				}
			}
		}
	}()

	// Fire session_start event.
	writeFrame(map[string]any{
		"type": "request",
		"id":   "ev-1",
		"request": map[string]any{
			"method":     "event",
			"event":      sdk.EventSessionStart,
			"handler_id": sessionStartHandlerID,
			"args":       json.RawMessage(`{}`),
		},
	})

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for session_start event response")
	}

	_ = hostConn.Close()
	<-runDone

	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), registered...)
}

func TestHarnessDiscoveryDisabledForPrecedence(t *testing.T) {
	tmp := t.TempDir()
	cwd := filepath.Join(tmp, "project")
	agentDir := filepath.Join(tmp, "agent")
	if err := os.MkdirAll(filepath.Join(cwd, ".pig"), 0o755); err != nil {
		t.Fatalf("mkdir project .pig: %v", err)
	}
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatalf("mkdir agentDir: %v", err)
	}

	emptyEnv := func(string) string { return "" }

	// Default (no files, no env): enabled (disabled=false).
	if ompdropin.HarnessDiscoveryDisabledFor(cwd, agentDir, emptyEnv) {
		t.Fatal("expected default to be enabled (disabled=false)")
	}

	// Global settings.json harnessDiscovery=false disables discovery.
	globalPath := filepath.Join(agentDir, "settings.json")
	if err := os.WriteFile(globalPath, []byte(`{"harnessDiscovery": false}`), 0o600); err != nil {
		t.Fatalf("write global settings: %v", err)
	}
	if !ompdropin.HarnessDiscoveryDisabledFor(cwd, agentDir, emptyEnv) {
		t.Fatal("expected global harnessDiscovery=false to disable discovery")
	}

	// Project settings.json harnessDiscovery=true must NEVER override a global false opt-out.
	projPath := filepath.Join(cwd, ".pig", "settings.json")
	if err := os.WriteFile(projPath, []byte(`{"harnessDiscovery": true}`), 0o600); err != nil {
		t.Fatalf("write project settings: %v", err)
	}
	if !ompdropin.HarnessDiscoveryDisabledFor(cwd, agentDir, emptyEnv) {
		t.Fatal("expected global harnessDiscovery=false to stay disabled despite project true")
	}
	// Env var truthy overrides project settings.json true.
	if !ompdropin.HarnessDiscoveryDisabledFor(cwd, agentDir, func(k string) string {
		if k == "PIG_DISABLE_HARNESS_DISCOVERY" {
			return "1"
		}
		return ""
	}) {
		t.Fatal("expected PIG_DISABLE_HARNESS_DISCOVERY=1 to override project settings.json true")
	}
	if !ompdropin.HarnessDiscoveryDisabledFor(cwd, agentDir, func(k string) string {
		if k == "OMP_DISABLE_DROPIN" {
			return "true"
		}
		return ""
	}) {
		t.Fatal("expected OMP_DISABLE_DROPIN=true to override project settings.json true")
	}

	// Env var explicit falsy overrides project settings.json false.
	if err := os.WriteFile(projPath, []byte(`{"harnessDiscovery": false}`), 0o600); err != nil {
		t.Fatalf("write project settings false: %v", err)
	}
	if !ompdropin.HarnessDiscoveryDisabledFor(cwd, agentDir, emptyEnv) {
		t.Fatal("expected project harnessDiscovery=false to disable discovery")
	}
	if ompdropin.HarnessDiscoveryDisabledFor(cwd, agentDir, func(k string) string {
		if k == "PIG_DISABLE_HARNESS_DISCOVERY" {
			return "0"
		}
		return ""
	}) {
		t.Fatal("expected PIG_DISABLE_HARNESS_DISCOVERY=0 to override settings.json false")
	}
	if ompdropin.HarnessDiscoveryDisabledFor(cwd, agentDir, func(k string) string {
		if k == "OMP_DISABLE_DROPIN" {
			return "no"
		}
		return ""
	}) {
		t.Fatal("expected OMP_DISABLE_DROPIN=no to override settings.json false")
	}
}

func TestSetHarnessDiscoverySettingPreservesOtherKeys(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "nested", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	initial := `{
  "theme": "dark",
  "nested": {"a": 1, "b": "keep"},
  "list": ["x", "y"]
}`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatalf("write initial: %v", err)
	}

	if err := ompdropin.SetHarnessDiscoverySetting(path, false); err != nil {
		t.Fatalf("SetHarnessDiscoverySetting(false): %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat settings.json: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("file mode = %04o, want 0600", perm)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal settings.json: %v", err)
	}
	if v, ok := got["harnessDiscovery"].(bool); !ok || v != false {
		t.Errorf("harnessDiscovery = %#v, want false", got["harnessDiscovery"])
	}
	if got["theme"] != "dark" {
		t.Errorf("theme = %#v, want dark", got["theme"])
	}
	nested, ok := got["nested"].(map[string]any)
	if !ok || nested["b"] != "keep" {
		t.Errorf("nested = %#v, want preserved", got["nested"])
	}
	list, ok := got["list"].([]any)
	if !ok || len(list) != 2 || list[0] != "x" || list[1] != "y" {
		t.Errorf("list = %#v, want [x y]", got["list"])
	}

	// Toggle back to true and verify other keys still preserved.
	if err := ompdropin.SetHarnessDiscoverySetting(path, true); err != nil {
		t.Fatalf("SetHarnessDiscoverySetting(true): %v", err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("read settings.json after toggle: %v", err)
	}
	got = nil
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal after toggle: %v", err)
	}
	if v, ok := got["harnessDiscovery"].(bool); !ok || v != true {
		t.Errorf("harnessDiscovery = %#v, want true", got["harnessDiscovery"])
	}
	if got["theme"] != "dark" {
		t.Errorf("theme = %#v, want dark", got["theme"])
	}
}

type dropInNotify struct {
	Message string
	Level   string
}

// runDropInCommandsOverFakeHost boots ompdropin.Register over a minimal wire
// host, executes each /dropin invocation in order, and returns the emitted UI
// notifications for each call.
func runDropInCommandsOverFakeHost(t *testing.T, cwd string, argList []string) [][]dropInNotify {
	t.Helper()
	hostConn, extConn := net.Pipe()
	defer func() {
		_ = hostConn.Close()
		_ = extConn.Close()
	}()

	ext := sdk.New("ompdropin-cmd-test")
	ompdropin.Register(ext)

	runDone := make(chan error, 1)
	go func() {
		runDone <- ext.RunWithConn(extConn)
	}()

	type wireFrame struct {
		Type     string `json:"type"`
		ID       string `json:"id,omitempty"`
		Register *struct {
			Commands []struct {
				Name string `json:"name"`
			} `json:"commands"`
		} `json:"register,omitempty"`
		Call *struct {
			Method string          `json:"method"`
			Args   json.RawMessage `json:"args"`
		} `json:"call,omitempty"`
		Response *struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error,omitempty"`
		} `json:"response,omitempty"`
	}

	var writeMu sync.Mutex
	writeFrame := func(v any) {
		data, err := json.Marshal(v)
		if err != nil {
			t.Errorf("marshal frame: %v", err)
			return
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = binary.Write(hostConn, binary.BigEndian, uint32(len(data)))
		_, _ = hostConn.Write(data)
	}
	readFrame := func() (wireFrame, error) {
		var n uint32
		if err := binary.Read(hostConn, binary.BigEndian, &n); err != nil {
			return wireFrame{}, err
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(hostConn, buf); err != nil {
			return wireFrame{}, err
		}
		var f wireFrame
		err := json.Unmarshal(buf, &f)
		return f, err
	}

	reg, err := readFrame()
	if err != nil || reg.Type != "register" || reg.Register == nil {
		t.Fatalf("expected register frame, got %+v (err=%v)", reg, err)
	}
	hasDropin := false
	for _, c := range reg.Register.Commands {
		if c.Name == "dropin" {
			hasDropin = true
			break
		}
	}
	if !hasDropin {
		t.Fatalf("ompdropin.Register did not register /dropin command; got %+v", reg.Register.Commands)
	}

	stateObj := map[string]any{
		"sessionId": "cmd-test-session",
		"session": map[string]any{
			"sessionId": "cmd-test-session",
			"cwd":       cwd,
		},
		"mcpServers": []any{},
	}
	stateRaw, _ := json.Marshal(stateObj)
	writeFrame(map[string]any{
		"type": "ready",
		"ready": map[string]any{
			"session_name": "",
			"cwd":          cwd,
			"mode":         "tui",
			"width":        80,
			"state":        json.RawMessage(stateRaw),
		},
	})

	var (
		mu       sync.Mutex
		curNotes []dropInNotify
		respCh   = make(chan wireFrame, 8)
	)

	go func() {
		for {
			f, err := readFrame()
			if err != nil {
				return
			}
			switch f.Type {
			case "call":
				if f.Call == nil {
					continue
				}
				go func(f wireFrame) {
					var args map[string]any
					_ = json.Unmarshal(f.Call.Args, &args)
					var res any = map[string]any{}
					switch f.Call.Method {
					case "ui.notify":
						msg, _ := args["message"].(string)
						lvl, _ := args["level"].(string)
						mu.Lock()
						curNotes = append(curNotes, dropInNotify{Message: msg, Level: lvl})
						mu.Unlock()
					case "sessionRead":
						m, _ := args["method"].(string)
						switch m {
						case "getSessionId":
							res = "cmd-test-session"
						case "getCwd":
							res = cwd
						}
					}
					rawRes, _ := json.Marshal(res)
					writeFrame(map[string]any{
						"type": "call_result",
						"id":   f.ID,
						"call_result": map[string]any{
							"result": json.RawMessage(rawRes),
						},
					})
				}(f)
			case "response":
				respCh <- f
			}
		}
	}()

	all := make([][]dropInNotify, 0, len(argList))
	for idx, cmdArgs := range argList {
		mu.Lock()
		curNotes = nil
		mu.Unlock()

		reqID := "cmd-" + string(rune('1'+idx))
		writeFrame(map[string]any{
			"type": "request",
			"id":   reqID,
			"request": map[string]any{
				"method": "command",
				"tool":   "dropin",
				"args":   cmdArgs,
			},
		})

		select {
		case resp := <-respCh:
			if resp.Response != nil && resp.Response.Error != nil {
				t.Fatalf("/dropin %q returned error: %s", cmdArgs, resp.Response.Error.Message)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for /dropin %q response", cmdArgs)
		}

		mu.Lock()
		all = append(all, append([]dropInNotify(nil), curNotes...))
		mu.Unlock()
	}

	_ = hostConn.Close()
	<-runDone
	return all
}

func TestDropInSlashCommand(t *testing.T) {
	t.Setenv("PIG_DISABLE_HARNESS_DISCOVERY", "")
	t.Setenv("OMP_DISABLE_DROPIN", "")
	f := buildNativeOmpFixture(t)
	t.Setenv("HOME", f.home)
	t.Setenv("USERPROFILE", f.home)
	agentDir := filepath.Join(f.home, ".pig", "agent")
	t.Setenv("PIG_CODING_AGENT_DIR", agentDir)

	// Seed unrelated key in global settings.json so we verify /dropin off preserves it.
	globalSettings := filepath.Join(agentDir, "settings.json")
	if err := os.WriteFile(globalSettings, []byte(`{"keepMe": "yes"}`), 0o600); err != nil {
		t.Fatalf("write global settings: %v", err)
	}

	notes := runDropInCommandsOverFakeHost(t, f.cwd, []string{
		"status",
		"off",
		"status",
		"on --project",
		"status",
	})
	if len(notes) != 5 {
		t.Fatalf("expected 5 command outputs, got %d", len(notes))
	}

	// 1. Initial /dropin status: enabled (default), lists MCP servers and skills.
	if len(notes[0]) == 0 {
		t.Fatal("/dropin status produced no notification")
	}
	status0 := notes[0][0].Message
	if !strings.Contains(status0, "enabled") || !strings.Contains(status0, "default") {
		t.Errorf("initial status missing enabled/default: %s", status0)
	}
	if !strings.Contains(status0, "global-stdio") || !strings.Contains(status0, "user-omp-skill") {
		t.Errorf("initial status missing discovered MCP/skill: %s", status0)
	}

	// 2. /dropin off writes global settings.json and notifies reload hint.
	if len(notes[1]) == 0 || !strings.Contains(notes[1][0].Message, "/reload") {
		t.Errorf("/dropin off notification missing /reload hint: %+v", notes[1])
	}
	rawGlobal, err := os.ReadFile(globalSettings)
	if err != nil {
		t.Fatalf("read global settings.json: %v", err)
	}
	var globalObj map[string]any
	if err := json.Unmarshal(rawGlobal, &globalObj); err != nil {
		t.Fatalf("unmarshal global settings.json: %v", err)
	}
	if v, ok := globalObj["harnessDiscovery"].(bool); !ok || v != false {
		t.Errorf("global harnessDiscovery = %#v, want false", globalObj["harnessDiscovery"])
	}
	if globalObj["keepMe"] != "yes" {
		t.Errorf("global keepMe = %#v, want yes", globalObj["keepMe"])
	}

	// 3. /dropin status now reports disabled via global settings.json.
	status2 := notes[2][0].Message
	if !strings.Contains(status2, "disabled") || !strings.Contains(status2, "global settings.json") {
		t.Errorf("status after /dropin off = %s", status2)
	}

	// 4. /dropin on --project writes <cwd>/.pig/settings.json.
	if len(notes[3]) == 0 || !strings.Contains(notes[3][0].Message, "/reload") {
		t.Errorf("/dropin on --project notification missing /reload hint: %+v", notes[3])
	}
	projSettings := filepath.Join(f.cwd, ".pig", "settings.json")
	rawProj, err := os.ReadFile(projSettings)
	if err != nil {
		t.Fatalf("read project settings.json: %v", err)
	}
	var projObj map[string]any
	if err := json.Unmarshal(rawProj, &projObj); err != nil {
		t.Fatalf("unmarshal project settings.json: %v", err)
	}
	if v, ok := projObj["harnessDiscovery"].(bool); !ok || v != true {
		t.Errorf("project harnessDiscovery = %#v, want true", projObj["harnessDiscovery"])
	}

	// 5. /dropin status still reports disabled via global settings.json because
	// a project harnessDiscovery=true must never override a global opt-out.
	status4 := notes[4][0].Message
	if !strings.Contains(status4, "disabled") || !strings.Contains(status4, "global settings.json") {
		t.Errorf("status after /dropin on --project = %s", status4)
	}
}

func writeStoredTrust(t *testing.T, agentDir, cwd string, trusted bool) {
	t.Helper()
	t.Setenv("PIG_CODING_AGENT_DIR", agentDir)
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	realCwd := cwd
	if abs, err := filepath.Abs(cwd); err == nil {
		realCwd = abs
	}
	if resolved, err := filepath.EvalSymlinks(realCwd); err == nil {
		realCwd = resolved
	}
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]bool{realCwd: trusted})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "trust.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
