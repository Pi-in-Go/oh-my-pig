// Package ompdropin implements native oh-my-pi (omp) drop-in discovery and
// bridging into PiG: MCP servers from ~/.omp/agent/mcp.json, <cwd>/.omp/mcp.json,
// <cwd>/.mcp.json, and omp/claude plugins; plus plugin and ~/.omp/agent/skills /
// <cwd>/.omp/skills skill discovery.
//
// All native harness discovery can be configured via `"harnessDiscovery"` in
// `<agentDir>/settings.json` or `<cwd>/.pig/settings.json` (project overrides
// global), or overridden by setting PIG_DISABLE_HARNESS_DISCOVERY /
// OMP_DISABLE_DROPIN.
package ompdropin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/dirs"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/lifecycle"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/projecttrust"
)

const (
	// EnvDisableHarnessDiscovery is the unified pure-PiG opt-out toggle that
	// suppresses all foreign-harness drop-in discovery across piglets.
	EnvDisableHarnessDiscovery = "PIG_DISABLE_HARNESS_DISCOVERY"
	// EnvDisableOmpDropIn is the omp-specific drop-in opt-out toggle.
	EnvDisableOmpDropIn = "OMP_DISABLE_DROPIN"

	harnessDiscoverySettingKey = "harnessDiscovery"
)

// NoSkillsFlag is set by cli_hook when `-ns` or `--no-skills` was passed on
// the command line, matching upstream omp's `--no-skills` flag which disables
// all skill discovery.
var NoSkillsFlag bool

type discoveryDecision struct {
	disabled bool
	source   string
}

// HarnessDiscoveryDisabled reports whether native omp drop-in discovery is
// disabled using the current working directory, default PiG agent directory,
// and environment variables. When getenv is nil, os.Getenv is used.
func HarnessDiscoveryDisabled(getenv func(string) string) bool {
	cwd, _ := os.Getwd()
	return HarnessDiscoveryDisabledFor(cwd, "", getenv)
}

// HarnessDiscoveryDisabledFor reports whether native omp drop-in discovery is
// disabled for the given cwd, agentDir, and getenv function.
//
// Precedence:
//  1. Env vars (PIG_DISABLE_HARNESS_DISCOVERY, OMP_DISABLE_DROPIN):
//     truthy ("1"/"true"/"yes") -> disabled; falsy ("0"/"false"/"no") -> enabled.
//  2. Global <agentDir>/settings.json "harnessDiscovery" (if present as bool):
//     false -> disabled (a project can NEVER re-enable over the user's opt-out).
//  3. Project <cwd>/.pig/settings.json "harnessDiscovery" (only when false, to
//     tighten/disable discovery for a project; a project true never overrides a
//     global false).
//  4. Default -> enabled (returns false).
func HarnessDiscoveryDisabledFor(cwd, agentDir string, getenv func(string) string) bool {
	return resolveDiscoveryDecision(cwd, agentDir, getenv).disabled
}

func resolveDiscoveryDecision(cwd, agentDir string, getenv func(string) string) discoveryDecision {
	if getenv == nil {
		getenv = os.Getenv
	}

	// 1. Environment variables (highest precedence).
	// Check both env vars: any truthy value disables; otherwise any explicit
	// falsy value enables (overrides settings.json).
	var envFalsyName string
	for _, name := range []string{EnvDisableHarnessDiscovery, EnvDisableOmpDropIn} {
		if val, ok := parseEnvBoolToggle(getenv(name)); ok {
			if val {
				return discoveryDecision{disabled: true, source: "env (" + name + ")"}
			}
			if envFalsyName == "" {
				envFalsyName = name
			}
		}
	}
	if envFalsyName != "" {
		return discoveryDecision{disabled: false, source: "env (" + envFalsyName + ")"}
	}

	// 2. Global <agentDir>/settings.json. A global opt-out (false) is final:
	// a project <cwd>/.pig/settings.json must NEVER re-enable discovery over
	// the user's global opt-out.
	resolvedAgentDir := agentDir
	if strings.TrimSpace(resolvedAgentDir) == "" {
		resolvedAgentDir = resolveDefaultAgentDir(getenv)
	}
	globalExplicitlyEnabled := false
	var globalPath string
	if resolvedAgentDir != "" {
		globalPath = filepath.Join(resolvedAgentDir, "settings.json")
		if enabled, ok := readHarnessDiscoverySetting(globalPath); ok {
			if !enabled {
				return discoveryDecision{
					disabled: true,
					source:   "global settings.json (" + globalPath + ")",
				}
			}
			globalExplicitlyEnabled = true
		}
	}

	// 3. Project <cwd>/.pig/settings.json may only tighten (disable) discovery.
	if cwd != "" {
		projPath := filepath.Join(cwd, ".pig", "settings.json")
		if enabled, ok := readHarnessDiscoverySetting(projPath); ok && !enabled {
			return discoveryDecision{
				disabled: true,
				source:   "project settings.json (" + projPath + ")",
			}
		}
	}

	if globalExplicitlyEnabled {
		return discoveryDecision{
			disabled: false,
			source:   "global settings.json (" + globalPath + ")",
		}
	}

	// 4. Default: enabled.
	return discoveryDecision{disabled: false, source: "default"}
}

