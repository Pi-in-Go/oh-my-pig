package modes

import (
	"context"
	"encoding/json"
	"fmt"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/autolearn"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/dirs"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ompsession"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/skillshare"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/surface"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts (pin, unpin, retry, fresh, dirs, add-dir, remove-dir, move)
// upstream: packages/coding-agent/src/session/session-pins.ts
// upstream: packages/coding-agent/src/slash-commands/builtin-session.ts (hub, subagents, mcp, git)
// upstream: packages/coding-agent/src/slash-commands/builtin-skills.ts (skills)

// ── Session Pinning (/pin, /unpin) ───────────────────────────────────────────

func sessionPinsDir(ctx sdk.Context) string {
	if AgentDirForContext != nil {
		if dir := strings.TrimSpace(AgentDirForContext(ctx)); dir != "" {
			return dir
		}
	}
	if dir := strings.TrimSpace(ompsession.AgentDir()); dir != "" {
		return dir
	}
	if ch, err := ctx.ConfigHome(); err == nil && strings.TrimSpace(ch) != "" {
		return strings.TrimSpace(ch)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".pig", "agent")
	}
	return ""
}

func resolvePinTarget(ctx sdk.Context, args, verb string) (string, string) {
	target := strings.TrimSpace(args)
	if target != "" {
		return target, ""
	}
	sid := strictSessionID(ctx)
	if sid == "" {
		return "", fmt.Sprintf("No active session to %s.", verb)
	}
	return sid, ""
}

// handlePinCommand implements `/pin [session id]`.
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts:453-467
func (m *manager) handlePinCommand(ctx sdk.Context, args string) error {
	target, errMsg := resolvePinTarget(ctx, args, "pin")
	if errMsg != "" {
		notifyWarn(ctx, errMsg)
		return nil
	}
	pinned, err := ompsession.TogglePin(sessionPinsDir(ctx), target)
	if err != nil {
		notifyError(ctx, fmt.Sprintf("Failed to update session pin: %v", err))
		return nil
	}
	if pinned {
		notifyInfo(ctx, "Session pinned to the top of the resume list.")
	} else {
		notifyInfo(ctx, "Session unpinned.")
	}
	return nil
}

// handleUnpinCommand implements `/unpin [session id]`.
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts:469-482
func (m *manager) handleUnpinCommand(ctx sdk.Context, args string) error {
	target, errMsg := resolvePinTarget(ctx, args, "unpin")
	if errMsg != "" {
		notifyWarn(ctx, errMsg)
		return nil
	}
	wasPinned, err := ompsession.RemovePin(sessionPinsDir(ctx), target)
	if err != nil {
		notifyError(ctx, fmt.Sprintf("Failed to update session pin: %v", err))
		return nil
	}
	if wasPinned {
		notifyInfo(ctx, "Session unpinned.")
	} else {
		notifyInfo(ctx, "Session is not pinned.")
	}
	return nil
}

// ── /retry ───────────────────────────────────────────────────────────────────

// handleRetryCommand implements `/retry` (and `f5` / `alt+r`).
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts:515-533
// upstream: packages/coding-agent/src/session/turn-recovery.ts:2134-2161
func (m *manager) handleRetryCommand(ctx sdk.Context, _ string) error {
	if idle, err := ctx.IsIdle(); err == nil && !idle {
		notifyWarn(ctx, "Wait for the current response to finish or abort it before retrying.")
		return nil
	}
	branch, err := activeBranchEntries(ctx)
	if err != nil || len(branch) == 0 {
		notifyInfo(ctx, "Nothing to retry")
		return nil
	}

	// Find the last user message on the active branch and check whether the
	// trailing turn failed/aborted or never received an assistant reply.
	lastUserIdx := -1
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Type == "message" && branch[i].Role == "user" && strings.TrimSpace(branch[i].Content) != "" {
			lastUserIdx = i
			break
		}
	}
	if lastUserIdx < 0 {
		notifyInfo(ctx, "Nothing to retry")
		return nil
	}

	retryPrompt := branch[lastUserIdx].Content
	// Check if there is a trailing assistant message after the last user message.
	// Retry is valid when there is no assistant reply yet, or the last assistant
	// reply has an error/aborted stop reason or empty content.
	canRetry := true
	var lastAssistant *sdk.BranchEntry
	for i := len(branch) - 1; i > lastUserIdx; i-- {
		if branch[i].Type == "message" && branch[i].Role == "assistant" {
			lastAssistant = &branch[i]
			break
		}
	}
	if lastAssistant != nil {
		hasContent := strings.TrimSpace(lastAssistant.Content) != "" || len(lastAssistant.ToolCalls) > 0
		if hasContent && !lastAssistant.IsError {
			canRetry = false
		}
	}
	if !canRetry {
		notifyInfo(ctx, "Nothing to retry")
		return nil
	}

	// Navigate back to the entry right before the failed user message (when possible)
	// so the retried turn replaces the failed tail cleanly, then re-send the prompt.
	if lastUserIdx > 0 && branch[lastUserIdx-1].ID != "" {
		_, _ = ctx.NavigateTree(branch[lastUserIdx-1].ID, map[string]any{"summarize": false})
	}
	notifyInfo(ctx, "Retrying the last failed turn.")
	return ctx.SendUserMessage(retryPrompt, "")
}

// ── /fresh ───────────────────────────────────────────────────────────────────

