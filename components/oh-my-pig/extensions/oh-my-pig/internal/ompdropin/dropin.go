// Package ompdropin implements native oh-my-pi (omp) drop-in discovery and
// bridging into PiG: MCP servers from ~/.omp/agent/mcp.json, <cwd>/.omp/mcp.json,
// <cwd>/.mcp.json, and omp/claude plugins; plus plugin and ~/.omp/agent/skills /
// <cwd>/.omp/skills skill discovery.
//
// All native harness discovery can be cleanly disabled by setting
// PIG_DISABLE_HARNESS_DISCOVERY=1 or OMP_DISABLE_DROPIN=1 (also accepting
// "true" or "yes", case-insensitive).
package ompdropin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/lifecycle"
)

const (
	// EnvDisableHarnessDiscovery is the unified pure-PiG opt-out toggle that
	// suppresses all foreign-harness drop-in discovery across piglets.
	EnvDisableHarnessDiscovery = "PIG_DISABLE_HARNESS_DISCOVERY"
	// EnvDisableOmpDropIn is the omp-specific drop-in opt-out toggle.
	EnvDisableOmpDropIn = "OMP_DISABLE_DROPIN"
)

// HarnessDiscoveryDisabled reports whether native omp drop-in discovery is
// disabled via PIG_DISABLE_HARNESS_DISCOVERY or OMP_DISABLE_DROPIN being set
// to "1", "true", or "yes" (case-insensitive, surrounding whitespace ignored).
// When getenv is nil, os.Getenv is used.
func HarnessDiscoveryDisabled(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	return isTruthyToggle(getenv(EnvDisableHarnessDiscovery)) ||
		isTruthyToggle(getenv(EnvDisableOmpDropIn))
}

func isTruthyToggle(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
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
	Description string
	FilePath    string
	BaseDir     string
	ContainRoot string
	Source      string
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
	Home   string
	Cwd    string
	Getenv func(string) string
}

// Discover scans native omp MCP config files, plugin manifests, and skill
// directories. If HarnessDiscoveryDisabled(opts.Getenv) is true, it returns an
// empty result with Disabled: true without touching the filesystem.
func Discover(opts DiscoverOptions) DiscoveryResult {
	if HarnessDiscoveryDisabled(opts.Getenv) {
		return DiscoveryResult{Disabled: true}
	}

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

	plugins := discoverPlugins(home, cwd)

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

	// Skills precedence (first-wins):
	//   1. <cwd>/.omp/skills
	//   2. project plugin skills
	//   3. ~/.omp/agent/skills
	//   4. user plugin skills
	seenSkills := map[string]bool{}
	var skills []DiscoveredSkill
	addSkill := func(s DiscoveredSkill) {
		if s.Name == "" || seenSkills[s.Name] {
			return
		}
		seenSkills[s.Name] = true
		skills = append(skills, s)
	}

	if cwd != "" {
		for _, s := range scanSkillDir(filepath.Join(cwd, ".omp", "skills"), "", "project:.omp/skills") {
			addSkill(s)
		}
	}
	for _, p := range projectPlugins {
		for _, s := range loadPluginSkills(p) {
			addSkill(s)
		}
	}
	if home != "" {
		for _, s := range scanSkillDir(filepath.Join(home, ".omp", "agent", "skills"), "", "user:~/.omp/agent/skills") {
			addSkill(s)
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
// another extension). When HarnessDiscoveryDisabled is true, nothing is
// discovered or registered.
func Register(e *sdk.Extension) {
	lifecycle.OnEnd("ompdropin", releaseSession)
	if e == nil {
		return
	}
	e.OnSessionStart(func(ctx sdk.Context, _ map[string]any) (any, error) {
		_, _ = BridgeSessionMCP(ctx)
		return nil, nil
	})
}

// BridgeSessionMCP discovers native omp MCP servers for ctx's cwd and home and
// registers them on ctx via ctx.RegisterMcpServer. Returns the names of newly
// registered servers. Existing servers returned by ctx.GetMcpServers() are not
// overwritten.
func BridgeSessionMCP(ctx sdk.Context) ([]string, error) {
	if HarnessDiscoveryDisabled(nil) {
		return nil, nil
	}
	home, _ := os.UserHomeDir()
	cwd := ""
	func() {
		defer func() { _ = recover() }()
		cwd = ctx.Cwd()
	}()
	res := Discover(DiscoverOptions{Home: home, Cwd: cwd})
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

func discoverPlugins(home, cwd string) []DiscoveredPlugin {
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

	// Project plugins: <cwd>/.omp/plugins/*
	if cwd != "" {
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
		out = append(out, scanSkillDir(dir, p.Root, "plugin:"+p.Name)...)
	}
	return out
}

func scanSkillDir(root, containRoot, source string) []DiscoveredSkill {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []DiscoveredSkill
	for _, e := range entries {
		full := filepath.Join(root, e.Name())
		if e.IsDir() {
			skillFile := filepath.Join(full, "SKILL.md")
			if st, err := os.Stat(skillFile); err == nil && !st.IsDir() {
				name, desc := parseSkillFrontmatter(skillFile, e.Name())
				out = append(out, DiscoveredSkill{
					Name:        name,
					Description: desc,
					FilePath:    skillFile,
					BaseDir:     full,
					ContainRoot: containRoot,
					Source:      source,
				})
			}
		} else if strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			base := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
			name, desc := parseSkillFrontmatter(full, base)
			out = append(out, DiscoveredSkill{
				Name:        name,
				Description: desc,
				FilePath:    full,
				BaseDir:     root,
				ContainRoot: containRoot,
				Source:      source,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func parseSkillFrontmatter(filePath, fallbackName string) (name, desc string) {
	name = fallbackName
	data, err := os.ReadFile(filePath)
	if err != nil {
		return name, ""
	}
	text := string(data)
	if !strings.HasPrefix(text, "---\n") && !strings.HasPrefix(text, "---\r\n") {
		return name, ""
	}
	lines := strings.Split(text, "\n")
	for i := 1; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		if strings.TrimSpace(line) == "---" {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		switch key {
		case "name":
			if val != "" {
				name = val
			}
		case "description":
			desc = val
		}
	}
	return name, desc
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