func parseEnvBoolToggle(raw string) (val bool, set bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true, true
	case "0", "false", "no":
		return false, true
	default:
		return false, false
	}
}

func readHarnessDiscoverySetting(path string) (enabled bool, ok bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, false
	}
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return false, false
	}
	raw, exists := obj[harnessDiscoverySettingKey]
	if !exists {
		return false, false
	}
	b, isBool := raw.(bool)
	if !isBool {
		return false, false
	}
	return b, true
}

func resolveDefaultAgentDir(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if v := strings.TrimSpace(getenv("PIG_CODING_AGENT_DIR")); v != "" {
		return v
	}
	if dir, err := sdk.AgentDir(); err == nil && strings.TrimSpace(dir) != "" {
		return strings.TrimSpace(dir)
	}
	if v := strings.TrimSpace(getenv("PIG_HOME")); v != "" {
		return filepath.Join(v, "agent")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".pig", "agent")
}

// SetHarnessDiscoverySetting reads the existing JSON file at path (if any),
// preserves all other top-level keys, sets "harnessDiscovery" to enabled, and
// writes the file atomically with mode 0600.
func SetHarnessDiscoverySetting(path string, enabled bool) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("settings path is empty")
	}
	obj := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		trimmed := strings.TrimSpace(string(data))
		if trimmed != "" {
			if err := json.Unmarshal(data, &obj); err != nil {
				return fmt.Errorf("parse %s: %w", path, err)
			}
			if obj == nil {
				obj = map[string]any{}
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", path, err)
	}

	obj[harnessDiscoverySettingKey] = enabled
	encoded, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings JSON: %w", err)
	}
	encoded = append(encoded, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create settings dir %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".settings-*.json.tmp")
	if err != nil {
		return fmt.Errorf("create temp settings file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp settings file: %w", err)
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp settings file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp settings file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	cleanup = false
	return nil
}

// DiscoveredMCPServer is one MCP server discovered from native omp config or
// plugin manifests, converted into PiG's sdk.McpServerConfig.
type DiscoveredMCPServer struct {
	Name   string
	Config sdk.McpServerConfig
	Source string
}

// DiscoveredSkill is one skill discovered from native omp skill directories or
// plugin manifests.
type DiscoveredSkill struct {
	Name        string
	RawName     string
	Description string
	FilePath    string
	BaseDir     string
	ContainRoot string
	Source      string
	Provider    string
	Frontmatter map[string]string
	Body        string
}

// DiscoveredPlugin is one native omp/claude plugin manifest found on disk.
type DiscoveredPlugin struct {
	Name     string
	Root     string
	Manifest string
}

// DiscoveryResult holds everything discovered by Discover.
type DiscoveryResult struct {
	Disabled   bool
	MCPServers []DiscoveredMCPServer
	Skills     []DiscoveredSkill
	Plugins    []DiscoveredPlugin
}

// DiscoverOptions overrides paths and environment for Discover.
type DiscoverOptions struct {
	Home           string
	Cwd            string
	AgentDir       string
	Getenv         func(string) string
	ProjectTrusted bool
}

// Discover scans native omp MCP config files, plugin manifests, and skill
// directories. If HarnessDiscoveryDisabledFor is true, it returns an empty
// result with Disabled: true without touching the filesystem.
// Project MCP servers (<cwd>/.omp/mcp.json, <cwd>/.mcp.json) and project
// plugins (<cwd>/.omp/plugins/*) are only loaded when ProjectTrusted is true.
func Discover(opts DiscoverOptions) DiscoveryResult {
	home := opts.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	cwd := opts.Cwd
	if cwd != "" {
		if abs, err := filepath.Abs(cwd); err == nil {
			cwd = abs
		}
	}
	agentDir := opts.AgentDir
	if agentDir == "" && opts.Home != "" {
		agentDir = filepath.Join(opts.Home, ".pig", "agent")
	}
	if HarnessDiscoveryDisabledFor(cwd, agentDir, opts.Getenv) {
		return DiscoveryResult{Disabled: true}
	}
	return discoverUnchecked(home, cwd, opts.ProjectTrusted)
}

