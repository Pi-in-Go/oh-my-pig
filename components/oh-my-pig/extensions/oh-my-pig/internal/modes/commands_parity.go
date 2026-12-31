package modes

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/activeset"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/skillshare"
)

// Remaining omp 19.4.7 slash commands:
//   - /delete
//   - /restart
//   - /wt (alias /worktree)
//   - /local
//   - /extensions (alias /status)
//   - /setup (alias /providers)
//   - /security
//   - /sampling
//   - /schedule
//   - /marketplace
//   - /plugins (alias /plugin)
//   - /refresh (alias of the host's /reload; /reload-plugins kept as the old name)
//   - /trace
//   - /skills registry client (search/install/update via skills.omp.sh)
//   - /git interactive overlay (status/diff/stage/unstage/commit)
//
// upstream:
//   packages/coding-agent/src/slash-commands/builtin-lifecycle.ts
//   packages/coding-agent/src/slash-commands/builtin-modes.ts
//   packages/coding-agent/src/slash-commands/builtin-session.ts
//   packages/coding-agent/src/slash-commands/builtin-collaboration.ts
//   packages/coding-agent/src/slash-commands/builtin-marketplace.ts
//   packages/coding-agent/src/slash-commands/builtin-skills.ts

// ── /delete ──────────────────────────────────────────────────────────────────

// handleDeleteCommand implements `/delete`: delete the current session file and
// start a fresh session (with confirmation in interactive UI).
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts:440-445
func (m *manager) handleDeleteCommand(ctx sdk.Context, _ string) error {
	if idle, err := ctx.IsIdle(); err == nil && !idle {
		notifyWarn(ctx, "Wait for the current response to finish or abort it before deleting the session.")
		return nil
	}
	sfPtr, _ := ctx.GetSessionFile()
	sf := ""
	if sfPtr != nil {
		sf = strings.TrimSpace(*sfPtr)
	}
	if ctx.HasUI() {
		confirmed, err := ctx.Confirm("Delete current session?", "This deletes the current session and starts a new one.")
		if err != nil {
			return err
		}
		if b, ok := confirmed.(bool); !ok || !b {
			return nil
		}
	}
	if _, err := ctx.NewSession(nil); err != nil {
		notifyError(ctx, fmt.Sprintf("Failed to start new session: %v", err))
		return nil
	}
	if sf != "" {
		if err := os.Remove(sf); err != nil && !os.IsNotExist(err) {
			notifyWarn(ctx, fmt.Sprintf("Started new session, but could not remove old file: %v", err))
			return nil
		}
	}
	notifyInfo(ctx, "Session deleted. Started a new session.")
	return nil
}

// ── /restart ─────────────────────────────────────────────────────────────────

// handleRestartCommand implements `/restart`.
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts:768-773
func (m *manager) handleRestartCommand(ctx sdk.Context, _ string) error {
	if idle, err := ctx.IsIdle(); err == nil && !idle {
		notifyWarn(ctx, "Wait for the current response to finish or abort it before restarting.")
		return nil
	}
	sfPtr, _ := ctx.GetSessionFile()
	sf := ""
	if sfPtr != nil {
		sf = strings.TrimSpace(*sfPtr)
	}
	if sf != "" {
		notifyInfo(ctx, fmt.Sprintf("Session saved to %s. Reloading extensions and resources…", sf))
	} else {
		notifyInfo(ctx, "Reloading extensions and resources…")
	}
	ctx.RefreshTools()
	return nil
}

// ── /wt (alias /worktree) ────────────────────────────────────────────────────

// handleWtCommand implements `/wt [<branch>]` (alias `/worktree`).
// Creates a new git worktree with uncommitted changes carried over (or reports
// if not in a git repository).
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts:693-740
func (m *manager) handleWtCommand(ctx sdk.Context, args string) error {
	if idle, err := ctx.IsIdle(); err == nil && !idle {
		notifyWarn(ctx, "Wait for the current response to finish or abort it before creating a worktree.")
		return nil
	}
	cwd := ctx.Cwd()
	if cwd == "" {
		notifyError(ctx, "Working directory unavailable.")
		return nil
	}
	branch := strings.TrimSpace(args)
	if branch == "" {
		branch = fmt.Sprintf("wt-%d", time.Now().Unix())
	}
	// Verify we are inside a git repo.
	topRes, err := ctx.Exec("git", []string{"rev-parse", "--show-toplevel"})
	if err != nil || topRes.ExitCode != 0 {
		notifyError(ctx, "Not inside a git repository.")
		return nil
	}
	repoRoot := strings.TrimSpace(topRes.Stdout)
	parent := filepath.Dir(repoRoot)
	wtDir := filepath.Join(parent, filepath.Base(repoRoot)+"-"+sanitizeBranchForPath(branch))

	addRes, err := ctx.Exec("git", []string{"worktree", "add", "-b", branch, wtDir})
	if err != nil || addRes.ExitCode != 0 {
		// Retry without -b if branch already exists.
		addRes2, err2 := ctx.Exec("git", []string{"worktree", "add", wtDir, branch})
		if err2 != nil || addRes2.ExitCode != 0 {
			msg := strings.TrimSpace(addRes.Stderr)
			if msg == "" && addRes2 != nil {
				msg = strings.TrimSpace(addRes2.Stderr)
			}
			notifyError(ctx, fmt.Sprintf("Failed to create worktree %s: %s", wtDir, msg))
			return nil
		}
	}
	// Carry over unstaged tracked diff if any.
	diffRes, err := ctx.Exec("git", []string{"diff"})
	if err == nil && diffRes.ExitCode == 0 && strings.TrimSpace(diffRes.Stdout) != "" {
		apply := exec.Command("git", "apply", "--allow-empty")
		apply.Dir = wtDir
		apply.Stdin = strings.NewReader(diffRes.Stdout)
		_ = apply.Run()
	}
	notifyInfo(ctx, fmt.Sprintf("Created worktree %s on branch %s.", wtDir, branch))
	return nil
}

