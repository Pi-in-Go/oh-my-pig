// Package projecttrust evaluates explicit project trust for oh-my-pig.
//
// PiG asks its project-trust question only when the project has files under
// .pig/.pi (internal/codingagent/trust_manager.go:33-42). For a project with
// none of those and no stored decision, ctx.IsProjectTrusted() answers true
// (coding/cli/cli_runtime_build.go:205-211, coding/cli/project_trust.go:44-50:
// saved == nil || *saved). Until PiG core changes, oh-my-pig treats a project
// as trusted only when:
//  1. ctx.IsProjectTrusted() returns (true, nil), AND
//  2. Either PiG's stored decision for cwd or its nearest ancestor in
//     <agentDir>/trust.json is explicitly true (matching
//     ProjectTrustStore.GetEntry, internal/codingagent/trust_manager.go:307-330),
//     OR the user's <agentDir>/settings.json sets "defaultProjectTrust": "always".
//
// A host false/error or a stored false decision always denies trust, even when
// defaultProjectTrust is "always".
package projecttrust

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/lifecycle"
)

type sessionEntry struct {
	cwd      string
	agentDir string
	trusted  bool
	warned   bool
	ignored  map[string]int
}

var (
	mu       sync.Mutex
	sessions = map[string]*sessionEntry{}
)

// Register installs lifecycle cleanup and session_start trust caching.
func Register(e *sdk.Extension) {
	lifecycle.OnEnd("projecttrust", ReleaseSession)
	if e == nil {
		return
	}
	e.OnSessionStart(func(ctx sdk.Context, _ map[string]any) (any, error) {
		_, _ = Refresh(ctx)
		WarnIgnoredOnce(ctx)
		return nil, nil
	})
}

// ReleaseSession drops cached trust state for sessionID.
func ReleaseSession(sessionID string) {
	if sessionID == "" {
		return
	}
	mu.Lock()
	delete(sessions, sessionID)
	mu.Unlock()
}

// ResetForTests clears all cached session trust state.
func ResetForTests() {
	mu.Lock()
	sessions = map[string]*sessionEntry{}
	mu.Unlock()
}

// IsTrusted reports whether ctx's project is explicitly trusted.
// The decision is cached per session and refreshed when cwd or agentDir changes.
func IsTrusted(ctx sdk.Context) bool {
	trusted, _ := Check(ctx)
	return trusted
}

// Check evaluates explicit project trust for ctx, returning any host error from
// ctx.IsProjectTrusted() so callers that must distinguish transient host errors
// from a false decision can do so. When cached for the same session+cwd+agentDir,
// returns the cached boolean and nil error.
func Check(ctx sdk.Context) (bool, error) {
	var zero sdk.Context
	if ctx == zero {
		return false, fmt.Errorf("empty sdk context")
	}
	sid := safeSessionID(ctx)
	cwd := safeCwd(ctx)
	agentDir := AgentDir(ctx)

	if sid != "" {
		mu.Lock()
		ent := sessions[sid]
		if ent != nil && ent.cwd == cwd && ent.agentDir == agentDir {
			t := ent.trusted
			mu.Unlock()
			return t, nil
		}
		mu.Unlock()
	}

	trusted, err := evaluate(ctx, cwd, agentDir)
	if err != nil {
		return false, err
	}

	if sid != "" {
		mu.Lock()
		ent := sessions[sid]
		if ent == nil {
			ent = &sessionEntry{}
			sessions[sid] = ent
		}
		if ent.cwd != cwd || ent.agentDir != agentDir {
			ent.warned = false
			ent.ignored = nil
		}
		ent.cwd = cwd
		ent.agentDir = agentDir
		ent.trusted = trusted
		mu.Unlock()
	}
	return trusted, nil
}

// Refresh forces a fresh trust evaluation for ctx (e.g. on session_start) and
// updates the per-session cache.
func Refresh(ctx sdk.Context) (bool, error) {
	var zero sdk.Context
	if ctx == zero {
		return false, fmt.Errorf("empty sdk context")
	}
	sid := safeSessionID(ctx)
	cwd := safeCwd(ctx)
	agentDir := AgentDir(ctx)
	trusted, err := evaluate(ctx, cwd, agentDir)
	if err != nil {
		return false, err
	}
	if sid != "" {
		mu.Lock()
		ent := sessions[sid]
		if ent == nil {
			ent = &sessionEntry{}
			sessions[sid] = ent
		}
		if ent.cwd != cwd || ent.agentDir != agentDir {
			ent.warned = false
			ent.ignored = nil
		}
		ent.cwd = cwd
		ent.agentDir = agentDir
		ent.trusted = trusted
		mu.Unlock()
	}
	return trusted, nil
}