// handleFreshCommand implements `/fresh`.
// Prunes extension-tracked provider state (forced tool choice, transient
// pre-turn caches) without altering the local transcript.
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts:347-357
// upstream: packages/coding-agent/src/modes/controllers/command-controller.ts:1177-1186
func (m *manager) handleFreshCommand(ctx sdk.Context, _ string) error {
	if idle, err := ctx.IsIdle(); err == nil && !idle {
		notifyWarn(ctx, "Wait for the current response to finish or abort it before refreshing provider state.")
		return nil
	}
	pruned := 0
	if sid := strictSessionID(ctx); sid != "" {
		if ClearForcedToolChoice != nil {
			ClearForcedToolChoice(sid)
		}
		m.mu.Lock()
		if st := m.sessions[sid]; st != nil {
			if st.forcedTool != "" {
				st.forcedTool = ""
				pruned++
			}
		}
		m.mu.Unlock()
	}
	noun := "provider states"
	if pruned == 1 {
		noun = "provider state"
	}
	notifyInfo(ctx, fmt.Sprintf("Fresh provider session started (%d %s pruned).", pruned, noun))
	return nil
}

// ── /hub and /subagents ──────────────────────────────────────────────────────

// handleHubCommand implements `/hub` and its alias `/subagents`, plus `alt+a` / `ctrl+s`.
// Opens the native Agent Hub overlay when available; otherwise displays an
// interactive TUI selector or textual summary of live and finished subagents.
// upstream: packages/coding-agent/src/slash-commands/builtin-session.ts:628-636
func (m *manager) handleHubCommand(ctx sdk.Context, _ string) error {
	if surface.OpenAgentHub() {
		return nil
	}
	snap := surface.GetAgentHubSnapshot()
	if ctx.HasUI() {
		ov := newAgentHubOverlay(ctx.UITheme(), snap)
		ov.heightFn = overlayHeight(ctx)
		_, err := showFullscreenOverlay(ctx, "Agent Hub", ov)
		return err
	}
	if len(snap.Agents) == 0 {
		notifyInfo(ctx, "No subagents in this session.")
		return nil
	}
	if !ctx.HasUI() {
		var b strings.Builder
		fmt.Fprintf(&b, "Agent Hub (%d running, %d total):\n", snap.RunningCount, len(snap.Agents))
		for _, ag := range snap.Agents {
			name := ag.DisplayName
			if name == "" {
				name = ag.ID
			}
			fmt.Fprintf(&b, "  [%s] %s (%s) — %s\n", ag.Status, name, ag.AgentType, ag.Model)
		}
		notifyInfo(ctx, strings.TrimRight(b.String(), "\n"))
		return nil
	}

	options := make([]string, 0, len(snap.Agents))
	for _, ag := range snap.Agents {
		name := ag.DisplayName
		if name == "" {
			name = ag.ID
		}
		task := strings.TrimSpace(ag.Task)
		if len(task) > 60 {
			task = task[:57] + "..."
		}
		line := fmt.Sprintf("[%s] %s (%s)", ag.Status, name, ag.Model)
		if task != "" {
			line += " — " + task
		}
		options = append(options, line)
	}
	pickedVal, ok, err := ctx.Select(fmt.Sprintf("Agent Hub (%d running / %d total)", snap.RunningCount, len(snap.Agents)), options)
	if err != nil || !ok {
		return err
	}
	pickedStr, _ := pickedVal.(string)
	idx := slices.Index(options, pickedStr)
	if idx < 0 || idx >= len(snap.Agents) {
		return nil
	}
	ag := snap.Agents[idx]
	handlers := surface.GetAgentHubHandlers()

	actions := []string{"View transcript"}
	if ag.Status == "running" && handlers.Kill != nil {
		actions = append(actions, "Abort agent")
	}
	if ag.CanRevive && handlers.Revive != nil {
		actions = append(actions, "Revive agent")
	}
	if handlers.SendMessage != nil && ag.Status != "aborted" {
		actions = append(actions, "Send message")
	}
	actVal, ok, err := ctx.Select(ag.DisplayName, actions)
	if err != nil || !ok {
		return err
	}
	act, _ := actVal.(string)
	switch act {
	case "View transcript":
		if handlers.LoadTranscript == nil {
			notifyInfo(ctx, fmt.Sprintf("Transcript unavailable for %s.", ag.ID))
			return nil
		}
		entries := handlers.LoadTranscript(ag.ID)
		if len(entries) == 0 {
			notifyInfo(ctx, fmt.Sprintf("No transcript entries for %s.", ag.ID))
			return nil
		}
		var tb strings.Builder
		for _, e := range entries {
			if strings.TrimSpace(e.Text) != "" {
				fmt.Fprintf(&tb, "[%s] %s\n\n", e.Role, strings.TrimSpace(e.Text))
			} else if e.ToolName != "" {
				fmt.Fprintf(&tb, "[tool:%s] %s\n\n", e.ToolName, strings.TrimSpace(e.ToolArgs))
			}
		}
		notifyInfo(ctx, strings.TrimSpace(tb.String()))
	case "Abort agent":
		msg, err := handlers.Kill(ag.ID)
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Failed to abort %s: %v", ag.ID, err))
		} else if msg != "" {
			notifyInfo(ctx, msg)
		} else {
			notifyInfo(ctx, fmt.Sprintf("Aborted %s.", ag.ID))
		}
	case "Revive agent":
		msg, err := handlers.Revive(ag.ID)
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Failed to revive %s: %v", ag.ID, err))
		} else if msg != "" {
			notifyInfo(ctx, msg)
		} else {
			notifyInfo(ctx, fmt.Sprintf("Revived %s.", ag.ID))
		}
	case "Send message":
		bodyVal, ok, err := ctx.Input(fmt.Sprintf("Message to %s", ag.DisplayName), "Enter steering message...")
		if err != nil || !ok {
			return err
		}
		body, _ := bodyVal.(string)
		body = strings.TrimSpace(body)
		if body == "" {
			return nil
		}
		if err := handlers.SendMessage(ag.ID, body); err != nil {
			notifyError(ctx, fmt.Sprintf("Failed to send message to %s: %v", ag.ID, err))
		} else {
			notifyInfo(ctx, fmt.Sprintf("Sent message to %s.", ag.DisplayName))
		}
	}
	return nil
}