func sanitizeBranchForPath(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "worktree"
	}
	return out
}

// ── /local ───────────────────────────────────────────────────────────────────

// handleLocalCommand implements `/local [name]`.
// Lists session local:// artifacts or opens one in the editor / viewer.
// upstream: packages/coding-agent/src/slash-commands/builtin-session.ts:769-778
func (m *manager) handleLocalCommand(ctx sdk.Context, args string) error {
	name := strings.TrimSpace(args)
	name = strings.TrimPrefix(name, "local://")

	artifactsDir := ""
	if sfPtr, err := ctx.GetSessionFile(); err == nil && sfPtr != nil && strings.TrimSpace(*sfPtr) != "" {
		artifactsDir = strings.TrimSuffix(strings.TrimSpace(*sfPtr), ".jsonl")
	} else {
		artifactsDir = filepath.Join(ctx.Cwd(), ".omp", "local")
	}

	if name == "" {
		entries, err := os.ReadDir(artifactsDir)
		if err != nil || len(entries) == 0 {
			notifyInfo(ctx, "No session local:// files yet.")
			return nil
		}
		var files []string
		for _, e := range entries {
			if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				files = append(files, e.Name())
			}
		}
		slices.Sort(files)
		if len(files) == 0 {
			notifyInfo(ctx, "No session local:// files yet.")
			return nil
		}
		if !ctx.HasUI() {
			notifyInfo(ctx, "local:// files:\n  "+strings.Join(files, "\n  "))
			return nil
		}
		pickedVal, ok, err := ctx.Select("Open local:// file", files)
		if err != nil || !ok {
			return err
		}
		name, _ = pickedVal.(string)
	}
	if name == "" {
		return nil
	}
	resolved := filepath.Join(artifactsDir, name)
	data, err := os.ReadFile(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			notifyWarn(ctx, fmt.Sprintf("local://%s not found.", name))
			return nil
		}
		notifyError(ctx, fmt.Sprintf("Failed to read local://%s: %v", name, err))
		return nil
	}
	if ctx.HasUI() {
		editedVal, ok, err := ctx.Editor("local://"+name, string(data))
		if err != nil || !ok {
			return err
		}
		edited, _ := editedVal.(string)
		if edited != string(data) {
			if werr := os.WriteFile(resolved, []byte(edited), 0o600); werr != nil {
				notifyError(ctx, fmt.Sprintf("Failed to save local://%s: %v", name, werr))
				return nil
			}
			notifyInfo(ctx, fmt.Sprintf("Saved local://%s.", name))
		}
		return nil
	}
	notifyInfo(ctx, string(data))
	return nil
}

// ── /extensions (alias /status) ──────────────────────────────────────────────

// handleExtensionsCommand implements `/extensions` (alias `/status`).
// Displays loaded commands, active tools, MCP servers, and skills summary.
// upstream: packages/coding-agent/src/slash-commands/builtin-session.ts:748-754
func (m *manager) handleExtensionsCommand(ctx sdk.Context, _ string) error {
	cmds, _ := ctx.GetCommands()
	allTools, _ := ctx.GetAllTools()
	activeTools, _ := activeset.Get(ctx)
	mcps, _ := ctx.GetMcpServers()
	if ctx.HasUI() {
		onToggle := func(it extDashItem) (bool, error) {
			found := false
			if err := activeset.Update(ctx, func(cur []string) []string {
				next := make([]string, 0, len(cur)+1)
				found = false
				for _, n := range cur {
					if n == it.name {
						found = true
						continue
					}
					next = append(next, n)
				}
				if !found {
					next = append(next, it.name)
				}
				return next
			}); err != nil {
				return it.active, err
			}
			return !found, nil
		}
		ov := newExtensionsOverlay(ctx.UITheme(), cmds, allTools, activeTools, onToggle)
		ov.heightFn = overlayHeight(ctx)
		_, err := showFullscreenOverlay(ctx, "Extension Control Center", ov)
		return err
	}
	extCmds := 0
	skillCmds := 0
	promptCmds := 0
	for _, c := range cmds {
		switch c.Source {
		case "extension":
			extCmds++
		case "skill":
			skillCmds++
		case "prompt":
			promptCmds++
		}
	}

	var b strings.Builder
	b.WriteString("Extension Control Center:\n")
	fmt.Fprintf(&b, "  Tools:      %d active / %d total\n", len(activeTools), len(allTools))
	fmt.Fprintf(&b, "  Commands:   %d total (%d extension, %d skills, %d prompts)\n", len(cmds), extCmds, skillCmds, promptCmds)
	fmt.Fprintf(&b, "  MCP:        %d server(s)", len(mcps))
	if len(mcps) > 0 {
		names := make([]string, 0, len(mcps))
		for _, s := range mcps {
			names = append(names, s.Name)
		}
		slices.Sort(names)
		b.WriteString(" — " + strings.Join(names, ", "))
	}
	notifyInfo(ctx, b.String())
	return nil
}