func discoverUnchecked(home, cwd string, projectTrusted bool) DiscoveryResult {
	plugins := discoverPlugins(home, cwd, projectTrusted)
	// MCP server precedence (higher wins on name collision):
	//   1. <cwd>/.omp/mcp.json
	//   2. <cwd>/.mcp.json
	//   3. project plugins (<cwd>/.omp/plugins/*)
	//   4. ~/.omp/agent/mcp.json
	//   5. user installed plugins (~/.omp/plugins/installed_plugins.json)
	// We collect in lowest-to-highest priority order so later entries override earlier ones.
	type mcpEntry struct {
		cfg    sdk.McpServerConfig
		source string
	}
	mcpByName := map[string]mcpEntry{}
	var mcpOrder []string
	putMCP := func(name string, cfg sdk.McpServerConfig, source string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if _, exists := mcpByName[name]; !exists {
			mcpOrder = append(mcpOrder, name)
		}
		mcpByName[name] = mcpEntry{cfg: cfg, source: source}
	}

	var userPlugins, projectPlugins []DiscoveredPlugin
	for _, p := range plugins {
		if cwd != "" && isWithinDir(cwd, p.Root) {
			projectPlugins = append(projectPlugins, p)
		} else {
			userPlugins = append(userPlugins, p)
		}
	}

	// 5. User plugins' MCP servers
	for _, p := range userPlugins {
		for _, srv := range loadPluginMCPServers(p) {
			putMCP(srv.Name, srv.Config, srv.Source)
		}
	}
	// 4. ~/.omp/agent/mcp.json
	if home != "" {
		p := filepath.Join(home, ".omp", "agent", "mcp.json")
		for _, srv := range loadMCPJSONFile(p, "") {
			putMCP(srv.Name, srv.Config, srv.Source)
		}
	}
	if projectTrusted {
		// 3. Project plugins' MCP servers
		for _, p := range projectPlugins {
			for _, srv := range loadPluginMCPServers(p) {
				putMCP(srv.Name, srv.Config, srv.Source)
			}
		}
		// 2. <cwd>/.mcp.json
		if cwd != "" {
			p := filepath.Join(cwd, ".mcp.json")
			for _, srv := range loadMCPJSONFile(p, "") {
				putMCP(srv.Name, srv.Config, srv.Source)
			}
		}
		// 1. <cwd>/.omp/mcp.json
		if cwd != "" {
			p := filepath.Join(cwd, ".omp", "mcp.json")
			for _, srv := range loadMCPJSONFile(p, "") {
				putMCP(srv.Name, srv.Config, srv.Source)
			}
		}
	}

	sort.Strings(mcpOrder)
	mcpServers := make([]DiscoveredMCPServer, 0, len(mcpOrder))
	for _, name := range mcpOrder {
		e := mcpByName[name]
		mcpServers = append(mcpServers, DiscoveredMCPServer{
			Name:   name,
			Config: e.cfg,
			Source: e.source,
		})
	}

	// Skills discovery with upstream omp 19.4.7 collision rule
	// (packages/coding-agent/src/extensibility/skills.ts:30-76):
	//   1. Project walk-up: .omp/skills, .claude/skills, .agent/skills, .agents/skills (cwd up to git root / home, excluding home)
	//   2. Project plugin skills (<cwd>/.omp/plugins/*)
	//   3. User-level: ~/.omp/agent/skills, ~/.claude/skills, ~/.agent/skills, ~/.agents/skills, ~/.codex/skills, ~/.opencode/skills
	//   4. User plugin skills (~/.omp/plugins/*)
	// A duplicate is dropped only when its canonical realpath was already seen OR
	// an earlier skill with the same raw name has identical frontmatter and body;
	// otherwise both are kept and the later one is addressed as `<provider>/<name>`
	// (with `~2`, `~3`, ... suffixes if that qualified name is also taken).
	var skills []DiscoveredSkill
	if NoSkillsFlag {
		return DiscoveryResult{
			MCPServers: mcpServers,
			Skills:     nil,
			Plugins:    plugins,
		}
	}
	seenRealPaths := map[string]bool{}
	skillsByName := map[string]DiscoveredSkill{}
	addSkill := func(s DiscoveredSkill) {
		if s.Name == "" {
			return
		}
		if s.RawName == "" {
			s.RawName = s.Name
		}
		if s.FilePath != "" {
			rp := s.FilePath
			if resolved, err := filepath.EvalSymlinks(s.FilePath); err == nil && resolved != "" {
				rp = resolved
			}
			if seenRealPaths[rp] {
				return
			}
			seenRealPaths[rp] = true
		}
		// Check all existing skills sharing the same raw name.
		hasSameRaw := false
		for _, existing := range skills {
			if existing.RawName != s.RawName {
				continue
			}
			hasSameRaw = true
			if existing.Body == s.Body && mapsEqualString(existing.Frontmatter, s.Frontmatter) {
				// Identical content and frontmatter: drop duplicate.
				return
			}
		}
		if hasSameRaw {
			ns := s.Provider
			if ns == "" {
				ns = skillNamespaceFromSource(s.Source)
			}
			cand := ns + "/" + s.RawName
			for n := 2; ; n++ {
				if _, taken := skillsByName[cand]; !taken {
					break
				}
				cand = fmt.Sprintf("%s/%s~%d", ns, s.RawName, n)
			}
			s.Name = cand
		}
		skillsByName[s.Name] = s
		skills = append(skills, s)
	}

	if cwd != "" {
		for _, dir := range projectSkillWalkDirs(cwd, home) {
			for _, entry := range []struct {
				rel      string
				provider string
			}{
				{filepath.Join(".omp", "skills"), "native"},
				{filepath.Join(".claude", "skills"), "claude"},
				{filepath.Join(".agent", "skills"), "agents"},
				{filepath.Join(".agents", "skills"), "agents"},
			} {
				for _, s := range scanSkillDir(filepath.Join(dir, entry.rel), "", "project:"+entry.rel, entry.provider) {
					addSkill(s)
				}
			}
		}
	}
	if projectTrusted {
		for _, p := range projectPlugins {
			for _, s := range loadPluginSkills(p) {
				addSkill(s)
			}
		}
	}
	if home != "" {
		for _, entry := range []struct {
			path     string
			source   string
			provider string
		}{
			{filepath.Join(home, ".omp", "agent", "skills"), "user:~/.omp/agent/skills", "native"},
			{filepath.Join(home, ".claude", "skills"), "user:~/.claude/skills", "claude"},
			{filepath.Join(home, ".agent", "skills"), "user:~/.agent/skills", "agents"},
			{filepath.Join(home, ".agents", "skills"), "user:~/.agents/skills", "agents"},
			{filepath.Join(home, ".codex", "skills"), "user:~/.codex/skills", "codex"},
			{filepath.Join(home, ".opencode", "skills"), "user:~/.opencode/skills", "opencode"},
		} {
			for _, s := range scanSkillDir(entry.path, "", entry.source, entry.provider) {
				addSkill(s)
			}
		}
	}
	for _, p := range userPlugins {
		for _, s := range loadPluginSkills(p) {
			addSkill(s)
		}
	}

	return DiscoveryResult{
		MCPServers: mcpServers,
		Skills:     skills,
		Plugins:    plugins,
	}
}