// ── Workspace directories (/dirs, /add-dir, /remove-dir, /move, /cd) ─────────

func (m *manager) workspaceDirsLocked(ctx sdk.Context, sid string) []string {
	cwd := dirs.StandardizeMacOSPath(ctx.Cwd())
	st := m.stateLocked(sid)
	out := make([]string, 0, 1+len(st.extraDirs))
	out = append(out, cwd+" (working directory)")
	out = append(out, st.extraDirs...)
	return out
}

func formatWorkspaceDirs(lines []string, prefix string) string {
	var b strings.Builder
	if prefix != "" {
		b.WriteString(prefix)
		b.WriteByte('\n')
	}
	b.WriteString("Workspace directories:")
	for _, l := range lines {
		b.WriteString("\n  ")
		b.WriteString(l)
	}
	return b.String()
}

func resolveDirArg(raw, baseCwd string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "~/") || p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				p = home
			} else {
				p = filepath.Join(home, p[2:])
			}
		}
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(baseCwd, p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return dirs.StandardizeMacOSPath(p)
}

// handleDirsCommand implements `/dirs`.
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts:677-687
func (m *manager) handleDirsCommand(ctx sdk.Context, _ string) error {
	sid := strictSessionID(ctx)
	m.mu.Lock()
	lines := m.workspaceDirsLocked(ctx, sid)
	m.mu.Unlock()
	if ctx.HasUI() && ctx.Mode() == "tui" {
		showInlineReportWidget(ctx, "Workspace Directories", lines)
		return nil
	}
	notifyInfo(ctx, formatWorkspaceDirs(lines, ""))
	return nil
}

