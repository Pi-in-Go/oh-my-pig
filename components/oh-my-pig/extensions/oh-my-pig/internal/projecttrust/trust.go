// Package projecttrust evaluates explicit project trust for oh-my-pig via PiG's
// ctx.IsProjectTrusted() API, with the `--untrusted-project` flag (read through
// ctx.GetFlag) forcing an untrusted project.
//
// Project files load only when the host reports trusted. Untrusted, either
// through the flag or the host's answer, or any host/transport error loads
// nothing from the project.
package projecttrust

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/lifecycle"
)

// TrustState mirrors omp's three trust outcomes. The PiG host API answers a
// boolean (ctx.IsProjectTrusted); an untrusted answer is recorded as refused.
type TrustState string

const (
	TrustStateTrusted   TrustState = "trusted"
	TrustStateRefused   TrustState = "refused"
	TrustStateUndecided TrustState = "undecided"
)

type sessionEntry struct {
	cwd     string
	state   TrustState
	trusted bool
	warned  bool
	ignored map[string]int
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
// The decision is cached per session and refreshed when cwd changes.
func IsTrusted(ctx sdk.Context) bool {
	trusted, _ := Check(ctx)
	return trusted
}

// State reports the project trust decision for ctx, returning ("", err) on
// host/transport error or an empty context.
func State(ctx sdk.Context) (TrustState, error) {
	var zero sdk.Context
	if ctx == zero {
		return "", fmt.Errorf("empty sdk context")
	}
	sid := safeSessionID(ctx)
	cwd := safeCwd(ctx)

	if sid != "" {
		mu.Lock()
		ent := sessions[sid]
		if ent != nil && ent.cwd == cwd && ent.state != "" {
			st := ent.state
			mu.Unlock()
			return st, nil
		}
		mu.Unlock()
	}

	st, err := safeHostProjectTrustState(ctx)
	if err != nil {
		return "", err
	}
	trusted := st == TrustStateTrusted

	if sid != "" {
		mu.Lock()
		ent := sessions[sid]
		if ent == nil {
			ent = &sessionEntry{}
			sessions[sid] = ent
		}
		if ent.cwd != cwd {
			ent.warned = false
			ent.ignored = nil
		}
		ent.cwd = cwd
		ent.state = st
		ent.trusted = trusted
		mu.Unlock()
	}
	return st, nil
}

// Check evaluates explicit project trust for ctx, returning any host error from
// ctx.IsProjectTrusted() so callers that must distinguish transient host errors
// from a false decision can do so. When cached for the same session+cwd,
// returns the cached boolean and nil error.
func Check(ctx sdk.Context) (bool, error) {
	st, err := State(ctx)
	if err != nil {
		return false, err
	}
	return st == TrustStateTrusted, nil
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
	st, err := safeHostProjectTrustState(ctx)
	if err != nil {
		return false, err
	}
	trusted := st == TrustStateTrusted
	if sid != "" {
		mu.Lock()
		ent := sessions[sid]
		if ent == nil {
			ent = &sessionEntry{}
			sessions[sid] = ent
		}
		if ent.cwd != cwd {
			ent.warned = false
			ent.ignored = nil
		}
		ent.cwd = cwd
		ent.state = st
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
// ignored project items by kind and count. Worded to stay accurate whether
// project trust was refused or left undecided (e.g. non-interactive / no-UI).
// Returns "" when counts is empty.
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
	return fmt.Sprintf("Project not trusted: ignored %s. Use /trust in an interactive session and restart to allow them.", strings.Join(parts, ", "))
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
// the project is not trusted (refused, undecided, or error) and Class A project
// files were found and ignored.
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
	key := sid
	if key == "" {
		key = "_cwd:" + canonicalPath(cwd)
	}
	mu.Lock()
	ent := sessions[key]
	if ent != nil && ent.cwd == cwd && ent.warned {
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
		ent = &sessionEntry{cwd: cwd}
		sessions[key] = ent
	}
	if ent.cwd == cwd && ent.warned {
		mu.Unlock()
		return ""
	}
	ent.cwd = cwd
	ent.warned = true
	ent.ignored = counts
	mu.Unlock()

	safeNotify(ctx, msg, "warning")
	return msg
}

func canonicalPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if real, err := filepath.EvalSymlinks(p); err == nil && real != "" {
		p = real
	}
	return filepath.Clean(p)
}

func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

func safeHostProjectTrustState(ctx sdk.Context) (state TrustState, err error) {
	defer func() {
		if r := recover(); r != nil {
			state = ""
			err = fmt.Errorf("context inactive: %v", r)
		}
	}()
	// `--untrusted-project` (omp's flag) forces every project-supplied config,
	// prompt and code to be ignored without touching the host's own decision.
	if forced, flagErr := ctx.GetFlag("untrusted-project"); flagErr == nil && truthyFlag(forced) {
		return TrustStateRefused, nil
	}
	trusted, err := ctx.IsProjectTrusted()
	if err != nil {
		return "", err
	}
	if trusted {
		return TrustStateTrusted, nil
	}
	return TrustStateRefused, nil
}

// truthyFlag reports whether a CLI flag value is set to a true-ish value.
func truthyFlag(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "true", "1", "yes", "on":
			return true
		}
	case float64:
		return t != 0
	case int:
		return t != 0
	}
	return false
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