// ── Session bridge & registration ───────────────────────────────────────────

type sessionBridgeState struct {
	registeredMCP []string
}

var (
	bridgeMu       sync.Mutex
	sessionBridges = map[string]*sessionBridgeState{}
)

func releaseSession(sessionID string) {
	if sessionID == "" {
		return
	}
	bridgeMu.Lock()
	delete(sessionBridges, sessionID)
	bridgeMu.Unlock()
}

// Register wires native omp drop-in discovery into the extension lifecycle.
// On session_start, discovered native omp MCP servers are registered with PiG
// via ctx.RegisterMcpServer (skipping any name already registered by PiG or
// another extension). It also registers the /dropin slash command.
func Register(e *sdk.Extension) {
	lifecycle.OnEnd("ompdropin", releaseSession)
	if e == nil {
		return
	}
	e.OnSessionStart(func(ctx sdk.Context, _ map[string]any) (any, error) {
		_, _ = BridgeSessionMCP(ctx)
		return nil, nil
	})
	e.OnEvent(sdk.EventResourcesDiscover, func(ctx sdk.Context, _ map[string]any) (any, error) {
		cwd := contextCwd(ctx)
		res := Discover(DiscoverOptions{Cwd: cwd, ProjectTrusted: projecttrust.IsTrusted(ctx)})
		if res.Disabled || len(res.Skills) == 0 {
			return nil, nil
		}
		// Avoid emitting duplicate skillPaths for skills the host already
		// loaded (e.g. ~/.agents/skills, ~/.pig/agent/skills) so PiG does not
		// print collision warnings on startup.
		existing := map[string]bool{}
		func() {
			defer func() { _ = recover() }()
			if opts, err := ctx.GetSystemPromptOptions(); err == nil {
				for _, sk := range opts.Skills {
					if sk.Name != "" {
						existing[sk.Name] = true
					}
				}
			}
		}()
		skillPaths := make([]string, 0, len(res.Skills))
		for _, sk := range res.Skills {
			if sk.FilePath != "" && !existing[sk.Name] {
				skillPaths = append(skillPaths, sk.FilePath)
			}
		}
		if len(skillPaths) == 0 {
			return nil, nil
		}
		return map[string]any{"skillPaths": skillPaths}, nil
	})
	e.RegisterCommand("dropin", sdk.CommandOptions{
		Description: "Inspect or toggle native omp drop-in discovery (status|on|off [--project])",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			candidates := []sdk.AutocompleteItem{
				{Value: "status", Label: "status", Description: "Show effective discovery status and discovered omp MCP servers and skills"},
				{Value: "on", Label: "on", Description: "Enable native harness discovery in global settings.json"},
				{Value: "off", Label: "off", Description: "Disable native harness discovery in global settings.json"},
				{Value: "on --project", Label: "on --project", Description: "Enable native harness discovery in <cwd>/.pig/settings.json"},
				{Value: "off --project", Label: "off --project", Description: "Disable native harness discovery in <cwd>/.pig/settings.json"},
			}
			lower := strings.ToLower(strings.TrimSpace(prefix))
			var out []sdk.AutocompleteItem
			for _, item := range candidates {
				if lower == "" || strings.HasPrefix(strings.ToLower(item.Value), lower) {
					out = append(out, item)
				}
			}
			return out, nil
		},
		Handler: handleDropInCommand,
	})
}