// AgentDir resolves PiG's agent directory: PIG_CODING_AGENT_DIR, else
// <ctx.ConfigHome()>/agent when available, else ~/.pig/agent.
func AgentDir(ctx sdk.Context) string {
	if v := strings.TrimSpace(os.Getenv("PIG_CODING_AGENT_DIR")); v != "" {
		return expandTilde(v)
	}
	var zero sdk.Context
	if ctx != zero {
		if cfgHome, err := safeConfigHome(ctx); err == nil && strings.TrimSpace(cfgHome) != "" {
			return filepath.Join(strings.TrimSpace(cfgHome), "agent")
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".pig", "agent")
	}
	return ""
}

func evaluate(ctx sdk.Context, cwd, agentDir string) (bool, error) {
	hostTrusted, err := safeHostIsProjectTrusted(ctx)
	if err != nil {
		return false, err
	}
	if !hostTrusted {
		return false, nil
	}
	return IsStoredTrusted(cwd, agentDir), nil
}

// IsStoredTrusted checks PiG's <agentDir>/trust.json (nearest ancestor decision
// as in ProjectTrustStore.GetEntry, internal/codingagent/trust_manager.go:307-330)
// and falls back to defaultProjectTrust == "always" in <agentDir>/settings.json
// only when no stored decision exists. A stored false always returns false.
func IsStoredTrusted(cwd, agentDir string) bool {
	if strings.TrimSpace(cwd) == "" || strings.TrimSpace(agentDir) == "" {
		return false
	}
	decision, found, err := readStoredDecision(cwd, agentDir)
	if err != nil {
		return false
	}
	if found {
		return decision
	}
	return isDefaultProjectTrustAlways(agentDir)
}

func readStoredDecision(cwd, agentDir string) (decision bool, found bool, err error) {
	trustPath := filepath.Join(agentDir, "trust.json")
	data, readErr := os.ReadFile(trustPath)
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return false, false, nil
		}
		return false, false, readErr
	}
	data = stripBOM(data)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return false, false, err
	}
	if len(raw) == 0 {
		return false, false, nil
	}

	entries := make(map[string]*bool, len(raw))
	for k, v := range raw {
		switch strings.TrimSpace(string(v)) {
		case "true":
			b := true
			entries[k] = &b
		case "false":
			b := false
			entries[k] = &b
		case "null":
			entries[k] = nil
		default:
			return false, false, fmt.Errorf("invalid trust value for %q", k)
		}
	}

	// Build comparison-key lookup matching trust_manager.go:200-213.
	byKey := make(map[string][]*bool, len(entries))
	// Sort keys for deterministic matching when multiple casings exist on Windows.
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ck := pathComparisonKey(k)
		byKey[ck] = append(byKey[ck], entries[k])
	}

	for current := canonicalizeTrustPath(cwd); ; current = filepath.Dir(current) {
		ck := pathComparisonKey(current)
		for _, val := range byKey[ck] {
			if val != nil {
				return *val, true, nil
			}
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false, false, nil
		}
	}
}

func isDefaultProjectTrustAlways(agentDir string) bool {
	settingsPath := filepath.Join(agentDir, "settings.json")
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		return false
	}
	data = stripBOM(data)
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return false
	}
	v, ok := obj["defaultProjectTrust"].(string)
	return ok && strings.TrimSpace(v) == "always"
}

func canonicalizeTrustPath(p string) string {
	p = expandTilde(p)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if real, err := filepath.EvalSymlinks(p); err == nil && real != "" {
		p = real
	}
	return filepath.Clean(p)
}

func pathComparisonKey(p string) string {
	p = filepath.Clean(p)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

func expandTilde(p string) string {
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			return h
		}
	} else if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

func stripBOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}

// ── Startup ignored-project-config warning ──────────────────────────────────