// shellPathArg reads a path as pasted from a shell or Finder's "Copy as
// Pathname": one pair of enclosing quotes goes, and outside Windows (where `\`
// separates) every backslash escape (`Mobile\ Documents`) is the character it
// escapes.
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts shellPathArg (v19.8.8)
func shellPathArg(arg string, windows bool) string {
	trimmed := strings.TrimSpace(arg)
	if len(trimmed) > 1 {
		if q := trimmed[0]; (q == '"' || q == '\'') && trimmed[len(trimmed)-1] == q {
			return trimmed[1 : len(trimmed)-1]
		}
	}
	if windows || !strings.Contains(trimmed, `\`) {
		return trimmed
	}
	var b strings.Builder
	runes := []rune(trimmed)
	for i := 0; i < len(runes); i++ {
		if runes[i] == '\\' && i+1 < len(runes) && runes[i+1] != '\n' {
			i++
		}
		b.WriteRune(runes[i])
	}
	return b.String()
}

// handleAddDirCommand implements `/add-dir <path>`.
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts:131-161,659-666
func (m *manager) handleAddDirCommand(ctx sdk.Context, args string) error {
	if idle, err := ctx.IsIdle(); err == nil && !idle {
		notifyWarn(ctx, "Cannot add a directory while streaming.")
		return nil
	}
	sid := strictSessionID(ctx)
	if strings.TrimSpace(args) == "" {
		m.mu.Lock()
		lines := m.workspaceDirsLocked(ctx, sid)
		m.mu.Unlock()
		notifyWarn(ctx, formatWorkspaceDirs(lines, "Usage: /add-dir <path>"))
		return nil
	}
	target := resolveDirArg(shellPathArg(args, runtime.GOOS == "windows"), ctx.Cwd())
	info, err := os.Stat(target)
	if err != nil {
		notifyError(ctx, fmt.Sprintf("Directory does not exist: %s", target))
		return nil
	}
	if !info.IsDir() {
		notifyError(ctx, fmt.Sprintf("Not a directory: %s", target))
		return nil
	}
	cwd := dirs.StandardizeMacOSPath(ctx.Cwd())
	m.mu.Lock()
	st := m.stateLocked(sid)
	if target == cwd || slices.Contains(st.extraDirs, target) {
		m.mu.Unlock()
		notifyInfo(ctx, fmt.Sprintf("Already in the workspace: %s", target))
		return nil
	}
	st.extraDirs = append(st.extraDirs, target)
	lines := m.workspaceDirsLocked(ctx, sid)
	m.mu.Unlock()
	notifyInfo(ctx, formatWorkspaceDirs(lines, fmt.Sprintf("Added %s.", target)))
	return nil
}

// handleRemoveDirCommand implements `/remove-dir <path>`.
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts:131-161,668-675
func (m *manager) handleRemoveDirCommand(ctx sdk.Context, args string) error {
	if idle, err := ctx.IsIdle(); err == nil && !idle {
		notifyWarn(ctx, "Cannot remove a directory while streaming.")
		return nil
	}
	if strings.TrimSpace(args) == "" {
		notifyWarn(ctx, "Usage: /remove-dir <path>")
		return nil
	}
	target := resolveDirArg(args, ctx.Cwd())
	cwd := dirs.StandardizeMacOSPath(ctx.Cwd())
	if target == cwd {
		notifyWarn(ctx, "Cannot remove the working directory; use /move to change it.")
		return nil
	}
	sid := strictSessionID(ctx)
	m.mu.Lock()
	st := m.stateLocked(sid)
	idx := slices.Index(st.extraDirs, target)
	if idx < 0 {
		m.mu.Unlock()
		notifyInfo(ctx, fmt.Sprintf("Not a workspace directory: %s", target))
		return nil
	}
	st.extraDirs = append(st.extraDirs[:idx], st.extraDirs[idx+1:]...)
	lines := m.workspaceDirsLocked(ctx, sid)
	m.mu.Unlock()
	notifyInfo(ctx, formatWorkspaceDirs(lines, fmt.Sprintf("Removed %s.", target)))
	return nil
}

// handleMoveCommand implements `/move [<path>]` (alias `/cd`).
// Note: PiG's extension SDK does not expose a host `SetCwd` / `moveSession` RPC;
// we validate the target directory and report clearly when the host cannot move
// the session working directory in place.
// upstream: packages/coding-agent/src/slash-commands/builtin-lifecycle.ts:590-617
func (m *manager) handleMoveCommand(ctx sdk.Context, args string) error {
	raw := strings.TrimSpace(args)
	if raw == "" {
		if ctx.HasUI() {
			val, ok, err := ctx.Input("Move session to directory", ctx.Cwd())
			if err != nil || !ok {
				return err
			}
			raw, _ = val.(string)
			raw = strings.TrimSpace(raw)
		}
		if raw == "" {
			notifyWarn(ctx, "Usage: /move <path>")
			return nil
		}
	}
	target := resolveDirArg(raw, ctx.Cwd())
	info, err := os.Stat(target)
	if err != nil {
		if os.IsNotExist(err) && ctx.HasUI() {
			confirmed, cerr := ctx.Confirm("Create directory?", fmt.Sprintf("Directory does not exist: %s\nCreate it?", target))
			if cerr != nil {
				return cerr
			}
			if b, ok := confirmed.(bool); ok && b {
				if mkErr := os.MkdirAll(target, 0o755); mkErr != nil {
					notifyError(ctx, fmt.Sprintf("Failed to create directory: %v", mkErr))
					return nil
				}
				info, err = os.Stat(target)
			}
		}
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Directory does not exist: %s", target))
			return nil
		}
	}
	if !info.IsDir() {
		notifyError(ctx, fmt.Sprintf("Not a directory: %s", target))
		return nil
	}
	notifyWarn(ctx, fmt.Sprintf("Cannot move session working directory to %s in place (host SetCwd API unavailable); start a new session in that directory.", target))
	return nil
}

// ── /skills ──────────────────────────────────────────────────────────────────

const skillsUsage = `Skill registry (skills.omp.sh) commands:
  /skills search <query>                        Search the registry
  /skills install <@scope/name[@range]>… [-g]   Install into this project (-g: user-global)
  /skills installed                             List installed registry skills
  /skills update [@scope/name…] [-g]            Update within the ranges in skills.json

Learned (auto-learn managed) skills:
  /skills learned                               Review learned skills and their provenance
  /skills forget <name>                         Delete a learned skill`

func parseSkillTargets(rest string) (names []string, global bool, errMsg string) {
	for _, token := range strings.Fields(rest) {
		if token == "--global" || token == "-g" {
			global = true
		} else if strings.HasPrefix(token, "-") {
			return nil, false, fmt.Sprintf("Unknown option: %s\n\n%s", token, skillsUsage)
		} else {
			names = append(names, token)
		}
	}
	return names, global, ""
}

func resolveSkillAgentDir(ctx sdk.Context) string {
	if AgentDirForContext != nil {
		if dir := strings.TrimSpace(AgentDirForContext(ctx)); dir != "" {
			return dir
		}
	}
	if ch, err := ctx.ConfigHome(); err == nil && strings.TrimSpace(ch) != "" {
		return filepath.Join(strings.TrimSpace(ch), "agent")
	}
	return autolearn.DefaultAgentDir()
}

func resolveSkillRegistryURL(ctx sdk.Context) string {
	if skillRegistryBaseURL != skillshare.DefaultSkillsURL {
		return skillRegistryBaseURL
	}
	if configured := strings.TrimSpace(readModeSettingString(ctx, "skills.registryUrl")); configured != "" {
		return configured
	}
	return skillRegistryBaseURL
}

func skillInstallHooks(ctx sdk.Context) skillshare.InstallHooks {
	return skillshare.InstallHooks{
		Warn: func(message string) {
			notifyWarn(ctx, message)
		},
		ConfirmScripts: func(req skillshare.ScriptApprovalRequest) (bool, error) {
			confirmed, err := ctx.Confirm("Install skill with scripts?", skillshare.FormatScriptApproval(req))
			if err != nil {
				return false, err
			}
			b, ok := confirmed.(bool)
			return ok && b, nil
		},
	}
}

func reportSkillChanges(ctx sdk.Context, changes []skillshare.SkillChange) {
	if len(changes) == 0 {
		notifyInfo(ctx, "Registry skills are already up to date.")
		return
	}
	ctx.RefreshTools()
	notifyInfo(ctx, skillshare.FormatSkillChanges(changes))
}

// handleSkillsCommand implements `/skills [search|install|installed|update|learned|forget]`.
// upstream: packages/coding-agent/src/slash-commands/builtin-skills.ts:116-195
func (m *manager) handleSkillsCommand(ctx sdk.Context, args string) error {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		notifyInfo(ctx, skillsUsage)
		return nil
	}
	verb := strings.ToLower(trimmed)
	rest := ""
	if idx := strings.IndexAny(trimmed, " \t\n\r\v\f"); idx >= 0 {
		verb = strings.ToLower(trimmed[:idx])
		rest = strings.TrimSpace(trimmed[idx+1:])
	}
	agentDir := resolveSkillAgentDir(ctx)

	switch verb {
	case "search":
		if rest == "" {
			notifyError(ctx, "Usage: /skills search <query>")
			return nil
		}
		client, err := skillshare.NewClient(skillshare.ClientOptions{RegistryURL: resolveSkillRegistryURL(ctx)})
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Skills: %v", err))
			return nil
		}
		resp, err := client.Search(context.Background(), rest, skillshare.SearchOptions{})
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Skills: %v", err))
			return nil
		}
		notifyInfo(ctx, skillshare.FormatSkillSearch(resp))
		return nil

	case "install":
		names, global, errMsg := parseSkillTargets(rest)
		if errMsg != "" {
			notifyError(ctx, errMsg)
			return nil
		}
		if len(names) == 0 {
			notifyError(ctx, "Usage: /skills install <@scope/name[@range]>… [--global]")
			return nil
		}
		client, err := skillshare.NewClient(skillshare.ClientOptions{RegistryURL: resolveSkillRegistryURL(ctx)})
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Skills: %v", err))
			return nil
		}
		notifyInfo(ctx, fmt.Sprintf("Installing %s…", strings.Join(names, ", ")))
		changes, err := skillshare.InstallSkillPackages(context.Background(), client, skillshare.InstallOptions{
			Specs:    names,
			Global:   global,
			Yes:      false,
			Cwd:      ctx.Cwd(),
			AgentDir: agentDir,
		}, skillInstallHooks(ctx))
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Skills: %v", err))
			return nil
		}
		reportSkillChanges(ctx, changes)
		return nil

	case "installed":
		installed, err := skillshare.ListInstalledSkills(ctx.Cwd(), agentDir)
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Skills: %v", err))
			return nil
		}
		notifyInfo(ctx, skillshare.FormatInstalledSkills(installed))
		return nil

	case "update":
		names, global, errMsg := parseSkillTargets(rest)
		if errMsg != "" {
			notifyError(ctx, errMsg)
			return nil
		}
		client, err := skillshare.NewClient(skillshare.ClientOptions{RegistryURL: resolveSkillRegistryURL(ctx)})
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Skills: %v", err))
			return nil
		}
		notifyInfo(ctx, "Checking the registry for updates…")
		changes, err := skillshare.UpdateSkillPackages(context.Background(), client, skillshare.UpdateOptions{
			Names:    names,
			Global:   global,
			Cwd:      ctx.Cwd(),
			AgentDir: agentDir,
		}, skillInstallHooks(ctx))
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Skills: %v", err))
			return nil
		}
		reportSkillChanges(ctx, changes)
		return nil

	case "learned":
		entries, err := skillshare.ListManagedSkills(agentDir)
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Skills: %v", err))
			return nil
		}
		notifyInfo(ctx, skillshare.FormatManagedSkills(agentDir, entries))
		return nil

	case "forget":
		if rest == "" || strings.ContainsAny(rest, " \t\n\r\v\f") {
			notifyError(ctx, "Usage: /skills forget <name>")
			return nil
		}
		if err := autolearn.DeleteManagedSkill(rest, agentDir); err != nil {
			notifyError(ctx, fmt.Sprintf("Skills: %v", err))
			return nil
		}
		ctx.RefreshTools()
		notifyInfo(ctx, fmt.Sprintf("Forgot learned skill %q.", rest))
		return nil

	case "help":
		notifyInfo(ctx, skillsUsage)
		return nil

	default:
		notifyError(ctx, fmt.Sprintf("Unknown /skills subcommand: %s\n\n%s", verb, skillsUsage))
		return nil
	}
}

// ── /mcp ─────────────────────────────────────────────────────────────────────

const mcpUsage = `Usage: /mcp <subcommand> [args]
  /mcp list                                      List all configured MCP servers
  /mcp add <name> [--scope project|user] [--url <url>] [-- <command...>]
  /mcp remove <name> [--scope project|user]      Remove an MCP server
  /mcp test <name>                               Test connection to a server
  /mcp enable <name>                             Enable an MCP server
  /mcp disable <name>                            Disable an MCP server
  /mcp reconnect <name>                          Reconnect to a specific MCP server
  /mcp reload                                    Force reload MCP runtime tools
  /mcp resources                                 List available resources from connected servers
  /mcp prompts                                   List available prompts from connected servers
  /mcp help                                      Show help message`

type mcpConfigFile struct {
	MCPServers map[string]map[string]any `json:"mcpServers"`
}

func mcpConfigPaths(ctx sdk.Context) (projectPath, userPath string) {
	projectPath = filepath.Join(ctx.Cwd(), ".mcp.json")
	agentDir := ""
	if AgentDirForContext != nil {
		agentDir = strings.TrimSpace(AgentDirForContext(ctx))
	}
	if agentDir == "" {
		if ch, err := ctx.ConfigHome(); err == nil {
			agentDir = strings.TrimSpace(ch)
		}
	}
	if agentDir != "" {
		userPath = filepath.Join(agentDir, "mcp.json")
	}
	return projectPath, userPath
}

func readMCPConfig(path string) mcpConfigFile {
	cfg := mcpConfigFile{MCPServers: map[string]map[string]any{}}
	if path == "" {
		return cfg
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(data, &cfg)
	if cfg.MCPServers == nil {
		cfg.MCPServers = map[string]map[string]any{}
	}
	return cfg
}

// handleMCPCommand implements `/mcp <subcommand>`.
// upstream: packages/coding-agent/src/slash-commands/builtin-session.ts:716-740
func (m *manager) handleMCPCommand(ctx sdk.Context, args string) error {
	trimmed := strings.TrimSpace(args)
	fields := strings.Fields(trimmed)
	verb := ""
	rest := ""
	if len(fields) > 0 {
		verb = strings.ToLower(fields[0])
		rest = strings.TrimSpace(strings.TrimPrefix(trimmed, fields[0]))
	}
	if verb == "" || verb == "help" || verb == "-h" || verb == "--help" {
		if ctx.HasUI() {
			_, err := showInlineSheet(ctx, "MCP Server Management", newMCPHelpOverlay(ctx.UITheme()))
			return err
		}
		notifyInfo(ctx, mcpUsage)
		return nil
	}
	projPath, userPath := mcpConfigPaths(ctx)

	switch verb {
	case "list":
		proj := readMCPConfig(projPath)
		user := readMCPConfig(userPath)
		var lines []string
		for name, srv := range proj.MCPServers {
			status := "enabled"
			if dis, _ := srv["disabled"].(bool); dis {
				status = "disabled"
			}
			lines = append(lines, fmt.Sprintf("  %s (project, %s)", name, status))
		}
		for name, srv := range user.MCPServers {
			status := "enabled"
			if dis, _ := srv["disabled"].(bool); dis {
				status = "disabled"
			}
			lines = append(lines, fmt.Sprintf("  %s (user, %s)", name, status))
		}
		slices.Sort(lines)
		if len(lines) == 0 {
			notifyInfo(ctx, "No MCP servers configured. Use `/mcp add <name> --url <url>` or `/mcp add <name> -- <command...>` to add one.")
		} else {
			notifyInfo(ctx, "Configured MCP servers:\n"+strings.Join(lines, "\n"))
		}
		return nil

	case "add":
		if rest == "" {
			notifyError(ctx, "Usage: /mcp add <name> [--scope project|user] [--url <url>] [-- <command...>]")
			return nil
		}
		name, scope, urlStr, cmdArgs, parseErr := parseMCPAddArgs(rest)
		if parseErr != "" {
			notifyError(ctx, parseErr)
			return nil
		}
		targetPath := projPath
		if scope == "user" && userPath != "" {
			targetPath = userPath
		}
		cfg := readMCPConfig(targetPath)
		entry := map[string]any{}
		if urlStr != "" {
			entry["url"] = urlStr
		} else if len(cmdArgs) > 0 {
			entry["command"] = cmdArgs[0]
			if len(cmdArgs) > 1 {
				entry["args"] = cmdArgs[1:]
			}
		}
		cfg.MCPServers[name] = entry
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Failed to encode MCP config: %v", err))
			return nil
		}
		if err := atomicWriteFile(targetPath, append(data, '\n'), 0o600); err != nil {
			notifyError(ctx, fmt.Sprintf("Failed to write MCP config: %v", err))
			return nil
		}
		notifyInfo(ctx, fmt.Sprintf("Added MCP server %q (%s).", name, scope))
		return nil

	case "remove", "rm":
		subFields := strings.Fields(rest)
		if len(subFields) == 0 {
			notifyError(ctx, "Usage: /mcp remove <name> [--scope project|user]")
			return nil
		}
		name := subFields[0]
		scope := ""
		for i := 1; i+1 < len(subFields); i++ {
			if subFields[i] == "--scope" {
				scope = strings.ToLower(subFields[i+1])
			}
		}
		removed := false
		for _, target := range []struct {
			scope string
			path  string
		}{
			{"project", projPath},
			{"user", userPath},
		} {
			if scope != "" && scope != target.scope {
				continue
			}
			cfg := readMCPConfig(target.path)
			if _, ok := cfg.MCPServers[name]; ok {
				delete(cfg.MCPServers, name)
				data, _ := json.MarshalIndent(cfg, "", "  ")
				if err := atomicWriteFile(target.path, append(data, '\n'), 0o600); err != nil {
					notifyError(ctx, fmt.Sprintf("Failed to update MCP config: %v", err))
					return nil
				}
				removed = true
				notifyInfo(ctx, fmt.Sprintf("Removed MCP server %q (%s).", name, target.scope))
				break
			}
		}
		if !removed {
			notifyWarn(ctx, fmt.Sprintf("MCP server %q not found.", name))
		}
		return nil

	case "enable", "disable":
		name := strings.TrimSpace(rest)
		if name == "" {
			notifyError(ctx, fmt.Sprintf("Usage: /mcp %s <name>", verb))
			return nil
		}
		disabled := verb == "disable"
		updated := false
		for _, target := range []string{projPath, userPath} {
			cfg := readMCPConfig(target)
			if srv, ok := cfg.MCPServers[name]; ok {
				if disabled {
					srv["disabled"] = true
				} else {
					delete(srv, "disabled")
				}
				data, _ := json.MarshalIndent(cfg, "", "  ")
				if err := atomicWriteFile(target, append(data, '\n'), 0o600); err != nil {
					notifyError(ctx, fmt.Sprintf("Failed to update MCP config: %v", err))
					return nil
				}
				updated = true
				break
			}
		}
		if !updated {
			notifyWarn(ctx, fmt.Sprintf("MCP server %q not found.", name))
			return nil
		}
		if disabled {
			notifyInfo(ctx, fmt.Sprintf("Disabled MCP server %q.", name))
		} else {
			notifyInfo(ctx, fmt.Sprintf("Enabled MCP server %q.", name))
		}
		return nil

	case "reload":
		ctx.RefreshTools()
		notifyInfo(ctx, "Reloaded MCP tools.")
		return nil

	default:
		notifyInfo(ctx, mcpUsage)
		return nil
	}
}

func parseMCPAddArgs(rest string) (name, scope, urlStr string, cmdArgs []string, errMsg string) {
	scope = "project"
	beforeDash, afterDash, hasDash := strings.Cut(rest, " -- ")
	if hasDash {
		cmdArgs = strings.Fields(afterDash)
	}
	parts := strings.Fields(beforeDash)
	if len(parts) == 0 {
		return "", "", "", nil, "Usage: /mcp add <name> [--scope project|user] [--url <url>] [-- <command...>]"
	}
	name = parts[0]
	for i := 1; i < len(parts); i++ {
		switch parts[i] {
		case "--scope":
			if i+1 >= len(parts) {
				return "", "", "", nil, "Missing value for --scope (expected project or user)"
			}
			i++
			scope = strings.ToLower(parts[i])
			if scope != "project" && scope != "user" {
				return "", "", "", nil, fmt.Sprintf("Invalid --scope %q (expected project or user)", scope)
			}
		case "--url":
			if i+1 >= len(parts) {
				return "", "", "", nil, "Missing value for --url"
			}
			i++
			urlStr = parts[i]
		}
	}
	if urlStr == "" && len(cmdArgs) == 0 {
		return "", "", "", nil, "Specify either --url <url> or -- <command...>"
	}
	return name, scope, urlStr, cmdArgs, ""
}

// ── /git ─────────────────────────────────────────────────────────────────────

// handleGitCommand implements `/git [revision]`.
// Shows git status and diff summary for the working tree or given revision.
// upstream: packages/coding-agent/src/slash-commands/builtin-session.ts:612-618
func (m *manager) handleGitCommand(ctx sdk.Context, args string) error {
	rev := strings.TrimSpace(args)
	if rev == "" && ctx.HasUI() {
		return m.showGitOverlay(ctx)
	}
	var cmdArgs []string
	if rev != "" {
		cmdArgs = []string{"show", "--stat", rev}
	} else {
		cmdArgs = []string{"status", "--short", "--branch"}
	}
	res, err := ctx.Exec("git", cmdArgs)
	if err != nil {
		notifyError(ctx, fmt.Sprintf("git failed: %v", err))
		return nil
	}
	out := strings.TrimSpace(res.Stdout)
	if res.ExitCode != 0 {
		errOut := strings.TrimSpace(res.Stderr)
		if errOut == "" {
			errOut = out
		}
		notifyError(ctx, fmt.Sprintf("git exited %d: %s", res.ExitCode, errOut))
		return nil
	}
	if out == "" {
		notifyInfo(ctx, "Working tree clean.")
		return nil
	}
	notifyInfo(ctx, out)
	return nil
}

// ── History search (Ctrl+R) & Copy picker (/copy) ───────────────────────────

// handleHistorySearchShortcut implements `app.history.search` (Ctrl+R).
// Collects unique user prompts from the active branch (most recent first) and
// lets the user pick one to insert into the composer editor.
// upstream: packages/coding-agent/src/ui/overlays/pickers/history-search.tsx:23-174
func (m *manager) handleHistorySearchShortcut(ctx sdk.Context) error {
	if !ctx.HasUI() {
		return nil
	}
	branch, err := activeBranchEntries(ctx)
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var prompts []string
	var labels []string
	for i := len(branch) - 1; i >= 0; i-- {
		e := branch[i]
		if e.Type != "message" || e.Role != "user" {
			continue
		}
		p := strings.TrimSpace(e.Content)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		prompts = append(prompts, p)
		firstLine := p
		if nl := strings.IndexByte(firstLine, '\n'); nl >= 0 {
			firstLine = firstLine[:nl]
		}
		firstLine = strings.Join(strings.Fields(firstLine), " ")
		if len(firstLine) > 100 {
			firstLine = firstLine[:97] + "..."
		}
		labels = append(labels, firstLine)
		if len(prompts) >= 100 {
			break
		}
	}
	if len(prompts) == 0 {
		notifyInfo(ctx, "No history yet")
		return nil
	}
	pickedVal, ok, err := ctx.Select("History (select prompt to insert)", labels)
	if err != nil || !ok {
		return err
	}
	pickedStr, _ := pickedVal.(string)
	idx := slices.Index(labels, pickedStr)
	if idx >= 0 && idx < len(prompts) {
		ctx.SetEditorText(prompts[idx])
	}
	return nil
}

// CopyCandidate represents a selectable item extracted from conversation turns
// for the interactive `/copy` picker.
// upstream: packages/coding-agent/src/ui/overlays/pickers/copy-selector.tsx:83-173
type CopyCandidate struct {
	Label   string
	Content string
}

// ExtractCopyCandidates extracts selectable copy targets (whole assistant turns,
// fenced code blocks, blockquotes, commands, tool outputs, and unique links) in
// most-recent-first order.
func ExtractCopyCandidates(branch []sdk.BranchEntry) []CopyCandidate {
	var out []CopyCandidate
	seenLinks := map[string]bool{}
	for i := len(branch) - 1; i >= 0; i-- {
		e := branch[i]
		if e.Type != "message" {
			continue
		}
		if e.Role == "toolResult" {
			if txt := strings.TrimSpace(e.Content); txt != "" {
				out = append(out, CopyCandidate{
					Label:   "output · " + firstNonEmptyLine(txt, 60),
					Content: txt,
				})
			}
			continue
		}
		if e.Role == "assistant" {
			if txt := strings.TrimSpace(e.Content); txt != "" {
				preview := firstNonEmptyLine(txt, 60)
				out = append(out, CopyCandidate{
					Label:   "message · " + preview,
					Content: txt,
				})
				blocks := extractFencedCodeBlocks(txt)
				for bi := len(blocks) - 1; bi >= 0; bi-- {
					out = append(out, CopyCandidate{
						Label:   "code · " + firstNonEmptyLine(blocks[bi], 60),
						Content: blocks[bi],
					})
				}
				quotes := extractBlockquotes(txt)
				for qi := len(quotes) - 1; qi >= 0; qi-- {
					out = append(out, CopyCandidate{
						Label:   "quote · " + firstNonEmptyLine(quotes[qi], 60),
						Content: quotes[qi],
					})
				}
				links := extractAllLinks(txt)
				for li := len(links) - 1; li >= 0; li-- {
					if !seenLinks[links[li]] {
						seenLinks[links[li]] = true
						out = append(out, CopyCandidate{
							Label:   "link · " + links[li],
							Content: links[li],
						})
					}
				}
			}
			for ti := len(e.ToolCalls) - 1; ti >= 0; ti-- {
				tc := e.ToolCalls[ti]
				if tc.Name == "bash" || tc.Name == "eval" {
					var obj map[string]any
					if json.Unmarshal([]byte(tc.Args), &obj) == nil {
						if cmd, _ := obj["command"].(string); strings.TrimSpace(cmd) != "" {
							out = append(out, CopyCandidate{
								Label:   "cmd · " + firstNonEmptyLine(cmd, 60),
								Content: cmd,
							})
						} else if code, _ := obj["code"].(string); strings.TrimSpace(code) != "" {
							out = append(out, CopyCandidate{
								Label:   "eval · " + firstNonEmptyLine(code, 60),
								Content: code,
							})
						}
					}
				}
			}
		}
	}
	if link := ExtractLastLink(branch); link != "" && !seenLinks[link] {
		out = append(out, CopyCandidate{
			Label:   "link · " + link,
			Content: link,
		})
	}
	return out
}

func extractBlockquotes(md string) []string {
	var quotes []string
	var cur []string
	flush := func() {
		if len(cur) > 0 {
			q := strings.TrimSpace(strings.Join(cur, "\n"))
			if q != "" {
				quotes = append(quotes, q)
			}
			cur = nil
		}
	}
	inFence := false
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			flush()
			continue
		}
		if inFence {
			continue
		}
		if rest, ok := strings.CutPrefix(trimmed, ">"); ok {
			cur = append(cur, strings.TrimSpace(rest))
		} else {
			flush()
		}
	}
	flush()
	return quotes
}

func extractAllLinks(text string) []string {
	var out []string
	for _, field := range strings.Fields(text) {
		cand := strings.Trim(field, "()[]<>\"'.,;:!?`")
		if idx := strings.Index(cand, "http://"); idx >= 0 {
			cand = cand[idx:]
		} else if idx := strings.Index(cand, "https://"); idx >= 0 {
			cand = cand[idx:]
		} else {
			continue
		}
		cand = strings.TrimRight(cand, "()[]<>\"'.,;:!?`")
		if len(cand) > len("https://") {
			out = append(out, cand)
		}
	}
	return out
}