func handleDropInCommand(ctx sdk.Context, args string) error {
	cwd := contextCwd(ctx)
	agentDir := resolveDefaultAgentDir(nil)
	home, _ := os.UserHomeDir()

	fields := strings.Fields(strings.TrimSpace(args))
	sub := "status"
	projectScope := false
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
		for _, f := range fields[1:] {
			switch strings.ToLower(f) {
			case "--project", "-p":
				projectScope = true
			default:
				ctx.Notify(fmt.Sprintf("Unknown /dropin flag %q. Usage: /dropin [status|on|off] [--project]", f), "warning")
				return nil
			}
		}
	}

	switch sub {
	case "", "status":
		decision := resolveDiscoveryDecision(cwd, agentDir, nil)
		state := "enabled"
		if decision.disabled {
			state = "disabled"
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Native omp drop-in discovery: %s (source: %s)", state, decision.source)
		res := discoverUnchecked(home, cwd, projecttrust.IsTrusted(ctx))
		fmt.Fprintf(&b, "\nMCP servers (%d):", len(res.MCPServers))
		if len(res.MCPServers) == 0 {
			b.WriteString(" none")
		} else {
			for _, srv := range res.MCPServers {
				fmt.Fprintf(&b, "\n  - %s (%s)", srv.Name, srv.Source)
			}
		}
		fmt.Fprintf(&b, "\nSkills (%d):", len(res.Skills))
		if len(res.Skills) == 0 {
			b.WriteString(" none")
		} else {
			for _, sk := range res.Skills {
				fmt.Fprintf(&b, "\n  - %s (%s)", sk.Name, sk.FilePath)
			}
		}
		ctx.Notify(b.String(), "info")
		return nil

	case "on", "off":
		enabled := sub == "on"
		var targetPath string
		var scopeLabel string
		if projectScope {
			if cwd == "" {
				cwd, _ = os.Getwd()
			}
			if cwd == "" {
				ctx.Notify("Cannot determine project directory for --project.", "error")
				return nil
			}
			targetPath = filepath.Join(cwd, ".pig", "settings.json")
			scopeLabel = "project"
		} else {
			if agentDir == "" {
				ctx.Notify("Cannot determine global agent directory.", "error")
				return nil
			}
			targetPath = filepath.Join(agentDir, "settings.json")
			scopeLabel = "global"
		}
		if err := SetHarnessDiscoverySetting(targetPath, enabled); err != nil {
			ctx.Notify(fmt.Sprintf("Failed to update %s: %v", targetPath, err), "error")
			return nil
		}
		action := "disabled"
		if enabled {
			action = "enabled"
		}
		ctx.Notify(fmt.Sprintf("Native omp drop-in discovery %s in %s settings (%s). Run /reload or start a new session for changes to take effect.", action, scopeLabel, targetPath), "info")
		return nil

	default:
		ctx.Notify(fmt.Sprintf("Unknown /dropin subcommand %q. Usage: /dropin [status|on|off] [--project]", sub), "warning")
		return nil
	}
}

func contextCwd(ctx sdk.Context) string {
	var cwd string
	func() {
		defer func() { _ = recover() }()
		cwd = ctx.Cwd()
	}()
	return cwd
}

// BridgeSessionMCP discovers native omp MCP servers for ctx's cwd and home and
// registers them on ctx via ctx.RegisterMcpServer. Returns the names of newly
// registered servers. Existing servers returned by ctx.GetMcpServers() are not
// overwritten.
func BridgeSessionMCP(ctx sdk.Context) ([]string, error) {
	home, _ := os.UserHomeDir()
	cwd := contextCwd(ctx)
	agentDir := projecttrust.AgentDir(ctx)
	if agentDir == "" {
		agentDir = resolveDefaultAgentDir(nil)
	}
	if HarnessDiscoveryDisabledFor(cwd, agentDir, nil) {
		return nil, nil
	}
	res := Discover(DiscoverOptions{Home: home, Cwd: cwd, AgentDir: agentDir, ProjectTrusted: projecttrust.IsTrusted(ctx)})
	if res.Disabled || len(res.MCPServers) == 0 {
		return nil, nil
	}
	existing := map[string]bool{}
	func() {
		defer func() { _ = recover() }()
		if list, err := ctx.GetMcpServers(); err == nil {
			for _, srv := range list {
				existing[srv.Name] = true
			}
		}
	}()

	var sid string
	func() {
		defer func() { _ = recover() }()
		if id, err := ctx.GetSessionID(); err == nil {
			sid = strings.TrimSpace(id)
		}
	}()

	var registered []string
	for _, srv := range res.MCPServers {
		if existing[srv.Name] {
			continue
		}
		var regErr error
		func() {
			defer func() { _ = recover() }()
			regErr = ctx.RegisterMcpServer(srv.Name, srv.Config)
		}()
		if regErr == nil {
			registered = append(registered, srv.Name)
		}
	}

	if sid != "" && len(registered) > 0 {
		bridgeMu.Lock()
		st := sessionBridges[sid]
		if st == nil {
			st = &sessionBridgeState{}
			sessionBridges[sid] = st
		}
		st.registeredMCP = append(st.registeredMCP, registered...)
		bridgeMu.Unlock()
	}
	return registered, nil
}