// ScanIgnored inspects cwd for Class A project files that are ignored while
// the project is untrusted, returning counts grouped by kind.
func ScanIgnored(cwd string) map[string]int {
	counts := map[string]int{}
	if strings.TrimSpace(cwd) == "" {
		return counts
	}
	add := func(kind string, n int) {
		if n > 0 {
			counts[kind] += n
		}
	}

	// 1. Project MCP configs: .omp/mcp.json, .mcp.json
	for _, p := range []string{
		filepath.Join(cwd, ".omp", "mcp.json"),
		filepath.Join(cwd, ".mcp.json"),
	} {
		if isRegularFile(p) {
			add("MCP config", 1)
		}
	}

	// 2. Project plugins: .omp/plugins/*/{.omp-plugin,.claude-plugin}/plugin.json
	if entries, err := os.ReadDir(filepath.Join(cwd, ".omp", "plugins")); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			root := filepath.Join(cwd, ".omp", "plugins", e.Name())
			if isRegularFile(filepath.Join(root, ".omp-plugin", "plugin.json")) ||
				isRegularFile(filepath.Join(root, ".claude-plugin", "plugin.json")) {
				add("plugin", 1)
			}
		}
	}

	// 3. Project virtualenv: .venv/, venv/
	for _, name := range []string{".venv", "venv"} {
		dir := filepath.Join(cwd, name)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			add("Python venv", 1)
			break
		}
	}

	// 4. Project SSH configs: .omp/ssh.json, ssh.json, .ssh.json
	for _, p := range []string{
		filepath.Join(cwd, ".omp", "ssh.json"),
		filepath.Join(cwd, "ssh.json"),
		filepath.Join(cwd, ".ssh.json"),
	} {
		if isRegularFile(p) {
			add("SSH config", 1)
		}
	}

	// 5. Project secrets rules: .omp/secrets.yml
	if isRegularFile(filepath.Join(cwd, ".omp", "secrets.yml")) {
		add("secrets config", 1)
	}

	// 6. Project agents: .pig/agents/*.md, .omp/agents/*.md
	for _, sub := range []string{filepath.Join(".pig", "agents"), filepath.Join(".omp", "agents")} {
		if entries, err := os.ReadDir(filepath.Join(cwd, sub)); err == nil {
			n := 0
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
					n++
				}
			}
			add("project agent", n)
		}
	}

	// 7. Project settings: .omp/config.y(a)ml, .pig/config.y(a)ml
	for _, dir := range []string{filepath.Join(cwd, ".omp"), filepath.Join(cwd, ".pig")} {
		for _, name := range []string{"config.yml", "config.yaml"} {
			if isRegularFile(filepath.Join(dir, name)) {
				add("project settings", 1)
				break
			}
		}
	}

	// 8. Project LSP configs: lsp.{json,yaml,yml}, .lsp.* in cwd and .omp/.claude/.codex/.gemini
	lspNames := []string{"lsp.json", ".lsp.json", "lsp.yaml", ".lsp.yaml", "lsp.yml", ".lsp.yml"}
	for _, dir := range []string{
		cwd,
		filepath.Join(cwd, ".omp"),
		filepath.Join(cwd, ".claude"),
		filepath.Join(cwd, ".codex"),
		filepath.Join(cwd, ".gemini"),
	} {
		for _, name := range lspNames {
			if isRegularFile(filepath.Join(dir, name)) {
				add("LSP config", 1)
			}
		}
	}

	// 9. Project DAP configs: dap.{json,yaml,yml}, .dap.* in cwd and .omp/.claude/.codex/.gemini
	dapNames := []string{"dap.json", ".dap.json", "dap.yaml", ".dap.yaml", "dap.yml", ".dap.yml"}
	for _, dir := range []string{
		cwd,
		filepath.Join(cwd, ".omp"),
		filepath.Join(cwd, ".claude"),
		filepath.Join(cwd, ".codex"),
		filepath.Join(cwd, ".gemini"),
	} {
		for _, name := range dapNames {
			if isRegularFile(filepath.Join(dir, name)) {
				add("DAP config", 1)
			}
		}
	}

	// 10. Project WATCHDOG files
	for _, p := range []string{
		filepath.Join(cwd, "WATCHDOG.yml"),
		filepath.Join(cwd, "WATCHDOG.yaml"),
		filepath.Join(cwd, "WATCHDOG.md"),
		filepath.Join(cwd, ".omp", "WATCHDOG.yml"),
		filepath.Join(cwd, ".omp", "WATCHDOG.yaml"),
		filepath.Join(cwd, ".omp", "WATCHDOG.md"),
	} {
		if isRegularFile(p) {
			add("WATCHDOG config", 1)
		}
	}

	// 11. Project .envrc
	if isRegularFile(filepath.Join(cwd, ".envrc")) {
		add(".envrc", 1)
	}

	return counts
}