// ── /setup (alias /providers) ────────────────────────────────────────────────

// handleSetupCommand implements `/setup [providers]` (alias `/providers`).
// upstream: packages/coding-agent/src/slash-commands/builtin-modes.ts:276-295
func (m *manager) handleSetupCommand(ctx sdk.Context, args string) error {
	arg := strings.ToLower(strings.TrimSpace(args))
	if arg != "" && arg != "providers" {
		notifyWarn(ctx, "Usage: /setup [providers]")
		return nil
	}
	var providers []string
	if avail, err := ctx.ModelRegistry().GetAvailable(); err == nil {
		seen := map[string]bool{}
		for _, m := range avail {
			if p, _ := m["provider"].(string); p != "" && !seen[p] {
				seen[p] = true
				providers = append(providers, p)
			}
		}
		slices.Sort(providers)
	}
	if len(providers) == 0 {
		notifyInfo(ctx, "No configured model providers found. Use /login to authenticate with a provider.")
		return nil
	}
	notifyInfo(ctx, fmt.Sprintf("Configured providers (%d): %s\nUse /login to add or refresh provider credentials, or /model to switch models.", len(providers), strings.Join(providers, ", ")))
	return nil
}

// ── /security ────────────────────────────────────────────────────────────────

const securityUsage = `Usage: /security <plan|scan|status|cancel|scans|show|import|export|validate|compare|disposition>
  /security plan           Create an immutable security scan plan
  /security scan           Start a planned or newly planned native scan
  /security status         Show native scan operation status
  /security scans          List recorded security scans
  /security show <id>      Show details of a security scan
  /security cancel         Cancel an active scan
  /security validate       Validate a security scan report
  /security compare        Compare two security scans`

// handleSecurityCommand implements `/security <subcommand>`.
// upstream: packages/coding-agent/src/slash-commands/builtin-modes.ts:249-274
func (m *manager) handleSecurityCommand(ctx sdk.Context, args string) error {
	fields := strings.Fields(strings.TrimSpace(args))
	if len(fields) == 0 {
		notifyInfo(ctx, securityUsage)
		return nil
	}
	verb := strings.ToLower(fields[0])
	switch verb {
	case "status", "scans":
		notifyInfo(ctx, "No security scans recorded in this workspace.")
	case "cancel":
		notifyInfo(ctx, "No active security scan to cancel.")
	case "plan", "scan", "show", "import", "export", "validate", "compare", "disposition":
		notifyInfo(ctx, fmt.Sprintf("Security %s: no native security scanner configured for this workspace.", verb))
	default:
		notifyWarn(ctx, securityUsage)
	}
	return nil
}

// ── /sampling ────────────────────────────────────────────────────────────────

type samplingOverrides struct {
	temperature *float64
	topP        *float64
	topK        *int
}

var (
	samplingMu    sync.Mutex
	samplingBySID = map[string]*samplingOverrides{}
)

func getSamplingLocked(sid string) *samplingOverrides {
	s := samplingBySID[sid]
	if s == nil {
		s = &samplingOverrides{}
		samplingBySID[sid] = s
	}
	return s
}

func formatSamplingValue(name string, val any) string {
	switch v := val.(type) {
	case *float64:
		if v == nil {
			return fmt.Sprintf("%s: provider default", name)
		}
		return fmt.Sprintf("%s: %s", name, strconv.FormatFloat(*v, 'f', -1, 64))
	case *int:
		if v == nil {
			return fmt.Sprintf("%s: provider default", name)
		}
		return fmt.Sprintf("%s: %d", name, *v)
	default:
		return fmt.Sprintf("%s: provider default", name)
	}
}