// ── Plugin discovery ────────────────────────────────────────────────────────

func discoverPlugins(home, cwd string, projectTrusted bool) []DiscoveredPlugin {
	seenRoots := map[string]bool{}
	var out []DiscoveredPlugin

	addPlugin := func(root string) {
		if root == "" {
			return
		}
		abs, err := filepath.Abs(root)
		if err == nil {
			root = abs
		}
		if seenRoots[root] {
			return
		}
		manifest := findPluginManifest(root)
		if manifest == "" {
			return
		}
		seenRoots[root] = true
		name := pluginNameFromManifest(manifest, filepath.Base(root))
		out = append(out, DiscoveredPlugin{
			Name:     name,
			Root:     root,
			Manifest: manifest,
		})
	}

	// Project plugins: <cwd>/.omp/plugins/* (requires explicit project trust)
	if projectTrusted && cwd != "" {
		for _, dir := range readSubdirsSorted(filepath.Join(cwd, ".omp", "plugins")) {
			addPlugin(dir)
		}
	}

	// User installed plugins: ~/.omp/plugins/installed_plugins.json
	if home != "" {
		regPath := filepath.Join(home, ".omp", "plugins", "installed_plugins.json")
		for _, root := range parseInstalledPluginsJSON(regPath, home) {
			addPlugin(root)
		}
		// Also check direct directories under ~/.omp/plugins/* that contain a plugin manifest.
		for _, dir := range readSubdirsSorted(filepath.Join(home, ".omp", "plugins")) {
			addPlugin(dir)
		}
	}

	return out
}

func findPluginManifest(root string) string {
	for _, rel := range []string{
		filepath.Join(".omp-plugin", "plugin.json"),
		filepath.Join(".claude-plugin", "plugin.json"),
	} {
		cand := filepath.Join(root, rel)
		if info, err := os.Stat(cand); err == nil && info.Mode().IsRegular() {
			return cand
		}
	}
	return ""
}

func pluginNameFromManifest(manifestPath, fallback string) string {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return fallback
	}
	var m struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &m); err == nil && strings.TrimSpace(m.Name) != "" {
		return strings.TrimSpace(m.Name)
	}
	return fallback
}

// parseInstalledPluginsJSON reads ~/.omp/plugins/installed_plugins.json in either
// of the common formats:
//   - {"plugins": {"name": [{"installPath": "..."}]}} or {"plugins": {"name": {"installPath": "..."}}}
//   - {"plugins": [{"installPath": "..."} | {"path": "..."}]}
//   - [{"installPath": "..."} | {"path": "..."}]
func parseInstalledPluginsJSON(path, home string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil
	}
	var paths []string
	var collect func(v any)
	collect = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if p := extractPluginPath(x, home); p != "" {
				paths = append(paths, p)
				return
			}
			// Deterministic key traversal.
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				collect(x[k])
			}
		case []any:
			for _, elem := range x {
				collect(elem)
			}
		case string:
			// Ignore bare strings unless they look like paths with a manifest.
			expanded := expandHomePath(x, home)
			if filepath.IsAbs(expanded) && findPluginManifest(expanded) != "" {
				paths = append(paths, expanded)
			}
		}
	}
	collect(raw)
	return paths
}

func extractPluginPath(m map[string]any, home string) string {
	if enabled, ok := m["enabled"].(bool); ok && !enabled {
		return ""
	}
	for _, key := range []string{"installPath", "path", "root"} {
		if s, ok := m[key].(string); ok && strings.TrimSpace(s) != "" {
			return expandHomePath(strings.TrimSpace(s), home)
		}
	}
	return ""
}

func expandHomePath(p, home string) string {
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

func readSubdirsSorted(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			dirs = append(dirs, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(dirs)
	return dirs
}

// ── MCP JSON parsing ────────────────────────────────────────────────────────

func loadMCPJSONFile(path, pluginRoot string) []DiscoveredMCPServer {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil
	}
	serversRaw, ok := top["mcpServers"]
	if !ok {
		return nil
	}
	return parseMCPServersMap(serversRaw, path, pluginRoot)
}

func loadPluginMCPServers(p DiscoveredPlugin) []DiscoveredMCPServer {
	data, err := os.ReadFile(p.Manifest)
	if err != nil {
		return nil
	}
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil
	}
	raw, ok := manifest["mcpServers"]
	if !ok || len(raw) == 0 {
		// Also check sibling .mcp.json inside the plugin root.
		return loadMCPJSONFile(filepath.Join(p.Root, ".mcp.json"), p.Root)
	}

	// mcpServers in plugin.json may be:
	//   - a string path relative to plugin root (e.g. "./.mcp.json")
	//   - an array of string paths
	//   - an inline object mapping serverName -> config
	var relPath string
	if err := json.Unmarshal(raw, &relPath); err == nil && strings.TrimSpace(relPath) != "" {
		target := resolvePluginPath(p.Root, relPath)
		return loadMCPJSONFile(target, p.Root)
	}
	var relPaths []string
	if err := json.Unmarshal(raw, &relPaths); err == nil && len(relPaths) > 0 {
		var out []DiscoveredMCPServer
		for _, rp := range relPaths {
			target := resolvePluginPath(p.Root, rp)
			out = append(out, loadMCPJSONFile(target, p.Root)...)
		}
		return out
	}
	return parseMCPServersMap(raw, p.Manifest, p.Root)
}