func firstNonEmptyLine(s string, maxLen int) string {
	for _, line := range strings.Split(s, "\n") {
		t := strings.Join(strings.Fields(line), " ")
		if t != "" {
			if len(t) > maxLen && maxLen > 3 {
				return t[:maxLen-3] + "..."
			}
			return t
		}
	}
	return ""
}

// ── Escape Priority Chain ────────────────────────────────────────────────────

// HandleEscapeChain runs omp's multi-tier Escape priority chain for extension-
// owned state (active BTW -> active OMFG -> active Cleanse -> active Loop ->
// running turn abort). Returns true if Escape was consumed by an extension tier.
// upstream: packages/coding-agent/src/modes/controllers/input-controller.ts:655-780
func (m *manager) HandleEscapeChain(ctx sdk.Context) bool {
	sid := strictSessionID(ctx)
	if sid == "" {
		return false
	}

	// Snapshot active extension-owned interruptible tiers in omp priority order:
	// BTW -> OMFG -> Cleanse -> Loop.
	m.mu.Lock()
	st := m.stateLocked(sid)
	btwActive := st.btwActive
	btwCancel := st.btwCancel
	omfgActive := st.omfgActive
	omfgCancel := st.omfgCancel
	cleanseCancel := st.cleanseCancel
	cleanseActive := st.cleanseActive
	loopOn := st.loopEnabled && !st.loopPaused
	loopCondCancel := st.loopCondCancel
	m.mu.Unlock()

	if btwActive && btwCancel != nil {
		btwCancel()
		notifyInfo(ctx, "BTW cancelled.")
		return true
	}

	if omfgActive && omfgCancel != nil {
		omfgCancel()
		notifyInfo(ctx, "OMFG cancelled.")
		return true
	}

	if cleanseActive && cleanseCancel != nil {
		cleanseCancel()
		notifyInfo(ctx, "Cleanse cancelled.")
		return true
	}

	// Tier 2: Active /loop mode (pause loop & abort streaming turn if running)
	if loopOn {
		if loopCondCancel != nil {
			loopCondCancel()
		}
		if idle, err := ctx.IsIdle(); err == nil && !idle {
			ctx.Abort()
		}
		m.mu.Lock()
		st = m.stateLocked(sid)
		st.loopPaused = true
		st.loopCondCancel = nil
		stopCh := st.loopResubmitStop
		st.loopResubmitStop = nil
		m.syncStatus(ctx, st)
		m.mu.Unlock()
		if stopCh != nil {
			close(stopCh)
		}
		notifyInfo(ctx, "Loop suspended. Send a message to resume, or run /loop to disable.")
		return true
	}

	return false
}