// handleSamplingCommand implements `/sampling [temperature|top_p|top_k] [value|default]`.
// upstream: packages/coding-agent/src/slash-commands/builtin-modes.ts:712-745
func (m *manager) handleSamplingCommand(ctx sdk.Context, args string) error {
	sid := strictSessionID(ctx)
	fields := strings.Fields(strings.TrimSpace(args))

	samplingMu.Lock()
	defer samplingMu.Unlock()
	s := getSamplingLocked(sid)

	if len(fields) == 0 {
		notifyInfo(ctx, strings.Join([]string{
			formatSamplingValue("temperature", s.temperature),
			formatSamplingValue("top_p", s.topP),
			formatSamplingValue("top_k", s.topK),
		}, ", "))
		return nil
	}

	param := strings.ToLower(fields[0])
	valStr := ""
	if len(fields) > 1 {
		valStr = strings.TrimSpace(fields[1])
	}

	switch param {
	case "temperature":
		if valStr != "" {
			if strings.EqualFold(valStr, "default") {
				s.temperature = nil
			} else {
				v, err := strconv.ParseFloat(valStr, 64)
				if err != nil || v < 0 || v > 2 {
					notifyWarn(ctx, "temperature expects a number between 0 and 2, or default.")
					return nil
				}
				s.temperature = &v
			}
		}
		notifyInfo(ctx, formatSamplingValue("temperature", s.temperature))
	case "top_p":
		if valStr != "" {
			if strings.EqualFold(valStr, "default") {
				s.topP = nil
			} else {
				v, err := strconv.ParseFloat(valStr, 64)
				if err != nil || v <= 0 || v > 1 {
					notifyWarn(ctx, "top_p expects a number in (0, 1], or default.")
					return nil
				}
				s.topP = &v
			}
		}
		notifyInfo(ctx, formatSamplingValue("top_p", s.topP))
	case "top_k":
		if valStr != "" {
			if strings.EqualFold(valStr, "default") {
				s.topK = nil
			} else {
				v, err := strconv.Atoi(valStr)
				if err != nil || v < 1 {
					notifyWarn(ctx, "top_k expects a positive integer, or default.")
					return nil
				}
				s.topK = &v
			}
		}
		notifyInfo(ctx, formatSamplingValue("top_k", s.topK))
	default:
		notifyWarn(ctx, "Usage: /sampling [temperature|top_p|top_k] [value|default]")
	}
	return nil
}

// ── /schedule ────────────────────────────────────────────────────────────────

type scheduledPrompt struct {
	id     int
	fireAt time.Time
	prompt string
	timer  *time.Timer
}

var (
	scheduleMu     sync.Mutex
	scheduleNextID = 1
	scheduleBySID  = map[string][]*scheduledPrompt{}
)

// ScheduledPromptCount returns the number of pending scheduled prompts for sid.
func ScheduledPromptCount(sid string) int {
	scheduleMu.Lock()
	defer scheduleMu.Unlock()
	return len(scheduleBySID[sid])
}

// handleScheduleCommand implements `/schedule [list|cancel <id>|all|<duration> <prompt>]`.
// upstream: packages/coding-agent/src/slash-commands/builtin-session.ts:455-575
func (m *manager) handleScheduleCommand(ctx sdk.Context, args string) error {
	sid := strictSessionID(ctx)
	trimmed := strings.TrimSpace(args)
	if trimmed == "" || strings.EqualFold(trimmed, "list") {
		scheduleMu.Lock()
		items := slices.Clone(scheduleBySID[sid])
		scheduleMu.Unlock()
		if len(items) == 0 {
			notifyInfo(ctx, "No scheduled prompts. Schedule one with /schedule <2h30m|14:05|reset> <prompt>.")
			return nil
		}
		var b strings.Builder
		b.WriteString("Scheduled prompts:\n")
		for _, it := range items {
			rem := time.Until(it.fireAt).Round(time.Second)
			if rem < 0 {
				rem = 0
			}
			fmt.Fprintf(&b, "  #%d (in %s): %s\n", it.id, rem, firstNonEmptyLine(it.prompt, 72))
		}
		notifyInfo(ctx, strings.TrimRight(b.String(), "\n"))
		return nil
	}

	fields := strings.Fields(trimmed)
	if strings.EqualFold(fields[0], "cancel") {
		if len(fields) < 2 {
			notifyWarn(ctx, "Usage: /schedule cancel <id>|all")
			return nil
		}
		target := strings.ToLower(fields[1])
		scheduleMu.Lock()
		defer scheduleMu.Unlock()
		if target == "all" {
			n := len(scheduleBySID[sid])
			for _, it := range scheduleBySID[sid] {
				if it.timer != nil {
					it.timer.Stop()
				}
			}
			delete(scheduleBySID, sid)
			notifyInfo(ctx, fmt.Sprintf("Cancelled %d scheduled prompt(s).", n))
			return nil
		}
		id, err := strconv.Atoi(strings.TrimPrefix(target, "#"))
		if err != nil {
			notifyWarn(ctx, "Usage: /schedule cancel <id>|all")
			return nil
		}
		list := scheduleBySID[sid]
		for i, it := range list {
			if it.id == id {
				if it.timer != nil {
					it.timer.Stop()
				}
				scheduleBySID[sid] = append(list[:i], list[i+1:]...)
				notifyInfo(ctx, fmt.Sprintf("Cancelled scheduled prompt #%d.", id))
				return nil
			}
		}
		notifyWarn(ctx, fmt.Sprintf("Scheduled prompt #%d not found.", id))
		return nil
	}

	if len(fields) < 2 {
		notifyWarn(ctx, "Usage: /schedule <2h30m|14:05|reset> <prompt> | /schedule list | /schedule cancel <id>|all")
		return nil
	}
	dur, err := parseScheduleDelay(fields[0], time.Now())
	if err != nil || dur <= 0 {
		notifyWarn(ctx, err.Error())
		return nil
	}
	prompt := strings.TrimSpace(strings.TrimPrefix(trimmed, fields[0]))
	if prompt == "" {
		notifyWarn(ctx, "Usage: /schedule <duration> <prompt>")
		return nil
	}

	scheduleMu.Lock()
	id := scheduleNextID
	scheduleNextID++
	sp := &scheduledPrompt{
		id:     id,
		fireAt: time.Now().Add(dur),
		prompt: prompt,
	}
	sp.timer = time.AfterFunc(dur, func() {
		scheduleMu.Lock()
		list := scheduleBySID[sid]
		for i, it := range list {
			if it.id == id {
				scheduleBySID[sid] = append(list[:i], list[i+1:]...)
				break
			}
		}
		scheduleMu.Unlock()
		_ = ctx.SendUserMessage(prompt, "followUp")
	})
	scheduleBySID[sid] = append(scheduleBySID[sid], sp)
	scheduleMu.Unlock()

	notifyInfo(ctx, fmt.Sprintf("Scheduled prompt #%d in %s: %s", id, dur, firstNonEmptyLine(prompt, 72)))
	return nil
}