type rawMCPServerConfig struct {
	Type        string            `json:"type"`
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	Env         map[string]string `json:"env"`
	Cwd         string            `json:"cwd"`
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers"`
	Description string            `json:"description"`
	Exposure    string            `json:"exposure"`
	Enabled     *bool             `json:"enabled"`
	Disabled    *bool             `json:"disabled"`
	Timeout     *float64          `json:"timeout"`
}

func parseMCPServersMap(raw json.RawMessage, source, pluginRoot string) []DiscoveredMCPServer {
	var servers map[string]rawMCPServerConfig
	if err := json.Unmarshal(raw, &servers); err != nil {
		return nil
	}
	names := make([]string, 0, len(servers))
	for k := range servers {
		names = append(names, k)
	}
	sort.Strings(names)

	var out []DiscoveredMCPServer
	for _, name := range names {
		entry := servers[name]
		if entry.Disabled != nil && *entry.Disabled {
			continue
		}
		if entry.Enabled != nil && !*entry.Enabled {
			continue
		}
		cfg, ok := convertMCPConfig(entry, pluginRoot)
		if !ok {
			continue
		}
		out = append(out, DiscoveredMCPServer{
			Name:   name,
			Config: cfg,
			Source: source,
		})
	}
	return out
}

func convertMCPConfig(entry rawMCPServerConfig, pluginRoot string) (sdk.McpServerConfig, bool) {
	subst := func(s string) string {
		if pluginRoot == "" || !strings.Contains(s, "${") {
			return s
		}
		s = strings.ReplaceAll(s, "${CLAUDE_PLUGIN_ROOT}", pluginRoot)
		s = strings.ReplaceAll(s, "${OMP_PLUGIN_ROOT}", pluginRoot)
		return s
	}

	cmd := strings.TrimSpace(subst(entry.Command))
	url := strings.TrimSpace(subst(entry.URL))
	if cmd == "" && url == "" {
		return sdk.McpServerConfig{}, false
	}

	cfg := sdk.McpServerConfig{
		Description: strings.TrimSpace(entry.Description),
		Timeout:     entry.Timeout,
		Enabled:     entry.Enabled,
	}
	if exp := strings.TrimSpace(entry.Exposure); exp != "" {
		cfg.Exposure = sdk.McpExposure(exp)
	}

	if cmd != "" {
		cfg.Type = "stdio"
		cfg.Command = cmd
		if len(entry.Args) > 0 {
			cfg.Args = make([]string, len(entry.Args))
			for i, a := range entry.Args {
				cfg.Args[i] = subst(a)
			}
		}
		if cwd := strings.TrimSpace(subst(entry.Cwd)); cwd != "" {
			cfg.Cwd = cwd
		}
		if len(entry.Env) > 0 {
			cfg.Env = orderedStringsFromMap(entry.Env, subst)
		}
		return cfg, true
	}

	typ := strings.ToLower(strings.TrimSpace(entry.Type))
	switch typ {
	case "", "http", "streamable-http", "sse":
		cfg.Type = "http"
	default:
		cfg.Type = typ
	}
	cfg.URL = url
	if len(entry.Headers) > 0 {
		cfg.Headers = orderedStringsFromMap(entry.Headers, subst)
	}
	return cfg, true
}

func orderedStringsFromMap(m map[string]string, subst func(string) string) *sdk.OrderedStrings {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys)*2)
	for _, k := range keys {
		pairs = append(pairs, k, subst(m[k]))
	}
	return sdk.NewOrderedStrings(pairs...)
}

// ── Skill discovery ─────────────────────────────────────────────────────────

func loadPluginSkills(p DiscoveredPlugin) []DiscoveredSkill {
	var skillDirs []string
	data, err := os.ReadFile(p.Manifest)
	if err == nil {
		var manifest map[string]json.RawMessage
		if err := json.Unmarshal(data, &manifest); err == nil {
			if raw, ok := manifest["skills"]; ok && len(raw) > 0 {
				var single string
				if err := json.Unmarshal(raw, &single); err == nil && strings.TrimSpace(single) != "" {
					skillDirs = append(skillDirs, resolvePluginPath(p.Root, single))
				} else {
					var multi []string
					if err := json.Unmarshal(raw, &multi); err == nil {
						for _, s := range multi {
							if strings.TrimSpace(s) != "" {
								skillDirs = append(skillDirs, resolvePluginPath(p.Root, s))
							}
						}
					}
				}
			}
		}
	}
	if len(skillDirs) == 0 {
		skillDirs = []string{filepath.Join(p.Root, "skills")}
	}
	var out []DiscoveredSkill
	for _, dir := range skillDirs {
		out = append(out, scanSkillDir(dir, p.Root, "plugin:"+p.Name, sanitizeSkillNamespace(p.Name))...)
	}
	return out
}

