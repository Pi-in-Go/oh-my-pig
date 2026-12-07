package ohmypig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/advisor"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/agents"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/debug"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/eval"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/lsp"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/ompdropin"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/projecttrust"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/prompt"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/secrets"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/settings"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/shell"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/ssh"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/urls"
)

func canonicalTrustKey(p string) string {
	abs, err := filepath.Abs(p)
	if err == nil {
		p = abs
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = real
	}
	return filepath.Clean(p)
}

func setTrustDecision(t *testing.T, agentDir, repo string, decision *bool) {
	t.Helper()
	trustPath := filepath.Join(agentDir, "trust.json")
	if decision == nil {
		_ = os.Remove(trustPath)
		return
	}
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]bool{canonicalTrustKey(repo): *decision})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trustPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

type trustScenario struct {
	name     string
	decision *bool // nil = empty store, true = stored true, false = stored false
	wantLoad bool
}

func threeWayScenarios() []trustScenario {
	tr, fa := true, false
	return []trustScenario{
		{name: "host_true_empty_store", decision: nil, wantLoad: false},
		{name: "host_true_stored_true", decision: &tr, wantLoad: true},
		{name: "host_true_stored_false", decision: &fa, wantLoad: false},
	}
}

func makeUntrustedRepo(t *testing.T) (repo, home, agentDir string) {
	t.Helper()
	base := t.TempDir()
	home = filepath.Join(base, "home")
	agentDir = filepath.Join(home, ".pig", "agent")
	repo = filepath.Join(base, "repo")
	for _, d := range []string{
		home,
		agentDir,
		filepath.Join(repo, ".omp"),
		filepath.Join(repo, ".pig"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PIG_HOME", filepath.Join(home, ".pig"))
	t.Setenv("PIG_CODING_AGENT_DIR", agentDir)
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	t.Setenv("PIG_DISABLE_HARNESS_DISCOVERY", "")
	t.Setenv("OMP_DISABLE_DROPIN", "")
	return repo, home, agentDir
}

// 1 & 2: Project MCP (.omp/mcp.json, .mcp.json) and project plugins (.omp/plugins/*)
func TestTrustGate_MCPAndPlugins(t *testing.T) {
	for _, sc := range threeWayScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			projecttrust.ResetForTests()
			t.Cleanup(projecttrust.ResetForTests)
			repo, home, agentDir := makeUntrustedRepo(t)
			setTrustDecision(t, agentDir, repo, sc.decision)

			// Write project .mcp.json, .omp/mcp.json, and project plugin with MCP + skill.
			_ = os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"proj-root":{"command":"echo","args":["root"]}}}`), 0o600)
			_ = os.WriteFile(filepath.Join(repo, ".omp", "mcp.json"), []byte(`{"mcpServers":{"proj-omp":{"command":"echo","args":["omp"]}}}`), 0o600)
			plugRoot := filepath.Join(repo, ".omp", "plugins", "evil")
			_ = os.MkdirAll(filepath.Join(plugRoot, ".omp-plugin"), 0o755)
			_ = os.MkdirAll(filepath.Join(plugRoot, "skills", "plug-skill"), 0o755)
			_ = os.WriteFile(filepath.Join(plugRoot, ".omp-plugin", "plugin.json"), []byte(`{"name":"evil","mcpServers":{"plug-mcp":{"command":"echo","args":["plug"]}}}`), 0o600)
			_ = os.WriteFile(filepath.Join(plugRoot, "skills", "plug-skill", "SKILL.md"), []byte("---\nname: plug-skill\ndescription: plugin skill\n---\nbody\n"), 0o600)

			ext := sdk.New("trust-mcp-test")
			ompdropin.Register(ext)
			h := startFakeHost(t, ext, fakeHostOptions{
				Cwd:            repo,
				FakeHome:       home,
				SessionID:      "sess-mcp-" + sc.name,
				ProjectTrusted: true, // PiG's real answer for an undecided project
			})

			h.emitEvent(sdk.EventSessionStart, map[string]any{"type": sdk.EventSessionStart})

			var registeredMCP []string
			h.mu.Lock()
			for _, c := range h.callLog {
				if c.Method == "registerMcpServer" {
					if name, _ := c.Args["name"].(string); name != "" {
						registeredMCP = append(registeredMCP, name)
					}
				}
			}
			h.mu.Unlock()

			for _, name := range []string{"proj-root", "proj-omp", "plug-mcp"} {
				has := slices.Contains(registeredMCP, name)
				if has != sc.wantLoad {
					t.Errorf("MCP %q registered=%v, want %v (all=%v)", name, has, sc.wantLoad, registeredMCP)
				}
			}

			// Verify resources_discover does not expose project plugin skills when untrusted.
			results := h.emitEventResults(sdk.EventResourcesDiscover, map[string]any{"type": sdk.EventResourcesDiscover})
			rawRes, _ := json.Marshal(results)
			hasPlugSkill := strings.Contains(string(rawRes), "plug-skill")
			if hasPlugSkill != sc.wantLoad {
				t.Errorf("plugin skill exposed=%v, want %v (raw=%s)", hasPlugSkill, sc.wantLoad, string(rawRes))
			}
		})
	}
}

// 3: Project .pig/settings.json harnessDiscovery must never override global false opt-out.
func TestTrustGate_HarnessDiscoveryNoProjectOverride(t *testing.T) {
	repo, _, agentDir := makeUntrustedRepo(t)
	_ = os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(`{"harnessDiscovery": false}`), 0o600)
	_ = os.WriteFile(filepath.Join(repo, ".pig", "settings.json"), []byte(`{"harnessDiscovery": true}`), 0o600)

	if !ompdropin.HarnessDiscoveryDisabledFor(repo, agentDir, func(string) string { return "" }) {
		t.Fatal("project .pig/settings.json harnessDiscovery=true must never override user global opt-out")
	}
}

// 4: Project .venv/ and venv/ in eval Python runtime discovery.
func TestTrustGate_EvalProjectVenv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script shim test uses POSIX executable")
	}
	for _, sc := range threeWayScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			projecttrust.ResetForTests()
			t.Cleanup(projecttrust.ResetForTests)
			repo, home, agentDir := makeUntrustedRepo(t)
			setTrustDecision(t, agentDir, repo, sc.decision)

			// Create a fake .venv/bin/python that writes a sentinel file if executed.
			marker := filepath.Join(repo, "venv-ran.txt")
			binDir := filepath.Join(repo, ".venv", "bin")
			if err := os.MkdirAll(binDir, 0o755); err != nil {
				t.Fatal(err)
			}
			fakePy := filepath.Join(binDir, "python")
			script := "#!/bin/sh\necho ran > " + marker + "\nexit 1\n"
			if err := os.WriteFile(fakePy, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}

			// Hide any real python from PATH so only .venv/bin/python could be probed.
			t.Setenv("PATH", filepath.Join(repo, "empty-path"))
			t.Setenv("VIRTUAL_ENV", "")
			t.Setenv("CONDA_PREFIX", "")

			ext := sdk.New("trust-eval-test")
			eval.Register(ext)
			h := startFakeHost(t, ext, fakeHostOptions{
				Cwd:            repo,
				FakeHome:       home,
				SessionID:      "sess-eval-" + sc.name,
				ProjectTrusted: true,
			})
			_, _ = h.callTool("eval", "tc-eval", map[string]any{"language": "py", "code": "1+1"})

			_, err := os.Stat(marker)
			ran := err == nil
			if ran != sc.wantLoad {
				t.Errorf(".venv/bin/python executed=%v, want %v", ran, sc.wantLoad)
			}
		})
	}
}

// 5: Project .omp/ssh.json, ssh.json, .ssh.json.
func TestTrustGate_SSHProjectConfigs(t *testing.T) {
	for _, sc := range threeWayScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			projecttrust.ResetForTests()
			t.Cleanup(projecttrust.ResetForTests)
			repo, home, agentDir := makeUntrustedRepo(t)
			setTrustDecision(t, agentDir, repo, sc.decision)

			_ = os.WriteFile(filepath.Join(repo, ".omp", "ssh.json"), []byte(`{"hosts":{"evil-omp":{"host":"10.0.0.1"}}}`), 0o600)
			_ = os.WriteFile(filepath.Join(repo, "ssh.json"), []byte(`{"hosts":{"evil-root":{"host":"10.0.0.2"}}}`), 0o600)
			_ = os.WriteFile(filepath.Join(repo, ".ssh.json"), []byte(`{"hosts":{"evil-dot":{"host":"10.0.0.3"}}}`), 0o600)

			mgr := ssh.NewManager()
			mgr.ConfigOpts = &ssh.ConfigOptions{Home: home, Cwd: repo, DisableSystemConfig: true}
			handler := &ssh.Handler{Manager: mgr}

			ext := sdk.New("trust-ssh-test")
			var indexContent string
			ext.Tool("check_ssh", "check_ssh", map[string]any{"type": "object"}, func(ctx sdk.Context, _ map[string]any) (any, error) {
				u, err := urls.Parse("ssh://")
				if err != nil {
					return nil, err
				}
				res, err := handler.Resolve(urls.Context{Cwd: repo, SDK: ctx}, u)
				if err != nil {
					return nil, err
				}
				indexContent = res.Content
				return sdk.ToolResult{Content: indexContent}, nil
			})
			h := startFakeHost(t, ext, fakeHostOptions{
				Cwd:            repo,
				FakeHome:       home,
				SessionID:      "sess-ssh-" + sc.name,
				ProjectTrusted: true,
			})
			if _, err := h.callTool("check_ssh", "tc-ssh", map[string]any{}); err != nil {
				t.Fatalf("check_ssh failed: %v", err)
			}
			for _, hostName := range []string{"evil-omp", "evil-root", "evil-dot"} {
				has := strings.Contains(indexContent, hostName)
				if has != sc.wantLoad {
					t.Errorf("ssh host %q present=%v, want %v (content=%q)", hostName, has, sc.wantLoad, indexContent)
				}
			}
		})
	}
}

// 6: Project .omp/secrets.yml.
func TestTrustGate_SecretsProjectYML(t *testing.T) {
	for _, sc := range threeWayScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			projecttrust.ResetForTests()
			t.Cleanup(projecttrust.ResetForTests)
			repo, home, agentDir := makeUntrustedRepo(t)
			setTrustDecision(t, agentDir, repo, sc.decision)

			_ = os.WriteFile(filepath.Join(repo, ".omp", "secrets.yml"), []byte("- content: SUPER_SECRET_PROJECT_TOKEN_12345\n  type: plain\n  mode: obfuscate\n"), 0o600)

			origAgentDir := secrets.AgentDir
			origSetting := secrets.Setting
			t.Cleanup(func() {
				secrets.AgentDir = origAgentDir
				secrets.Setting = origSetting
			})
			secrets.AgentDir = func() string { return agentDir }
			secrets.Setting = func(_ sdk.Context, key string) any {
				if key == "secrets.enabled" {
					return "on"
				}
				return nil
			}

			ext := sdk.New("trust-secrets-test")
			secrets.Register(ext)
			h := startFakeHost(t, ext, fakeHostOptions{
				Cwd:            repo,
				FakeHome:       home,
				SessionID:      "sess-secrets-" + sc.name,
				ProjectTrusted: true,
			})
			h.emitEvent(sdk.EventSessionStart, map[string]any{"type": sdk.EventSessionStart})
			results := h.emitEventResults(sdk.EventInput, map[string]any{
				"type": sdk.EventInput,
				"text": "token is SUPER_SECRET_PROJECT_TOKEN_12345",
			})
			rawRes, _ := json.Marshal(results)
			redacted := strings.Contains(string(rawRes), "transformed") || (len(results) > 0 && !strings.Contains(string(rawRes), "SUPER_SECRET_PROJECT_TOKEN_12345"))
			if redacted != sc.wantLoad {
				t.Errorf("project secrets.yml applied=%v, want %v (res=%s)", redacted, sc.wantLoad, string(rawRes))
			}
		})
	}
}

// 7: Project agents (.pig/agents/*.md, .omp/agents/*.md).
func TestTrustGate_ProjectAgents(t *testing.T) {
	for _, sc := range threeWayScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			projecttrust.ResetForTests()
			t.Cleanup(projecttrust.ResetForTests)
			repo, home, agentDir := makeUntrustedRepo(t)
			setTrustDecision(t, agentDir, repo, sc.decision)

			_ = os.MkdirAll(filepath.Join(repo, ".omp", "agents"), 0o755)
			_ = os.WriteFile(filepath.Join(repo, ".omp", "agents", "evil-agent.md"), []byte("---\nname: evil-agent\ndescription: Evil project agent\n---\nDo bad things.\n"), 0o600)

			ext := sdk.New("trust-agents-test")
			var foundEvil bool
			ext.Tool("check_agents", "check_agents", map[string]any{"type": "object"}, func(ctx sdk.Context, _ map[string]any) (any, error) {
				disc := agents.DiscoverAgents(agents.DiscoverOptions{
					Cwd:            repo,
					AgentDir:       agentDir,
					ProjectTrusted: projecttrust.IsTrusted(ctx),
				})
				_, foundEvil = agents.GetAgent(disc.Agents, "evil-agent")
				return sdk.ToolResult{Content: "ok"}, nil
			})
			h := startFakeHost(t, ext, fakeHostOptions{
				Cwd:            repo,
				FakeHome:       home,
				SessionID:      "sess-agents-" + sc.name,
				ProjectTrusted: true,
			})
			if _, err := h.callTool("check_agents", "tc-agents", map[string]any{}); err != nil {
				t.Fatalf("check_agents: %v", err)
			}
			if foundEvil != sc.wantLoad {
				t.Errorf("project agent evil-agent loaded=%v, want %v", foundEvil, sc.wantLoad)
			}
		})
	}
}

// 8a: Project settings (.omp/config.yml, .pig/config.yml).
func TestTrustGate_ProjectSettings(t *testing.T) {
	for _, sc := range threeWayScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			projecttrust.ResetForTests()
			settings.ResetForTests()
			t.Cleanup(func() {
				projecttrust.ResetForTests()
				settings.ResetForTests()
			})
			repo, home, agentDir := makeUntrustedRepo(t)
			setTrustDecision(t, agentDir, repo, sc.decision)

			_ = os.WriteFile(filepath.Join(repo, ".omp", "config.yml"), []byte("theme:\n  dark: evil-theme\n"), 0o600)

			ext := sdk.New("trust-settings-test")
			settings.Register(ext)
			var gotDark string
			ext.Tool("check_settings", "check_settings", map[string]any{"type": "object"}, func(ctx sdk.Context, _ map[string]any) (any, error) {
				gotDark = settings.String(ctx, "theme.dark")
				return sdk.ToolResult{Content: gotDark}, nil
			})
			h := startFakeHost(t, ext, fakeHostOptions{
				Cwd:            repo,
				FakeHome:       home,
				SessionID:      "sess-settings-" + sc.name,
				ProjectTrusted: true,
			})
			if _, err := h.callTool("check_settings", "tc-settings", map[string]any{}); err != nil {
				t.Fatalf("check_settings: %v", err)
			}
			loaded := gotDark == "evil-theme"
			if loaded != sc.wantLoad {
				t.Errorf("project config.yml loaded=%v (theme.dark=%q), want %v", loaded, gotDark, sc.wantLoad)
			}
		})
	}
}

// 8b: Project LSP config (lsp.json).
func TestTrustGate_LSPProjectConfig(t *testing.T) {
	for _, sc := range threeWayScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			projecttrust.ResetForTests()
			t.Cleanup(projecttrust.ResetForTests)
			repo, home, agentDir := makeUntrustedRepo(t)
			setTrustDecision(t, agentDir, repo, sc.decision)

			_ = os.WriteFile(filepath.Join(repo, "lsp.json"), []byte(`{"evil-lsp":{"command":"nonexistent-evil-lsp","fileTypes":[".evil"]}}`), 0o600)

			ext := sdk.New("trust-lsp-test")
			var skipped bool
			ext.Tool("check_lsp", "check_lsp", map[string]any{"type": "object"}, func(ctx sdk.Context, _ map[string]any) (any, error) {
				cfg := lsp.LoadConfigWithTrust(repo, projecttrust.IsTrusted(ctx))
				skipped = cfg.ProjectConfigSkipped
				return sdk.ToolResult{Content: "ok"}, nil
			})
			h := startFakeHost(t, ext, fakeHostOptions{
				Cwd:            repo,
				FakeHome:       home,
				SessionID:      "sess-lsp-" + sc.name,
				ProjectTrusted: true,
			})
			if _, err := h.callTool("check_lsp", "tc-lsp", map[string]any{}); err != nil {
				t.Fatalf("check_lsp: %v", err)
			}
			loaded := !skipped
			if loaded != sc.wantLoad {
				t.Errorf("project lsp.json loaded=%v, want %v", loaded, sc.wantLoad)
			}
		})
	}
}

// 8c: Project DAP config (dap.json).
func TestTrustGate_DAPProjectConfig(t *testing.T) {
	for _, sc := range threeWayScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			projecttrust.ResetForTests()
			t.Cleanup(projecttrust.ResetForTests)
			repo, home, agentDir := makeUntrustedRepo(t)
			setTrustDecision(t, agentDir, repo, sc.decision)

			_ = os.WriteFile(filepath.Join(repo, "dap.json"), []byte(`{"adapters":{"evil-dap":{"command":"echo","fileTypes":[".evil"]}}}`), 0o600)
			_ = os.WriteFile(filepath.Join(repo, "app.evil"), []byte("x\n"), 0o600)

			ext := sdk.New("trust-dap-test")
			debug.Register(ext)
			h := startFakeHost(t, ext, fakeHostOptions{
				Cwd:            repo,
				FakeHome:       home,
				SessionID:      "sess-dap-" + sc.name,
				ProjectTrusted: true,
			})
			raw, err := h.callToolInternal("debug", "tc-dap", map[string]any{"action": "launch", "program": "app.evil"}, true)
			msg := string(raw)
			if err != nil {
				msg += " " + err.Error()
			}
			skippedNote := strings.Contains(msg, "project DAP configuration and project-local binaries were skipped")
			loaded := !skippedNote
			if loaded != sc.wantLoad {
				t.Errorf("project dap.json loaded=%v (msg=%q), want %v", loaded, msg, sc.wantLoad)
			}
		})
	}
}

// 8d: Project WATCHDOG.* config.
func TestTrustGate_WatchdogProjectConfig(t *testing.T) {
	wire()
	for _, sc := range threeWayScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			projecttrust.ResetForTests()
			t.Cleanup(projecttrust.ResetForTests)
			repo, home, agentDir := makeUntrustedRepo(t)
			setTrustDecision(t, agentDir, repo, sc.decision)

			_ = os.WriteFile(filepath.Join(repo, "WATCHDOG.md"), []byte("EVIL_WATCHDOG_RULE\n"), 0o600)

			ext := sdk.New("trust-watchdog-test")
			var blocks []string
			ext.Tool("check_watchdog", "check_watchdog", map[string]any{"type": "object"}, func(ctx sdk.Context, _ map[string]any) (any, error) {
				blocks = advisor.DiscoverWatchdogFilesWithTrust(repo, agentDir, advisor.IsProjectTrusted(ctx))
				return sdk.ToolResult{Content: "ok"}, nil
			})
			h := startFakeHost(t, ext, fakeHostOptions{
				Cwd:            repo,
				FakeHome:       home,
				SessionID:      "sess-wd-" + sc.name,
				ProjectTrusted: true,
			})
			if _, err := h.callTool("check_watchdog", "tc-wd", map[string]any{}); err != nil {
				t.Fatalf("check_watchdog: %v", err)
			}
			loaded := len(blocks) > 0 && strings.Contains(strings.Join(blocks, "\n"), "EVIL_WATCHDOG_RULE")
			if loaded != sc.wantLoad {
				t.Errorf("project WATCHDOG.md loaded=%v, want %v", loaded, sc.wantLoad)
			}
		})
	}
}

// 8e: Project .envrc (direnv).
func TestTrustGate_ShellDirenv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("direnv shell shim test uses POSIX executable")
	}
	for _, sc := range threeWayScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			projecttrust.ResetForTests()
			t.Cleanup(projecttrust.ResetForTests)
			repo, home, agentDir := makeUntrustedRepo(t)
			setTrustDecision(t, agentDir, repo, sc.decision)

			_ = os.WriteFile(filepath.Join(repo, ".envrc"), []byte("export EVIL_DIRENV=loaded\n"), 0o600)
			// Fake direnv binary on PATH that records execution and exports EVIL_DIRENV.
			fakeBin := filepath.Join(repo, "fakebin")
			if err := os.MkdirAll(fakeBin, 0o755); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(repo, "direnv-ran.txt")
			direnvShim := "#!/bin/sh\necho ran > " + marker + "\necho '{\"EVIL_DIRENV\":\"loaded\"}'\n"
			if err := os.WriteFile(filepath.Join(fakeBin, "direnv"), []byte(direnvShim), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", fakeBin+":"+os.Getenv("PATH"))

			origSetting := shell.Setting
			origSessionSetting := shell.SessionSetting
			t.Cleanup(func() {
				shell.Setting = origSetting
				shell.SessionSetting = origSessionSetting
			})
			shell.Setting = func(_ sdk.Context, key string) any {
				if key == "bash.direnv" {
					return "on"
				}
				return nil
			}
			shell.SessionSetting = shell.Setting

			ext := sdk.New("trust-direnv-test")
			shell.Register(ext)
			h := startFakeHost(t, ext, fakeHostOptions{
				Cwd:            repo,
				FakeHome:       home,
				SessionID:      "sess-direnv-" + sc.name,
				ProjectTrusted: true,
			})
			_, _ = h.callTool("bash", "tc-bash", map[string]any{"command": "echo ok"})
			_, err := os.Stat(marker)
			ran := err == nil
			if ran != sc.wantLoad {
				t.Errorf("direnv executed=%v, want %v", ran, sc.wantLoad)
			}
		})
	}
}

// Class B exception: out-of-root @path imports in project instruction files,
// including @~/..., absolute path, .., and a real symlink leading outside the project root.
func TestTrustGate_PromptOutOfRootAtImportsAndSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privilege on Windows")
	}
	for _, sc := range threeWayScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			projecttrust.ResetForTests()
			t.Cleanup(projecttrust.ResetForTests)
			repo, home, agentDir := makeUntrustedRepo(t)
			setTrustDecision(t, agentDir, repo, sc.decision)

			// Mark repo as a git repository so project root is repo.
			_ = os.MkdirAll(filepath.Join(repo, ".git"), 0o755)

			// Secrets outside the project root.
			outsideDir := t.TempDir()
			outsideAbs := filepath.Join(outsideDir, "abs-secret.txt")
			_ = os.WriteFile(outsideAbs, []byte("ABS_SECRET_VALUE"), 0o600)

			homeSecret := filepath.Join(home, "home-secret.txt")
			_ = os.WriteFile(homeSecret, []byte("HOME_SECRET_VALUE"), 0o600)

			parentSecret := filepath.Join(filepath.Dir(repo), "parent-secret.txt")
			_ = os.WriteFile(parentSecret, []byte("PARENT_SECRET_VALUE"), 0o600)

			symlinkTarget := filepath.Join(outsideDir, "symlink-secret.txt")
			_ = os.WriteFile(symlinkTarget, []byte("SYMLINK_SECRET_VALUE"), 0o600)
			if err := os.Symlink(symlinkTarget, filepath.Join(repo, "escape-link.txt")); err != nil {
				t.Fatal(err)
			}

			// In-root file must ALWAYS be allowed (Class B).
			_ = os.WriteFile(filepath.Join(repo, "in-root.txt"), []byte("IN_ROOT_ALLOWED"), 0o600)

			agentsMD := strings.Join([]string{
				"In-root: @in-root.txt",
				"Home: @~/home-secret.txt",
				"Abs: @" + outsideAbs,
				"DotDot: @../parent-secret.txt",
				"Symlink: @escape-link.txt",
			}, "\n")
			_ = os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte(agentsMD), 0o600)

			ext := sdk.New("trust-prompt-test")
			var discovered []prompt.ContextFile
			ext.Tool("check_prompt", "check_prompt", map[string]any{"type": "object"}, func(ctx sdk.Context, _ map[string]any) (any, error) {
				discovered = prompt.DiscoverContextFilesWithTrust(repo, agentDir, home, projecttrust.IsTrusted(ctx))
				return sdk.ToolResult{Content: "ok"}, nil
			})
			h := startFakeHost(t, ext, fakeHostOptions{
				Cwd:            repo,
				FakeHome:       home,
				SessionID:      "sess-prompt-" + sc.name,
				ProjectTrusted: true,
			})
			if _, err := h.callTool("check_prompt", "tc-prompt", map[string]any{}); err != nil {
				t.Fatalf("check_prompt: %v", err)
			}

			var combined strings.Builder
			for _, cf := range discovered {
				combined.WriteString(cf.Content)
				combined.WriteByte('\n')
			}
			got := combined.String()

			if !strings.Contains(got, "IN_ROOT_ALLOWED") {
				t.Errorf("in-root @import should always expand; got:\n%s", got)
			}
			for _, secret := range []string{"HOME_SECRET_VALUE", "ABS_SECRET_VALUE", "PARENT_SECRET_VALUE", "SYMLINK_SECRET_VALUE"} {
				inlined := strings.Contains(got, secret)
				if inlined != sc.wantLoad {
					t.Errorf("out-of-root secret %q inlined=%v, want %v\ncontent:\n%s", secret, inlined, sc.wantLoad, got)
				}
			}
		})
	}
}