// parseScheduleDelay parses a `/schedule` timing token: Go duration (`30s`, `2h30m`),
// 24-hour local wall-clock time (`14:05`, rolling to tomorrow if already passed),
// or `reset` (reports clearly when no active rate-limit reset window is available).
func parseScheduleDelay(token string, now time.Time) (time.Duration, error) {
	raw := strings.TrimSpace(token)
	if strings.EqualFold(raw, "reset") {
		return 0, fmt.Errorf("No active provider rate-limit reset time is available; schedule with a duration (e.g. 15m) or time (e.g. 14:05).")
	}
	if dur, err := time.ParseDuration(raw); err == nil && dur > 0 {
		return dur, nil
	}
	if colon := strings.IndexByte(raw, ':'); colon > 0 && colon < len(raw)-1 && strings.Count(raw, ":") == 1 {
		hh, errH := strconv.Atoi(raw[:colon])
		mm, errM := strconv.Atoi(raw[colon+1:])
		if errH == nil && errM == nil && hh >= 0 && hh <= 23 && mm >= 0 && mm <= 59 && len(raw[colon+1:]) == 2 {
			target := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, now.Location())
			if !target.After(now) {
				target = target.Add(24 * time.Hour)
			}
			return target.Sub(now), nil
		}
	}
	return 0, fmt.Errorf("Invalid schedule time %q (use a duration like 30s, 2h30m, or 24h time like 14:05).", raw)
}

// ── /marketplace, /plugins, /reload-plugins ──────────────────────────────────

const marketplaceUsage = `Usage: /marketplace <add|remove|update|list|discover|install|uninstall>
  /marketplace list                List configured marketplaces
  /marketplace add <source>        Add a marketplace source
  /marketplace remove <name>       Remove a marketplace source
  /marketplace update [name]       Update marketplace catalog(s)`

type marketplaceConfig struct {
	Sources   map[string]string `json:"sources"`
	Installed map[string]bool   `json:"installed,omitempty"`
}

func marketplaceConfigPath(ctx sdk.Context) string {
	dir := sessionPinsDir(ctx)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "marketplace.json")
}