func scanSkillDir(root, containRoot, source, provider string) []DiscoveredSkill {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []DiscoveredSkill
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		full := filepath.Join(root, e.Name())
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(full); err == nil && st.IsDir() {
				isDir = true
			}
		}
		if isDir {
			skillFile := filepath.Join(full, "SKILL.md")
			if st, err := os.Stat(skillFile); err == nil && !st.IsDir() {
				name, desc, fm, body := parseSkillFile(skillFile, e.Name())
				out = append(out, DiscoveredSkill{
					Name:        name,
					RawName:     name,
					Description: desc,
					FilePath:    skillFile,
					BaseDir:     full,
					ContainRoot: containRoot,
					Source:      source,
					Provider:    provider,
					Frontmatter: fm,
					Body:        body,
				})
			}
		} else if strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			base := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
			name, desc, fm, body := parseSkillFile(full, base)
			out = append(out, DiscoveredSkill{
				Name:        name,
				RawName:     name,
				Description: desc,
				FilePath:    full,
				BaseDir:     root,
				ContainRoot: containRoot,
				Source:      source,
				Provider:    provider,
				Frontmatter: fm,
				Body:        body,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func parseSkillFile(filePath, fallbackName string) (name, desc string, fm map[string]string, body string) {
	name = fallbackName
	data, err := os.ReadFile(filePath)
	if err != nil {
		return name, "", nil, ""
	}
	text := string(data)
	if !strings.HasPrefix(text, "---\n") && !strings.HasPrefix(text, "---\r\n") {
		return name, "", nil, text
	}
	fm = map[string]string{}
	lines := strings.Split(text, "\n")
	endIdx := -1
	for i := 1; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		if strings.TrimSpace(line) == "---" {
			endIdx = i
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		if key != "" {
			fm[key] = val
		}
		switch key {
		case "name":
			if val != "" {
				name = val
			}
		case "description":
			desc = val
		}
	}
	if endIdx >= 0 && endIdx+1 < len(lines) {
		body = strings.Join(lines[endIdx+1:], "\n")
	}
	return name, desc, fm, body
}

func mapsEqualString(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func sanitizeSkillNamespace(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "custom"
	}
	return out
}

func skillNamespaceFromSource(source string) string {
	if strings.HasPrefix(source, "plugin:") {
		return sanitizeSkillNamespace(strings.TrimPrefix(source, "plugin:"))
	}
	lower := strings.ToLower(source)
	switch {
	case strings.Contains(lower, ".claude"):
		return "claude"
	case strings.Contains(lower, ".codex"):
		return "codex"
	case strings.Contains(lower, ".opencode"):
		return "opencode"
	case strings.Contains(lower, ".agent"):
		return "agents"
	case strings.Contains(lower, ".omp"):
		return "native"
	default:
		return "custom"
	}
}

func resolvePluginPath(pluginRoot, rel string) string {
	rel = strings.TrimSpace(rel)
	rel = strings.ReplaceAll(rel, "${CLAUDE_PLUGIN_ROOT}", pluginRoot)
	rel = strings.ReplaceAll(rel, "${OMP_PLUGIN_ROOT}", pluginRoot)
	if filepath.IsAbs(rel) {
		return filepath.Clean(rel)
	}
	return filepath.Clean(filepath.Join(pluginRoot, rel))
}

func isWithinDir(parent, child string) bool {
	rel, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(child))
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel))
}

// projectSkillWalkDirs walks from cwd up to the git repository root (or home),
// excluding home itself (since home's skill dirs are scanned in the user tier).
//
// Home and the stopping directory are compared through the filesystem, so a
// home reached through a symlink (/home -> /var/home) still matches a cwd
// spelled by its real path. Compared by spelling, such a walk never met home:
// it took ~/.claude/skills and ~/.agents/skills for project skills and went on
// to the filesystem root, reading skill folders from every ancestor of home.
// The directories returned keep the spelling of cwd.
// upstream: packages/coding-agent/src/discovery/helpers.ts getProjectWalkDirs
// (omp v19.8.8, issues #1116 and #23128), agents.ts, claude.ts
func projectSkillWalkDirs(cwd, home string) []string {
	cur := filepath.Clean(cwd)
	sameHome := func(string) bool { return false }
	if home != "" {
		normHome := dirs.NormalizePathForComparison(home)
		sameHome = func(dir string) bool { return dirs.NormalizePathForComparison(dir) == normHome }
	}
	// Locate git root if inside a repo.
	stopAtGit := ""
	probe := cur
	for {
		if _, err := os.Stat(filepath.Join(probe, ".git")); err == nil {
			stopAtGit = probe
			break
		}
		if sameHome(probe) {
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	var out []string
	dir := cur
	for {
		atHome := sameHome(dir)
		if !atHome {
			out = append(out, dir)
		}
		if stopAtGit != "" {
			if dir == stopAtGit {
				break
			}
		} else if atHome {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return out
}