// FormatIgnoredWarning formats a concise one-line startup warning describing
// ignored project items by kind and count. Returns "" when counts is empty.
func FormatIgnoredWarning(counts map[string]int) string {
	if len(counts) == 0 {
		return ""
	}
	kinds := make([]string, 0, len(counts))
	for k, n := range counts {
		if n > 0 {
			kinds = append(kinds, k)
		}
	}
	if len(kinds) == 0 {
		return ""
	}
	sort.Strings(kinds)
	parts := make([]string, 0, len(kinds))
	for _, k := range kinds {
		n := counts[k]
		if n == 1 {
			parts = append(parts, fmt.Sprintf("1 %s", k))
		} else {
			parts = append(parts, fmt.Sprintf("%d %s", n, pluralizeKind(k)))
		}
	}
	return fmt.Sprintf("Untrusted project: ignored %s. Run /trust and restart to trust this project.", strings.Join(parts, ", "))
}

func pluralizeKind(kind string) string {
	switch {
	case strings.HasSuffix(kind, "s"), kind == ".envrc":
		return kind
	default:
		return kind + "s"
	}
}

// WarnIgnoredOnce emits ONE warning notification per session (and per cwd) when
// the project is untrusted and Class A project files were found and ignored.
func WarnIgnoredOnce(ctx sdk.Context) string {
	var zero sdk.Context
	if ctx == zero {
		return ""
	}
	if IsTrusted(ctx) {
		return ""
	}
	cwd := safeCwd(ctx)
	if cwd == "" {
		return ""
	}
	sid := safeSessionID(ctx)
	agentDir := AgentDir(ctx)
	key := sid
	if key == "" {
		key = "_cwd:" + canonicalizeTrustPath(cwd)
	}
	mu.Lock()
	ent := sessions[key]
	if ent != nil && ent.cwd == cwd && ent.agentDir == agentDir && ent.warned {
		mu.Unlock()
		return ""
	}
	mu.Unlock()

	counts := ScanIgnored(cwd)
	msg := FormatIgnoredWarning(counts)
	if msg == "" {
		return ""
	}

	mu.Lock()
	ent = sessions[key]
	if ent == nil {
		ent = &sessionEntry{cwd: cwd, agentDir: agentDir}
		sessions[key] = ent
	}
	if ent.cwd == cwd && ent.agentDir == agentDir && ent.warned {
		mu.Unlock()
		return ""
	}
	ent.cwd = cwd
	ent.agentDir = agentDir
	ent.warned = true
	ent.ignored = counts
	mu.Unlock()

	safeNotify(ctx, msg, "warning")
	return msg
}

func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

func safeHostIsProjectTrusted(ctx sdk.Context) (trusted bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			trusted = false
			err = fmt.Errorf("context inactive: %v", r)
		}
	}()
	return ctx.IsProjectTrusted()
}

func safeSessionID(ctx sdk.Context) string {
	var id string
	func() {
		defer func() { _ = recover() }()
		if v, err := ctx.GetSessionID(); err == nil {
			id = strings.TrimSpace(v)
		}
	}()
	return id
}

func safeCwd(ctx sdk.Context) string {
	var cwd string
	func() {
		defer func() { _ = recover() }()
		cwd = ctx.Cwd()
	}()
	return cwd
}

func safeConfigHome(ctx sdk.Context) (dir string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("context inactive: %v", r)
		}
	}()
	return ctx.ConfigHome()
}

func safeNotify(ctx sdk.Context, msg, level string) {
	func() {
		defer func() { _ = recover() }()
		ctx.Notify(msg, level)
	}()
}