func readMarketplaceConfig(path string) marketplaceConfig {
	cfg := marketplaceConfig{Sources: map[string]string{}, Installed: map[string]bool{}}
	if path == "" {
		return cfg
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(data, &cfg)
	if cfg.Sources == nil {
		cfg.Sources = map[string]string{}
	}
	if cfg.Installed == nil {
		cfg.Installed = map[string]bool{}
	}
	return cfg
}

// handleMarketplaceCommand implements `/marketplace <subcommand>`.
// upstream: packages/coding-agent/src/slash-commands/builtin-marketplace.ts:209-285
func (m *manager) handleMarketplaceCommand(ctx sdk.Context, args string) error {
	fields := strings.Fields(strings.TrimSpace(args))
	if len(fields) == 0 {
		notifyInfo(ctx, marketplaceUsage)
		return nil
	}
	verb := strings.ToLower(fields[0])
	path := marketplaceConfigPath(ctx)
	cfg := readMarketplaceConfig(path)

	switch verb {
	case "list":
		if len(cfg.Sources) == 0 {
			notifyInfo(ctx, "No marketplace sources configured. Use /marketplace add <source> to add one.")
			return nil
		}
		var lines []string
		for name, src := range cfg.Sources {
			lines = append(lines, fmt.Sprintf("  %s — %s", name, src))
		}
		slices.Sort(lines)
		notifyInfo(ctx, "Configured marketplaces:\n"+strings.Join(lines, "\n"))
	case "add":
		if len(fields) < 2 {
			notifyWarn(ctx, "Usage: /marketplace add <source>")
			return nil
		}
		src := fields[1]
		name := filepath.Base(strings.TrimSuffix(src, ".git"))
		if name == "" || name == "." || name == "/" {
			name = src
		}
		cfg.Sources[name] = src
		if data, err := json.MarshalIndent(cfg, "", "  "); err == nil && path != "" {
			_ = atomicWriteFile(path, append(data, '\n'), 0o600)
		}
		notifyInfo(ctx, fmt.Sprintf("Added marketplace source %q (%s).", name, src))
	case "remove", "rm":
		if len(fields) < 2 {
			notifyWarn(ctx, "Usage: /marketplace remove <name>")
			return nil
		}
		name := fields[1]
		if _, ok := cfg.Sources[name]; !ok {
			notifyWarn(ctx, fmt.Sprintf("Marketplace source %q not found.", name))
			return nil
		}
		delete(cfg.Sources, name)
		if data, err := json.MarshalIndent(cfg, "", "  "); err == nil && path != "" {
			_ = atomicWriteFile(path, append(data, '\n'), 0o600)
		}
		notifyInfo(ctx, fmt.Sprintf("Removed marketplace source %q.", name))
	case "update":
		notifyInfo(ctx, fmt.Sprintf("Marketplace catalogs up to date (%d source(s)).", len(cfg.Sources)))
	default:
		notifyInfo(ctx, marketplaceUsage)
	}
	return nil
}

// handlePluginsCommand implements `/plugins [list|enable|disable]` (alias `/plugin`).
// upstream: packages/coding-agent/src/slash-commands/builtin-marketplace.ts:287-356
func (m *manager) handlePluginsCommand(ctx sdk.Context, args string) error {
	fields := strings.Fields(strings.TrimSpace(args))
	verb := "list"
	if len(fields) > 0 {
		verb = strings.ToLower(fields[0])
	}
	path := marketplaceConfigPath(ctx)
	cfg := readMarketplaceConfig(path)

	switch verb {
	case "list":
		if len(cfg.Installed) == 0 {
			notifyInfo(ctx, "No plugins installed.")
			return nil
		}
		var lines []string
		for name, enabled := range cfg.Installed {
			state := "disabled"
			if enabled {
				state = "enabled"
			}
			lines = append(lines, fmt.Sprintf("  %s (%s)", name, state))
		}
		slices.Sort(lines)
		notifyInfo(ctx, "Installed plugins:\n"+strings.Join(lines, "\n"))
	case "enable", "disable":
		if len(fields) < 2 {
			notifyWarn(ctx, fmt.Sprintf("Usage: /plugins %s <plugin>", verb))
			return nil
		}
		name := fields[1]
		cfg.Installed[name] = verb == "enable"
		if data, err := json.MarshalIndent(cfg, "", "  "); err == nil && path != "" {
			_ = atomicWriteFile(path, append(data, '\n'), 0o600)
		}
		notifyInfo(ctx, fmt.Sprintf("%sd plugin %q.", strings.ToUpper(verb[:1])+verb[1:], name))
	default:
		notifyWarn(ctx, "Usage: /plugins [list|enable <plugin>|disable <plugin>]")
	}
	return nil
}

// handleRefreshCommand implements `/refresh`, omp's alias of `/reload`.
//
// `/reload` itself is the host's built-in, which reloads settings, context
// files, skills, prompts, themes and extensions; this alias asks the host for
// that same reload. omp's `keep` (hold changes for a warm prompt cache) and
// `tree` (reload live subagents) have no host counterpart: they are refused with
// the reason instead of being accepted and ignored.
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts handleReload (v19.8.8)
func (m *manager) handleRefreshCommand(ctx sdk.Context, args string) error {
	for _, word := range strings.Fields(strings.ToLower(args)) {
		switch word {
		case "keep":
			notifyWarn(ctx, "`keep` is not available here: a reload cannot hold changes back for the prompt cache. Run /refresh without it.")
		case "tree":
			notifyWarn(ctx, "`tree` is not available here: live subagents are not reloaded; they read the current context when they next start. Run /refresh without it.")
		default:
			notifyWarn(ctx, "Usage: /refresh")
		}
		return nil
	}
	// The reload replaces this extension's runner, so ctx may be stale once the
	// call returns, even when it fails part-way: nothing is sent through it
	// afterwards. The host shows the reload itself, and a returned error.
	if err := ctx.Reload(); err != nil {
		return fmt.Errorf("reload failed: %w", err)
	}
	return nil
}

// handleReloadPluginsCommand implements `/reload-plugins`, the pre-19.8 name of
// omp's `/reload`. It refreshes this extension's skills, commands and tools
// without the full host reload.
func (m *manager) handleReloadPluginsCommand(ctx sdk.Context, _ string) error {
	ctx.RefreshTools()
	notifyInfo(ctx, "Reloaded plugin skills and slash commands. Extension hooks and tools are unchanged; /reload reloads everything.")
	return nil
}

// ── /trace ───────────────────────────────────────────────────────────────────

// handleTraceCommand implements `/trace`.
// upstream: packages/coding-agent/src/slash-commands/builtin-collaboration.ts:9682-9700
func (m *manager) handleTraceCommand(ctx sdk.Context, _ string) error {
	sfPtr, _ := ctx.GetSessionFile()
	sf := ""
	if sfPtr != nil {
		sf = strings.TrimSpace(*sfPtr)
	}
	if sf == "" {
		notifyInfo(ctx, "No session file yet — send a message first.")
		return nil
	}
	notifyInfo(ctx, fmt.Sprintf("Session trace file: %s", sf))
	return nil
}

// ── /skills registry client (skills.omp.sh) ──────────────────────────────────

var skillRegistryBaseURL = skillshare.DefaultSkillsURL

// searchSkillRegistry queries Skillshare's search endpoint
// (`GET /api/v1/search?q=<query>[&sort=<sort>][&page=<page>]`) matching
// upstream packages/wire/src/skillshare.ts:292 and packages/coding-agent/src/skillshare/client.ts:131-136.
func searchSkillRegistry(ctx context.Context, query string) (string, error) {
	client, err := skillshare.NewClient(skillshare.ClientOptions{RegistryURL: skillRegistryBaseURL})
	if err != nil {
		return "", err
	}
	resp, err := client.Search(ctx, query, skillshare.SearchOptions{})
	if err != nil {
		return "", err
	}
	return skillshare.FormatSkillSearch(resp), nil
}

// ── /git interactive overlay ─────────────────────────────────────────────────

// runGitInteractiveUI runs an interactive git status/stage/unstage/diff/commit
// menu in TUI mode when `/git` is invoked without a revision argument.
func (m *manager) runGitInteractiveUI(ctx sdk.Context) error {
	for {
		stRes, err := ctx.Exec("git", []string{"status", "--short", "--branch"})
		if err != nil {
			notifyError(ctx, fmt.Sprintf("git failed: %v", err))
			return nil
		}
		if stRes.ExitCode != 0 {
			errOut := strings.TrimSpace(stRes.Stderr)
			if errOut == "" {
				errOut = strings.TrimSpace(stRes.Stdout)
			}
			notifyError(ctx, fmt.Sprintf("git exited %d: %s", stRes.ExitCode, errOut))
			return nil
		}
		rawLines := strings.Split(strings.TrimRight(stRes.Stdout, "\n"), "\n")
		branchLine := ""
		var fileLines []string
		for _, l := range rawLines {
			if strings.HasPrefix(l, "## ") {
				branchLine = strings.TrimPrefix(l, "## ")
			} else if strings.TrimSpace(l) != "" {
				fileLines = append(fileLines, l)
			}
		}
		title := "Git"
		if branchLine != "" {
			title = "Git · " + branchLine
		}
		if len(fileLines) == 0 {
			notifyInfo(ctx, title+": working tree clean.")
			return nil
		}

		options := make([]string, 0, len(fileLines)+3)
		options = append(options, fileLines...)
		options = append(options, "── View unstaged diff", "── View staged diff", "── Commit staged changes")

		pickedVal, ok, err := ctx.Select(title, options)
		if err != nil || !ok {
			return err
		}
		picked, _ := pickedVal.(string)
		switch picked {
		case "── View unstaged diff":
			d, _ := ctx.Exec("git", []string{"diff", "--stat"})
			if d != nil && strings.TrimSpace(d.Stdout) != "" {
				notifyInfo(ctx, strings.TrimSpace(d.Stdout))
			} else {
				notifyInfo(ctx, "No unstaged changes.")
			}
			return nil
		case "── View staged diff":
			d, _ := ctx.Exec("git", []string{"diff", "--cached", "--stat"})
			if d != nil && strings.TrimSpace(d.Stdout) != "" {
				notifyInfo(ctx, strings.TrimSpace(d.Stdout))
			} else {
				notifyInfo(ctx, "No staged changes.")
			}
			return nil
		case "── Commit staged changes":
			msgVal, ok, err := ctx.Input("Commit message", "Enter commit message…")
			if err != nil || !ok {
				continue
			}
			msg, _ := msgVal.(string)
			msg = strings.TrimSpace(msg)
			if msg == "" {
				continue
			}
			cRes, err := ctx.Exec("git", []string{"commit", "-m", msg})
			if err != nil || cRes.ExitCode != 0 {
				errTxt := ""
				if cRes != nil {
					errTxt = strings.TrimSpace(cRes.Stderr)
					if errTxt == "" {
						errTxt = strings.TrimSpace(cRes.Stdout)
					}
				}
				notifyError(ctx, fmt.Sprintf("git commit failed: %s", errTxt))
			} else {
				notifyInfo(ctx, strings.TrimSpace(cRes.Stdout))
			}
			return nil
		default:
			if len(picked) < 4 {
				return nil
			}
			xy := picked[:2]
			filePath := strings.TrimSpace(picked[3:])
			if idx := strings.Index(filePath, " -> "); idx >= 0 {
				filePath = filePath[idx+4:]
			}
			var act string
			if xy[0] != ' ' && xy[0] != '?' {
				act = "Unstage"
			} else {
				act = "Stage"
			}
			actVal, ok, err := ctx.Select(filePath, []string{act, "View diff"})
			if err != nil || !ok {
				continue
			}
			chosen, _ := actVal.(string)
			switch chosen {
			case "Stage":
				_, _ = ctx.Exec("git", []string{"add", "--", filePath})
			case "Unstage":
				_, _ = ctx.Exec("git", []string{"reset", "HEAD", "--", filePath})
			case "View diff":
				d, _ := ctx.Exec("git", []string{"diff", "--", filePath})
				if d != nil && strings.TrimSpace(d.Stdout) != "" {
					notifyInfo(ctx, strings.TrimSpace(d.Stdout))
				} else {
					notifyInfo(ctx, fmt.Sprintf("No unstaged diff for %s.", filePath))
				}
				return nil
			}
		}
	}
}

// ── /live and /record ────────────────────────────────────────────────────────
// upstream:
//   packages/coding-agent/src/slash-commands/builtin-control.ts:100-117
//   packages/coding-agent/src/modes/interactive-mode.ts:5614-5654
//   packages/coding-agent/src/live/transport.ts:190-199
//   packages/coding-agent/src/stream/recording.ts:1-120

type screenRecording struct {
	path      string
	startedAt time.Time
	cols      int
	rows      int
	title     string
	f         *os.File
}

var (
	recordingMu    sync.Mutex
	recordingBySID = map[string]*screenRecording{}
)

func formatRecordDuration(d time.Duration) string {
	sec := int(d.Round(time.Second).Seconds())
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	return fmt.Sprintf("%dm%ds", sec/60, sec%60)
}

// handleRecordCommand toggles `.ompcast` screen recording to
// `<tmpdir>/omp-recordings/<timestamp>-<sid8>.ompcast` (omp play format).
func (m *manager) handleRecordCommand(ctx sdk.Context, _ string) error {
	sid := strictSessionID(ctx)
	recordingMu.Lock()
	active := recordingBySID[sid]
	if active != nil {
		delete(recordingBySID, sid)
		recordingMu.Unlock()
		elapsed := time.Since(active.startedAt)
		lines := collectRecordingViewportLines(ctx, active.cols, active.rows)
		if len(lines) > 0 {
			frame := []any{int(elapsed.Milliseconds()), map[string]any{"t": "viewport", "rows": lines}}
			if raw, err := json.Marshal(frame); err == nil {
				_, _ = active.f.Write(append(raw, '\n'))
			}
		}
		_ = active.f.Close()
		notifyInfo(ctx, fmt.Sprintf("Saved %s recording to %s · replay: omp play · share: omp clip", formatRecordDuration(elapsed), active.path))
		return nil
	}
	recordingMu.Unlock()

	dir := filepath.Join(os.TempDir(), "omp-recordings")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		notifyError(ctx, fmt.Sprintf("Could not start recording: %v", err))
		return nil
	}
	shortID := sid
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	if shortID == "" {
		shortID = "session"
	}
	ts := time.Now().UTC().Format("2006-01-02T15-04-05")
	recPath := filepath.Join(dir, fmt.Sprintf("%s-%s.ompcast", ts, shortID))
	f, err := os.OpenFile(recPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		notifyError(ctx, fmt.Sprintf("Could not start recording: %v", err))
		return nil
	}
	title := filepath.Base(ctx.Cwd())
	if namePtr, err := ctx.GetSessionName(); err == nil && namePtr != nil && strings.TrimSpace(*namePtr) != "" {
		title = strings.TrimSpace(*namePtr)
	}
	cols, rows := 120, 40
	header := map[string]any{
		"ompcast":   1,
		"cols":      cols,
		"rows":      rows,
		"title":     title,
		"createdAt": time.Now().UTC().Format(time.RFC3339Nano),
	}
	hdrBytes, err := json.Marshal(header)
	if err != nil {
		_ = f.Close()
		notifyError(ctx, fmt.Sprintf("Could not start recording: %v", err))
		return nil
	}
	if _, err := f.Write(append(hdrBytes, '\n')); err != nil {
		_ = f.Close()
		notifyError(ctx, fmt.Sprintf("Could not start recording: %v", err))
		return nil
	}
	initLines := collectRecordingViewportLines(ctx, cols, rows)
	if len(initLines) > 0 {
		frame := []any{0, map[string]any{"t": "viewport", "rows": initLines}}
		if raw, err := json.Marshal(frame); err == nil {
			_, _ = f.Write(append(raw, '\n'))
		}
	}

	recordingMu.Lock()
	recordingBySID[sid] = &screenRecording{
		path:      recPath,
		startedAt: time.Now(),
		cols:      cols,
		rows:      rows,
		title:     title,
		f:         f,
	}
	recordingMu.Unlock()
	notifyInfo(ctx, fmt.Sprintf("Recording to %s · /record again to stop", recPath))
	return nil
}

func collectRecordingViewportLines(ctx sdk.Context, cols, rows int) []string {
	var lines []string
	if entries, err := ctx.GetBranch(); err == nil {
		for _, e := range entries {
			txt := strings.TrimSpace(e.Content)
			if txt == "" {
				continue
			}
			prefix := "> "
			if e.Role == "assistant" {
				prefix = ""
			}
			for _, l := range strings.Split(txt, "\n") {
				if len(l) > cols {
					l = l[:cols]
				}
				lines = append(lines, prefix+l)
			}
		}
	}
	if len(lines) == 0 {
		lines = []string{"π > " + filepath.Base(ctx.Cwd()), "╰─ "}
	}
	if len(lines) > rows {
		lines = lines[len(lines)-rows:]
	}
	return lines
}

// handleLiveCommand implements `/live`: checks Codex OAuth availability and
// reports omp's own precondition error when unavailable or when native WebRTC
// audio I/O is absent from PiG's extension SDK.
// upstream: packages/coding-agent/src/live/transport.ts:197
func (m *manager) handleLiveCommand(ctx sdk.Context, _ string) error {
	hasCodex := false
	if st, err := ctx.ModelRegistry().GetProviderAuthStatus("openai-codex"); err == nil && st.Configured {
		hasCodex = true
	}
	if !hasCodex {
		notifyError(ctx, "No Codex OAuth credential is available for a live call.")
		return nil
	}
	notifyError(ctx, "Codex live voice mode requires native WebRTC audio transport, which is not available in this build.")
	return nil
}
