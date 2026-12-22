package modes

import (
	"encoding/json"
	"fmt"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/activeset"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/gate"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/intent"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/legacykeys"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/lifecycle"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/schemaorder"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/toolcmd"
)

// Register wires omp's modes (plan, goal, loop, btw), magic keywords, hidden
// tools (`propose`, `goal`), non-conflicting slash commands, the `internal/gate`
// plan-mode policy, and `internal/lifecycle` cleanup onto e.
//
// PiG builds a fresh extension instance per session/reload/replacement, so
// Register runs many times in one process. All callbacks bind to the single
// package-level `defaultStore` keyed strictly by session ID; repeated Register
// calls are idempotent and never disturb live sessions.
// Must not panic or perform I/O at registration time.
func Register(e *sdk.Extension) {
	storeMu.RLock()
	m := defaultStore
	storeMu.RUnlock()
	registerWithManager(e, m)
}

func registerWithManager(e *sdk.Extension, m *manager) {
	// Install the package-level plan-mode gate policy and predicate (idempotent
	// across repeated Register calls; always routes to the shared store).
	gate.SetPolicy(m.planGatePolicy)
	gate.SetPlanActive(m.planActive)

	// Register lifecycle cleanup keyed by area name (replaces prior closure with
	// an identical closure over the shared manager, so every session ID is cleaned
	// up cleanly regardless of how many times Register ran).
	lifecycle.OnEnd("modes", m.endSession)

	// Special staged-action command `propose` (plan mode) and hidden top-level tool
	// `goal` (goal mode). Both register with DefaultActive=false.
	// `propose` uses ToolExposureCodemode and registers with toolcmd as a special
	// command (applies only while plan mode is active) so toolcmd owns its bash
	// mounting vs top-level activation and host ExecuteTool invokes it with full
	// validation, hooks, and gate enforcement.
	// upstream: packages/coding-agent/src/tools/index.ts:944-987
	defaultOff := false
	e.RegisterTool(intent.Tool(schemaorder.Apply(sdk.ToolDefinition{
		Name:          proposeToolName,
		Label:         "Propose",
		Description:   "Submit the plan for approval by its <slug> (matching local://<slug>-plan.md). Valid only while plan mode is active.",
		Parameters:    proposeToolSchema(),
		Exposure:      sdk.ToolExposureCodemode,
		DefaultActive: &defaultOff,
		Execute:       m.handleProposeTool,
	})))
	toolcmd.RegisterSpecialCommand(proposeToolName, m.planActive)

	e.RegisterTool(intent.Tool(schemaorder.Apply(sdk.ToolDefinition{
		Name:          goalToolName,
		Label:         "Goal",
		Description:   strings.TrimSpace(goalToolPrompt),
		Parameters:    goalToolSchema(),
		DefaultActive: &defaultOff,
		Execute:       m.handleGoalTool,
	})))

	// Slash commands (only names that do NOT collide with PiG's built-ins;
	// `/copy <arg>` and `/force:<tool>` are intercepted in EventInput).
	// Descriptions match omp v19.1.1 verbatim (deviations documented in UPSTREAM.md).
	e.RegisterCommand("plan", sdk.CommandOptions{
		Description: "Toggle plan mode (agent plans before executing)",
		Handler:     m.handlePlanCommand,
	})
	e.RegisterCommand("plan-review", sdk.CommandOptions{
		Description: "Re-open the plan review for the latest plan (plan mode only)",
		Handler:     m.handlePlanReviewCommand,
	})
	e.RegisterCommand("goal", sdk.CommandOptions{
		Description: "Toggle goal mode (persistent autonomous objective for this session)",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "set ", Label: "set", Description: "Set or replace the goal"},
			{Value: "show ", Label: "show", Description: "Show current goal details"},
			{Value: "pause ", Label: "pause", Description: "Pause the current goal"},
			{Value: "resume ", Label: "resume", Description: "Resume a paused goal"},
			{Value: "drop ", Label: "drop", Description: "Drop the current goal"},
			{Value: "budget ", Label: "budget", Description: "Adjust the token budget"},
		}),
		Handler: m.handleGoalCommand,
	})
	e.RegisterCommand("guided-goal", sdk.CommandOptions{
		Description: "Have the agent interview you in chat, then set up goal mode",
		Handler:     m.handleGuidedGoalCommand,
	})
	e.RegisterCommand("loop", sdk.CommandOptions{
		Description: "Toggle loop mode. While enabled, the next prompt you send re-submits after every yield. Bound it with a count/duration, or gate it with `--until '<cmd>'` / `--while '<cmd>'` — the command's exit status decides whether the next iteration runs. Escape suspends the ongoing loop; /loop again to disable.",
		Handler:     m.handleLoopCommand,
	})
	e.RegisterCommand("precise", sdk.CommandOptions{
		Description: "Toggle precise mode (auto-continues when Jev detects cut corners)",
		Handler:     m.handlePreciseCommand,
	})
	e.RegisterCommand("btw", sdk.CommandOptions{
		Description: "Ask a side question, or browse this session's BTW history",
		Handler:     m.handleBtwCommand,
	})
	e.RegisterCommand("context", sdk.CommandOptions{
		Description: "Browse context usage and detailed content",
		Handler:     m.handleContextCommand,
	})
	e.RegisterCommand("usage", sdk.CommandOptions{
		Description: "Show provider usage and limits",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "show ", Label: "show", Description: "Show provider usage and limits"},
			{Value: "reset ", Label: "reset", Description: "Spend a saved provider rate-limit reset"},
		}),
		Handler: m.handleUsageCommand,
	})
	e.RegisterCommand("handoff", sdk.CommandOptions{
		Description: "Compact in the background with a handoff summary (alias for /compact handoff)",
		Handler:     m.handleHandoffCommand,
	})
	e.RegisterCommand("branch", sdk.CommandOptions{
		Description: "Rewind to a previous message, keeping the old path as a branch",
		Handler:     m.handleBranchCommand,
	})
	e.RegisterCommand("rewind", sdk.CommandOptions{
		Description: "Rewind to a previous message, keeping the old path as a branch",
		Handler:     m.handleBranchCommand,
	})
	e.RegisterCommand("clear", sdk.CommandOptions{
		Description: "Clear the conversation context in place, keeping the session",
		Handler:     m.handleClearCommand,
	})
	e.RegisterCommand("tools", sdk.CommandOptions{
		Description: "Show tools currently visible to the agent",
		Handler:     m.handleToolsCommand,
	})
	e.RegisterCommand("hotkeys", sdk.CommandOptions{
		Description: "Show keyboard shortcuts",
		Handler:     m.handleHotkeysCommand,
	})
	e.RegisterCommand("debug", sdk.CommandOptions{
		Description: "Open debug tools menu",
		Handler:     m.handleDebugCommand,
	})
	e.RegisterCommand("changelog", sdk.CommandOptions{
		Description: "Show recent changelog entries",
		Handler:     m.handleChangelogCommand,
	})
	e.RegisterCommand("stats", sdk.CommandOptions{
		Description: "Launch the local stats dashboard",
		Handler:     m.handleStatsCommand,
	})
	e.RegisterCommand("model", sdk.CommandOptions{
		Description: "Select model (opens Model Hub)",
		Handler:     m.handleModelCommand,
	})
	e.RegisterCommand("settings", sdk.CommandOptions{
		Description: "Open settings menu",
		Handler:     m.handleSettingsCommand,
	})
	e.RegisterCommand("resume", sdk.CommandOptions{
		Description: "Resume a previous session",
		Handler:     m.handleResumeCommand,
	})
	e.RegisterCommand("session", sdk.CommandOptions{
		Description: "Show session info and stats",
		Handler:     m.handleSessionCommand,
	})
	e.RegisterCommand("tree", sdk.CommandOptions{
		Description: "Navigate session tree (switch to any previous point)",
		Handler:     m.handleTreeCommand,
	})
	e.RegisterCommand("effort", sdk.CommandOptions{
		Description: "Set reasoning effort (thinking level, intelligence) for this session; shift+tab cycles levels",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "off ", Label: "off", Description: "No reasoning"},
			{Value: "auto ", Label: "auto", Description: "Auto-detect per prompt"},
			{Value: "low ", Label: "low", Description: "Light reasoning (~2k tokens)"},
			{Value: "medium ", Label: "medium", Description: "Moderate reasoning (~8k tokens)"},
			{Value: "high ", Label: "high", Description: "Deep reasoning (~16k tokens)"},
			{Value: "xhigh ", Label: "xhigh", Description: "Extended reasoning (~32k tokens)"},
		}),
		Handler: m.handleEffortCommand,
	})
	e.RegisterCommand("switch", sdk.CommandOptions{
		Description: "Switch model for this session (same as alt+p); accepts provider/id and :level",
		Handler:     m.handleSwitchCommand,
	})
	e.RegisterCommand("rename", sdk.CommandOptions{
		Description: "Rename the current session (omit title to generate)",
		Handler:     m.handleRenameCommand,
	})
	e.RegisterCommand("dump", sdk.CommandOptions{
		Description: "Copy session transcript to clipboard",
		Handler:     m.handleDumpCommand,
	})
	e.RegisterCommand("jobs", sdk.CommandOptions{
		Description: "Show async background jobs status",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "full ", Label: "full", Description: "Show full, untruncated command lines"},
			{Value: "kill ", Label: "kill", Description: "Cancel a running background job"},
		}),
		Handler: m.handleJobsCommand,
	})
	e.RegisterCommand("queue", sdk.CommandOptions{
		Description: "Queue a message for after the agent yields",
		Handler:     m.handleQueueCommand,
	})
	e.RegisterCommand("force", sdk.CommandOptions{
		Description: "Force next turn to use a specific tool",
		Handler:     m.handleForceCommand,
	})
	e.RegisterCommand("exit", sdk.CommandOptions{
		Description: "Exit the application",
		Handler:     m.handleExitCommand,
	})
	e.RegisterCommand("q", sdk.CommandOptions{
		Description: "Quit the application",
		Handler:     m.handleExitCommand,
	})
	e.RegisterCommand("import-omp", sdk.CommandOptions{
		Description: "Import and switch to an omp session JSONL (defaults to latest for current cwd; --full keeps pre-compaction history)",
		Handler:     m.handleImportOmpCommand,
	})
	e.RegisterCommand("commit", sdk.CommandOptions{
		Description: "Commit only the changes this agent and its subagents made",
		Handler:     m.handleCommitCommand,
	})
	e.RegisterCommand("open", sdk.CommandOptions{
		Description: "Open the last link from the conversation in your browser (or pick one with /copy)",
		Handler:     m.handleOpenCommand,
	})
	e.RegisterCommand("skillful", sdk.CommandOptions{
		Description: "Toggle listing available skills in the system prompt (session only)",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "on ", Label: "on", Description: "List skills in the prompt for this session"},
			{Value: "off ", Label: "off", Description: "Omit the skills listing for this session"},
			{Value: "status ", Label: "status", Description: "Show skill listing status"},
		}),
		Handler: m.handleSkillfulCommand,
	})
	e.RegisterCommand("modelpreset", sdk.CommandOptions{
		Description: "Save and switch model presets (role models + thinking level)",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "list ", Label: "list", Description: "List saved presets"},
			{Value: "save ", Label: "save", Description: "Save the current role models and thinking level"},
			{Value: "switch ", Label: "switch", Description: "Apply a saved preset"},
			{Value: "clear", Label: "clear", Description: "Leave the current preset for the configured role models"},
			{Value: "delete ", Label: "delete", Description: "Delete a saved preset"},
		}),
		Handler: m.handleModelPresetCommand,
	})
	e.RegisterCommand("tan", sdk.CommandOptions{
		Description: "Run a full background agent on tangential work",
		Handler:     m.handleTanCommand,
	})
	e.RegisterCommand("side", sdk.CommandOptions{
		Description: "Fork the current conversation into a parallel side session with full conversational continuity",
		Handler:     m.handleSideCommand,
	})
	e.RegisterCommand("cleanse", sdk.CommandOptions{
		Description: "Detect and fix project diagnostics with weighted parallel subagents",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "--all ", Label: "--all", Description: "Run every discovered checker without prompting"},
			{Value: "--tests ", Label: "--tests", Description: "Include test suites"},
			{Value: "cancel ", Label: "cancel", Description: "Cancel an active cleanse run"},
		}),
		Handler: m.handleCleanseCommand,
	})
	e.RegisterCommand("prewalk", sdk.CommandOptions{
		Description: "Arm, restart, or cancel a one-shot model handoff",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "restart ", Label: "restart", Description: "Return to the planning model and re-arm the handoff (default prewalk.from -> prewalk.into)"},
			{Value: "off ", Label: "off", Description: "Cancel this session's handoff without changing the active model"},
			{Value: "status ", Label: "status", Description: "Show current prewalk state and target model"},
		}),
		Handler: m.handlePrewalkCommand,
	})
	e.RegisterCommand("omfg", sdk.CommandOptions{
		Description: "Forge a TTSR rule from a complaint to stop a recurring behavior",
		Handler:     m.handleOmfgCommand,
	})
	e.RegisterCommand("pin", sdk.CommandOptions{
		Description: "Pin or unpin a session at the top of the resume list",
		Handler:     m.handlePinCommand,
	})
	e.RegisterCommand("unpin", sdk.CommandOptions{
		Description: "Unpin a session from the top of the resume list",
		Handler:     m.handleUnpinCommand,
	})
	e.RegisterCommand("retry", sdk.CommandOptions{
		Description: "Retry the last failed agent turn",
		Handler:     m.handleRetryCommand,
	})
	e.RegisterCommand("fresh", sdk.CommandOptions{
		Description: "Reset provider stream state without changing the local transcript",
		Handler:     m.handleFreshCommand,
	})
	e.RegisterCommand("hub", sdk.CommandOptions{
		Description: "Open the live Agent Hub (subagents, including finished ones)",
		Handler:     m.handleHubCommand,
	})
	e.RegisterCommand("subagents", sdk.CommandOptions{
		Description: "Open the live Agent Hub (subagents, including finished ones)",
		Handler:     m.handleHubCommand,
	})
	e.RegisterCommand("dirs", sdk.CommandOptions{
		Description: "List this session's workspace directories",
		Handler:     m.handleDirsCommand,
	})
	e.RegisterCommand("add-dir", sdk.CommandOptions{
		Description: "Add a workspace directory to this session (multi-root)",
		Handler:     m.handleAddDirCommand,
	})
	e.RegisterCommand("remove-dir", sdk.CommandOptions{
		Description: "Remove a workspace directory from this session",
		Handler:     m.handleRemoveDirCommand,
	})
	e.RegisterCommand("move", sdk.CommandOptions{
		Description: "Move the current session to a different directory",
		Handler:     m.handleMoveCommand,
	})
	e.RegisterCommand("cd", sdk.CommandOptions{
		Description: "Move the current session to a different directory",
		Handler:     m.handleMoveCommand,
	})
	e.RegisterCommand("skills", sdk.CommandOptions{
		Description: "Search, install, and update registry skills; review learned skills",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "search ", Label: "search", Description: "Search the skill registry"},
			{Value: "install ", Label: "install", Description: "Install registry skills"},
			{Value: "installed ", Label: "installed", Description: "List installed registry skills"},
			{Value: "update ", Label: "update", Description: "Update registry skills within their ranges"},
			{Value: "learned ", Label: "learned", Description: "Review learned (auto-learn) skills and their provenance"},
			{Value: "forget ", Label: "forget", Description: "Delete a learned skill"},
		}),
		Handler: m.handleSkillsCommand,
	})
	e.RegisterCommand("git", sdk.CommandOptions{
		Description: "Open the git UI (split diff viewer, staging, commit composer)",
		Handler:     m.handleGitCommand,
	})
	e.RegisterCommand("delete", sdk.CommandOptions{
		Description: "Delete the current session and start a new one",
		Handler:     m.handleDeleteCommand,
	})
	e.RegisterCommand("restart", sdk.CommandOptions{
		Description: "Restart omp with the same launch flags, resuming this session",
		Handler:     m.handleRestartCommand,
	})
	e.RegisterCommand("wt", sdk.CommandOptions{
		Description: "Move this session into a new worktree, changes included",
		Handler:     m.handleWtCommand,
	})
	e.RegisterCommand("worktree", sdk.CommandOptions{
		Description: "Move this session into a new worktree, changes included",
		Handler:     m.handleWtCommand,
	})
	e.RegisterCommand("local", sdk.CommandOptions{
		Description: "Open a session local:// file in $EDITOR (picker when no name given)",
		Handler:     m.handleLocalCommand,
	})
	e.RegisterCommand("extensions", sdk.CommandOptions{
		Description: "Open Extension Control Center dashboard",
		Handler:     m.handleExtensionsCommand,
	})
	e.RegisterCommand("status", sdk.CommandOptions{
		Description: "Open Extension Control Center dashboard",
		Handler:     m.handleExtensionsCommand,
	})
	e.RegisterCommand("setup", sdk.CommandOptions{
		Description: "Open provider setup",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "providers ", Label: "providers", Description: "Configure sign-in and web search providers"},
		}),
		Handler: m.handleSetupCommand,
	})
	e.RegisterCommand("providers", sdk.CommandOptions{
		Description: "Open provider setup",
		Handler:     m.handleSetupCommand,
	})
	e.RegisterCommand("security", sdk.CommandOptions{
		Description: "Plan, run, inspect, import, and compare OMP-native security assessments",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "plan ", Label: "plan", Description: "Create an immutable security scan plan"},
			{Value: "scan ", Label: "scan", Description: "Start a planned or newly planned native scan"},
			{Value: "status ", Label: "status", Description: "Show native scan operation status"},
			{Value: "cancel ", Label: "cancel", Description: "Cancel an active security scan"},
			{Value: "scans ", Label: "scans", Description: "List recorded security scans"},
			{Value: "show ", Label: "show", Description: "Show details of a security scan"},
			{Value: "validate ", Label: "validate", Description: "Validate a security scan report"},
			{Value: "compare ", Label: "compare", Description: "Compare two security scans"},
		}),
		Handler: m.handleSecurityCommand,
	})
	e.RegisterCommand("sampling", sdk.CommandOptions{
		Description: "Show or set sampling overrides for this session (provider support varies)",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "temperature ", Label: "temperature", Description: "Sampling temperature (0..2 or default)"},
			{Value: "top_p ", Label: "top_p", Description: "Nucleus sampling threshold (0..1 or default)"},
			{Value: "top_k ", Label: "top_k", Description: "Top-K sampling cutoff (positive integer or default)"},
		}),
		Handler: m.handleSamplingCommand,
	})
	e.RegisterCommand("schedule", sdk.CommandOptions{
		Description: "Send a prompt later: after a duration, at a time, or when the rate limit resets",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "list", Label: "list", Description: "List scheduled prompts"},
			{Value: "cancel ", Label: "cancel", Description: "Cancel a scheduled prompt (<id>|all)"},
		}),
		Handler: m.handleScheduleCommand,
	})
	e.RegisterCommand("marketplace", sdk.CommandOptions{
		Description: "Manage marketplace plugin sources and installed plugins",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "add ", Label: "add", Description: "Add a marketplace source"},
			{Value: "remove ", Label: "remove", Description: "Remove a marketplace source"},
			{Value: "update ", Label: "update", Description: "Update marketplace catalog(s)"},
			{Value: "list ", Label: "list", Description: "List configured marketplaces"},
		}),
		Handler: m.handleMarketplaceCommand,
	})
	e.RegisterCommand("plugins", sdk.CommandOptions{
		Description: "View and manage installed plugins",
		GetArgumentCompletions: staticSubcommandCompletions([]sdk.AutocompleteItem{
			{Value: "list ", Label: "list", Description: "List all installed plugins"},
			{Value: "enable ", Label: "enable", Description: "Enable an installed plugin"},
			{Value: "disable ", Label: "disable", Description: "Disable an installed plugin"},
		}),
		Handler: m.handlePluginsCommand,
	})
	e.RegisterCommand("plugin", sdk.CommandOptions{
		Description: "View and manage installed plugins",
		Handler:     m.handlePluginsCommand,
	})
	// omp 19.8.x: `/reload` (alias `/refresh`) replaces `/reload-plugins`. The
	// host owns `/reload` (its built-in runs before any extension command of that
	// name), so only the alias is registered here; it asks the host for the same
	// reload. The old name stays registered so existing habits keep working.
	e.RegisterCommand("refresh", sdk.CommandOptions{
		Description: "Reload everything that reaches the context (alias of /reload)",
		Handler:     m.handleRefreshCommand,
	})
	e.RegisterCommand("reload-plugins", sdk.CommandOptions{
		Description: "Reload skills, commands and tools (old name; /reload reloads everything)",
		Handler:     m.handleReloadPluginsCommand,
	})
	e.RegisterCommand("trace", sdk.CommandOptions{
		Description: "Open this session's trace in the stats dashboard",
		Handler:     m.handleTraceCommand,
	})
	e.RegisterCommand("live", sdk.CommandOptions{
		Description: "Start Codex-backed realtime voice mode",
		Handler:     m.handleLiveCommand,
	})
	e.RegisterCommand("record", sdk.CommandOptions{
		Description: "Start or stop recording this screen to a replayable file (omp play)",
		Handler:     m.handleRecordCommand,
	})
	// Bundled prompt templates matching upstream omp 19.4.7 slash list tail:
	// green, review, annotate, init.
	e.RegisterCommand("green", sdk.CommandOptions{
		Description: "Generate a prompt to iterate on CI failures until the branch is green (bundled)",
		Handler:     m.handleGreenCommand,
	})
	e.RegisterCommand("review", sdk.CommandOptions{
		Description: "Launch interactive code review (bundled)",
		Handler:     m.handleReviewCommand,
	})
	e.RegisterCommand("annotate", sdk.CommandOptions{
		Description: "Annotate a diff or text from a file, prompt, latest reply, or session (bundled)",
		Handler:     m.handleAnnotateCommand,
	})
	e.RegisterCommand("init", sdk.CommandOptions{
		Description: "Generate AGENTS.md for current codebase",
		Handler:     m.handleInitCommand,
	})

	// Keybindings matching omp 19.4.7 app-keybindings.ts:
	// - `ctrl+r` opens history search (Global: true suppresses the non-reserved
	//   `app.session.rename` conflict warning; `app.session.rename` is only active
	//   inside the session-selector modal, never in the main editor).
	// - `alt+shift+p` toggles plan mode (CSI-u `\x1b[112;4u` + modifyOtherKeys
	//   `\x1b[27;4;112~`; legacy ESC+P is also handled via OnTerminalInput).
	e.ShortcutWithOptions("ctrl+r", sdk.ShortcutOptions{
		Description: "Search prompt history",
		Action:      "app.history.search",
		Global:      true,
	}, func(ctx sdk.Context) error {
		return m.handleHistorySearchShortcut(ctx)
	})
	e.ShortcutWithOptions("alt+shift+p", sdk.ShortcutOptions{
		Description: "Toggle plan mode",
		Action:      "app.plan.toggle",
	}, func(ctx sdk.Context) error {
		return m.handlePlanCommand(ctx, "")
	})
	e.Shortcut("alt+a", "Open the agent hub", func(ctx sdk.Context) error {
		return m.handleHubCommand(ctx, "")
	})
	e.Shortcut("f5", "Retry last failed assistant turn", func(ctx sdk.Context) error {
		return m.handleRetryCommand(ctx, "")
	})
	e.Shortcut("alt+r", "Retry last failed assistant turn", func(ctx sdk.Context) error {
		return m.handleRetryCommand(ctx, "")
	})
	e.Shortcut("alt+i", "Send a /btw answer's steering prompt to the main session", func(ctx sdk.Context) error {
		return m.handleBtwCommand(ctx, "inject")
	})

	// omp v19.3.0: `--preset <name>` starts the session on a saved model preset
	// (its model, role models, and default thinking level).
	e.Flag("preset", sdk.FlagOptions{
		Type:        sdk.FlagString,
		Description: "Start on a saved model preset (its role models and default thinking level)",
	})

	// Event hooks
	e.OnSessionStart(m.onSessionStart)
	e.OnEvent(sdk.EventSessionTree, m.onSessionTree)
	// Intentionally NOT replaying on EventSessionCompact: compaction must keep
	// live goal/plan state intact (omp goals/runtime.ts + agent-session-goal-midrun-compaction.test.ts).
	e.OnSessionShutdown(m.onSessionShutdown)
	e.OnEvent(sdk.EventInput, m.onInput)
	e.OnEvent(sdk.EventBeforeAgentStart, m.onBeforeAgentStart)
	e.OnEvent(sdk.EventAgentStart, m.onAgentStart)
	e.OnToolResult(m.onToolResult)
	e.OnEvent(sdk.EventTurnEnd, m.onTurnEnd)
	e.OnEvent(sdk.EventAgentBeforeSettle, m.onAgentBeforeSettle)
	e.OnEvent(sdk.EventAgentEnd, m.onAgentEnd)
}

func staticSubcommandCompletions(items []sdk.AutocompleteItem) sdk.ArgumentCompletionsFunc {
	return func(prefix string) ([]sdk.AutocompleteItem, error) {
		if strings.Contains(prefix, " ") {
			return nil, nil
		}
		lower := strings.ToLower(prefix)
		var out []sdk.AutocompleteItem
		for _, item := range items {
			labelLower := strings.ToLower(item.Label)
			if labelLower == lower && lower != "" {
				// Already typed the complete subcommand token: suppress popup so
				// pressing Enter dispatches the command immediately instead of
				// merely accepting the completion.
				continue
			}
			if strings.HasPrefix(labelLower, lower) {
				out = append(out, item)
			}
		}
		return out, nil
	}
}

// onSessionStart captures the session-scoped context, replays persisted mode
// state from the active branch (cold resume pauses an active goal while keeping
// budget-limited goals enabled), and syncs mode-specific tools (`propose`, `goal`).
func (m *manager) onSessionStart(ctx sdk.Context, _ map[string]any) (any, error) {
	sid := strictSessionID(ctx)
	if sid == "" {
		return nil, nil
	}
	m.mu.Lock()
	st := m.stateLocked(sid)
	st.sessionCtx = ctx
	st.hasSessionCtx = true
	m.mu.Unlock()

	m.replayFromBranch(ctx, sid, true)

	m.mu.Lock()
	st = m.stateLocked(sid)
	goalOn := st.goalState != nil
	m.syncStatus(ctx, st)
	m.mu.Unlock()

	// Only `goal` is managed directly here (`propose` is owned by internal/toolcmd).
	if active, err := activeset.Get(ctx); err == nil && len(active) > 0 {
		next := append([]string(nil), active...)
		changed := false
		if !goalOn && containsString(next, goalToolName) {
			next = removeString(next, goalToolName)
			changed = true
		} else if goalOn && !containsString(next, goalToolName) {
			next = append(next, goalToolName)
			changed = true
		}
		if changed {
			activeset.Set(ctx, next)
		}
	}

	// omp v19.3.0: apply `--preset <name>` on startup if passed.
	m.maybeApplyStartupPreset(ctx)
	// Auto-enter plan mode on fresh empty interactive sessions when plan.defaultOnStartup is true.
	m.maybeEnterPlanDefaultOnStartup(ctx, sid)
	// Auto-arm prewalk on session start when prewalk.enabled is true (default false).
	m.maybeArmConfiguredPrewalk(ctx, sid)
	// Install Escape priority chain + legacy key fallback listener in interactive TUI mode.
	if ctx.HasUI() && ctx.Mode() == "tui" {
		_, _ = ctx.OnTerminalInput(func(data string) sdk.TerminalInputResult {
			// Escape arrives as CSI 27 u from a terminal with the Kitty
			// keyboard protocol on.
			if isEscapeInput(data) {
				data = "\x1b"
			}
			switch data {
			case "\x1b":
				if m.HandleEscapeChain(ctx) {
					return sdk.TerminalInputResult{Consume: true}
				}
			case "\x12", "\x1b[114;5u", "\x1b[27;5;114~": // Ctrl+R fallback -> app.history.search
				go func() { _ = m.handleHistorySearchShortcut(ctx) }()
				return sdk.TerminalInputResult{Consume: true}
			case "\x1bP", "\x1b[112;4u", "\x1b[80;4u", "\x1b[27;4;112~", "\x1b[27;4;80~": // Alt+Shift+P -> toggle plan mode
				go func() { _ = m.handlePlanCommand(ctx, "") }()
				return sdk.TerminalInputResult{Consume: true}
			}
			return sdk.TerminalInputResult{}
		})
	}
	return nil, nil
}

// onSessionTree replays mode state from the active branch path (not all entries
// across abandoned branches), preserving active/budget-limited goal state on
// the selected branch.
func (m *manager) onSessionTree(ctx sdk.Context, _ map[string]any) (any, error) {
	sid := strictSessionID(ctx)
	if sid == "" {
		return nil, nil
	}
	m.replayFromBranch(ctx, sid, false)
	return nil, nil
}

// onSessionShutdown triggers lifecycle.End for ONLY the ending session ID.
// Never releases anything when sessionID cannot be resolved.
func (m *manager) onSessionShutdown(ctx sdk.Context, _ map[string]any) (any, error) {
	sid := strictSessionID(ctx)
	if sid == "" {
		return nil, nil
	}
	if ctx.HasUI() {
		ctx.ClearStatus(statusKeyMode)
		ctx.ClearStatus(statusKeyLoop)
	}
	lifecycle.End(sid)
	return nil, nil
}

// replayFromBranch reconstructs plan/goal mode state from custom `mode_change`
// entries along the CURRENT branch only (root -> leaf), never from abandoned
// sibling branches.
//
// On cold resume (`coldResume == true`), matches omp `goals/runtime.ts:267-291`:
//   - active goal -> paused (`Enabled: false`, `Goal.Status = paused`) + persists `goal_paused`
//   - budget-limited goal -> stays `Enabled: true`, `Goal.Status = budget-limited`
//   - paused goal -> `Enabled: false`, `Goal.Status = paused`
//   - complete / dropped -> cleared (no active goal)
//
// upstream: packages/coding-agent/src/modes/interactive-mode.ts:6173-6248
// upstream: packages/coding-agent/src/goals/runtime.ts:267-291
// activeBranchEntries returns the active branch from root to leaf, guarding
// against the PiG SDK sessionMirror fallback that returns all entries when
// leafID is empty (rewound to root while abandoned-branch entries still exist).
func activeBranchEntries(ctx sdk.Context) ([]sdk.BranchEntry, error) {
	branchEntries, err := ctx.GetBranch()
	if err != nil {
		return nil, err
	}
	if len(branchEntries) > 0 {
		if leaf, lerr := ctx.GetLeafID(); lerr == nil && (leaf == nil || *leaf == "") {
			return nil, nil
		}
	}
	return branchEntries, nil
}

func (m *manager) replayFromBranch(ctx sdk.Context, sid string, coldResume bool) {
	rawEntries, err := ctx.GetEntries()
	if err != nil {
		return
	}
	branchEntries, err := activeBranchEntries(ctx)
	if err != nil {
		return
	}
	branchIDs := make(map[string]bool, len(branchEntries))
	for _, be := range branchEntries {
		if be.ID != "" {
			branchIDs[be.ID] = true
		}
	}
	filterByBranch := true
	var (
		planEnabled       bool
		planPaused        bool
		planFilePath      string
		planHasEntered    bool
		planPrevModel     string
		planPrevThinking  string
		planReferencePath = defaultPlanFileURL
		goalState         *GoalModeState
		preciseEnabled    bool
	)

	for _, raw := range rawEntries {
		var env struct {
			ID         string          `json:"id"`
			Type       string          `json:"type"`
			CustomType string          `json:"customType"`
			Data       json.RawMessage `json:"data"`
		}
		if json.Unmarshal(raw, &env) != nil || env.Type != "custom" || env.CustomType != entryTypeModeChange {
			continue
		}
		if filterByBranch && env.ID != "" && !branchIDs[env.ID] {
			continue
		}
		var mc struct {
			Mode string         `json:"mode"`
			Data map[string]any `json:"data"`
		}
		if json.Unmarshal(env.Data, &mc) != nil {
			continue
		}
		switch mc.Mode {
		case "plan":
			preciseEnabled = false
			planEnabled = true
			planPaused = false
			planHasEntered = true
			goalState = nil
			if p, _ := mc.Data["planFilePath"].(string); p != "" {
				planFilePath = p
			} else {
				planFilePath = defaultPlanFileURL
			}
			if pm, _ := mc.Data["prePlanModelIdentity"].(string); pm != "" {
				planPrevModel = pm
			}
			if pt, _ := mc.Data["prePlanThinkingLevel"].(string); pt != "" {
				planPrevThinking = pt
			}
		case "plan_paused":
			preciseEnabled = false
			planEnabled = false
			planPaused = true
			planHasEntered = true
			planPrevModel = ""
			planPrevThinking = ""
		case "goal", "goal_paused":
			preciseEnabled = false
			planEnabled = false
			planPaused = false
			planFilePath = ""
			planPrevModel = ""
			planPrevThinking = ""
			if rawGoal, ok := mc.Data["goal"]; ok {
				b, _ := json.Marshal(rawGoal)
				var g Goal
				if json.Unmarshal(b, &g) == nil && g.ID != "" {
					switch g.Status {
					case GoalStatusComplete, GoalStatusDropped:
						goalState = nil
					case GoalStatusActive:
						if mc.Mode == "goal_paused" {
							g.Status = GoalStatusPaused
							goalState = &GoalModeState{Enabled: false, Mode: "active", Goal: g}
						} else {
							goalState = &GoalModeState{Enabled: true, Mode: "active", Goal: g}
						}
					case GoalStatusBudgetLimited:
						goalState = &GoalModeState{Enabled: mc.Mode == "goal", Mode: "active", Goal: g}
					case GoalStatusPaused:
						goalState = &GoalModeState{Enabled: false, Mode: "active", Goal: g}
					}
				}
			}
		case "precise":
			preciseEnabled = true
			planEnabled = false
			planPaused = false
			planFilePath = ""
			planPrevModel = ""
			planPrevThinking = ""
			goalState = nil
		case "vibe":
			preciseEnabled = false
		case "none":
			preciseEnabled = false
			planEnabled = false
			planPaused = false
			planFilePath = ""
			planPrevModel = ""
			planPrevThinking = ""
			goalState = nil
			if p, _ := mc.Data["approvedPlanFilePath"].(string); p != "" {
				planReferencePath = p
			}
		}
	}

	persistedPause := false
	var pausedGoal Goal
	if coldResume && goalState != nil && goalState.Goal.Status == GoalStatusActive {
		goalState.Enabled = false
		goalState.Goal.Status = GoalStatusPaused
		goalState.Goal.UpdatedAt = m.now()
		pausedGoal = cloneGoal(goalState.Goal)
		persistedPause = true
	}

	now := m.now()
	var restoreModel, restoreThinking string
	m.mu.Lock()
	st := m.stateLocked(sid)
	if st.planEnabled && !planEnabled && st.planPrevModel != "" {
		restoreModel = st.planPrevModel
		restoreThinking = st.planPrevThinking
	}
	st.planEnabled = planEnabled
	st.planPaused = planPaused
	st.planFilePath = planFilePath
	st.planHasEntered = planHasEntered
	st.planPrevModel = planPrevModel
	st.planPrevThinking = planPrevThinking
	st.planReferencePath = planReferencePath
	st.goalState = goalState
	st.preciseEnabled = preciseEnabled
	if !preciseEnabled {
		st.preciseCorrectionCount = 0
		st.preciseLastPrediction = ""
	}
	if goalState != nil && goalState.Enabled && isGoalAccountingStatus(goalState.Goal) {
		st.goalWallActiveID = goalState.Goal.ID
		st.goalWallLastMs = now
	} else {
		st.goalWallActiveID = ""
	}
	m.syncStatus(ctx, st)
	m.mu.Unlock()

	if persistedPause {
		_ = ctx.AppendEntry(entryTypeModeChange, map[string]any{
			"mode": "goal_paused",
			"data": map[string]any{"goal": pausedGoal},
		})
	}
	if restoreModel != "" {
		m.restorePlanPreviousModel(ctx, restoreModel, restoreThinking)
	}
}

// onInput intercepts `/copy <arg>` and `/force:<tool>`, captures loop prompts,
// parses `+Nk` turn budgets (recording only, no invented notice), applies
// `chillax` thinking reduction on per-message-effort models, and injects
// omp's hidden magic-keyword `<system-notice>` messages.
func (m *manager) onInput(ctx sdk.Context, data map[string]any) (any, error) {
	text, _ := data["text"].(string)
	source, _ := data["source"].(string)
	trimmed := strings.TrimSpace(text)

	// Intercept bare `/copy` (omp opens the interactive copy picker) and `/copy <arg>`.
	if trimmed == "/copy" {
		if err := m.handleCopyWithArgs(ctx, "pick"); err != nil {
			return nil, err
		}
		return map[string]any{"action": "handled"}, nil
	}
	if strings.HasPrefix(trimmed, "/copy ") {
		if err := m.handleCopyWithArgs(ctx, trimmed[len("/copy "):]); err != nil {
			return nil, err
		}
		return map[string]any{"action": "handled"}, nil
	}
	// Intercept `/force:<tool> [prompt]` colon syntax.
	if strings.HasPrefix(trimmed, "/force:") {
		if err := m.handleForceCommand(ctx, trimmed[len("/force:"):]); err != nil {
			return nil, err
		}
		return map[string]any{"action": "handled"}, nil
	}
	// Intercept `/export --copy|copy|clipboard` and `/export --themes [path]`
	// while leaving bare `/export` and `/export <path>` to PiG's built-in handler.
	if strings.HasPrefix(trimmed, "/export ") {
		exportArgs := trimmed[len("/export "):]
		if shouldInterceptExport(exportArgs) {
			if err := m.handleExportIntercept(ctx, exportArgs); err != nil {
				return nil, err
			}
			return map[string]any{"action": "handled"}, nil
		}
	}
	// Intercept `? <question>` side-question prefix (upstream input-controller.ts:55-58,978).
	if source != "extension" && len(trimmed) > 1 && trimmed[0] == '?' && trimmed[1] != '?' {
		q := strings.TrimSpace(trimmed[1:])
		if q != "" {
			if err := m.handleBtwCommand(ctx, q); err != nil {
				return nil, err
			}
			return map[string]any{"action": "handled"}, nil
		}
	}
	// Intercept `->` / `=>` queue-input syntax (upstream input-controller.ts:1060).
	if source != "extension" && (strings.HasPrefix(trimmed, "->") || strings.HasPrefix(trimmed, "=>")) {
		rest := strings.TrimSpace(trimmed[2:])
		if rest != "" {
			if err := m.handleQueueCommand(ctx, rest); err != nil {
				return nil, err
			}
			return map[string]any{"action": "handled"}, nil
		}
	}

	if source == "extension" {
		return map[string]any{"action": "continue"}, nil
	}

	if sid := strictSessionID(ctx); sid != "" {
		m.mu.Lock()
		st := m.stateLocked(sid)
		if st.loopEnabled && trimmed != "" && !strings.HasPrefix(trimmed, "/") {
			// Manual submit supersedes any pending condition evaluation.
			if st.loopCondCancel != nil {
				st.loopCondCancel()
				st.loopCondCancel = nil
			}
			st.loopPrompt = text
			st.loopPaused = false
			m.syncStatus(ctx, st)
		}
		// Genuine user input resets goal stall suppression and plan convergence cap.
		st.goalSuppressNext = false
		st.goalPrevActivity = ""
		st.planReminderCount = 0
		st.planAwaitingProgress = false
		st.preciseCorrectionCount = 0
		st.preciseLastPrediction = ""
		st.precisePromptGen++
		// Record +Nk / +Nk! turn budget for `TurnBudgetFor(ctx)` (no model-facing text;
		// upstream agent-session.ts:9091-9092).
		tb := ParseTurnBudget(text)
		st.turnBudget = tb
		st.turnBudgetHasBaseline = false
		st.turnBudgetBaselineOut = 0
		m.mu.Unlock()
		if tb != nil {
			baseOut := m.readCurrentSessionUsage(ctx).Output
			m.mu.Lock()
			if st2 := m.sessions[sid]; st2 != nil {
				st2.turnBudgetHasBaseline = true
				st2.turnBudgetBaselineOut = baseOut
			}
			m.mu.Unlock()
		}
	}

	// `chillax`: lower pinned thinking level on models supporting per-message effort.
	// `ultrathink`: notice-only here because PiG has no `auto` thinking mode
	// (upstream model-controls.ts:671-675 never mutates a pinned level for ultrathink).
	kwSettings := resolveMagicKeywordSettings(ctx)
	if mi, err := ctx.GetModelInfo(); err == nil && mi != nil && mi.Reasoning {
		if regModel, err := ctx.ModelRegistry().Find(mi.Provider, mi.ID); err == nil && regModel != nil {
			curLevel, _ := ctx.GetThinkingLevel()
			supported := sdk.GetSupportedThinkingLevels(regModel)
			if nextLevel, ok := resolveChillaxThinkingChange(text, curLevel, regModel, supported, kwSettings); ok {
				ctx.SetThinkingLevel(nextLevel)
			}
		}
	}

	activeTools, _ := activeset.Get(ctx)
	kwCtx := DefaultMagicKeywordContext(activeTools)
	notices := BuildMagicKeywordNotices(text, kwCtx, kwSettings)
	if len(notices) == 0 {
		return map[string]any{"action": "continue"}, nil
	}

	// Inject each triggered keyword notice as a hidden custom message
	// (display: false, triggerTurn: false).
	// upstream: packages/coding-agent/src/session/agent-session.ts:9111-9118
	for _, n := range notices {
		_ = ctx.SendMessage(n.CustomType, n.Content, false, sdk.SendMessageOptions{
			TriggerTurn: sdk.Bool(false),
		})
	}
	return map[string]any{"action": "continue"}, nil
}

// onBeforeAgentStart injects active plan-mode / plan-reference / goal-mode /
// forced-tool context as hidden custom messages for the upcoming turn.
// `/force` is never dropped by plan or goal mode: when both a mode context and
// a forced-tool notice exist, the forced-tool notice is delivered via a hidden
// `SendMessage` while the mode context returns in the hook result.
func (m *manager) onBeforeAgentStart(ctx sdk.Context, _ map[string]any) (any, error) {
	sid := strictSessionID(ctx)
	if sid == "" {
		return nil, nil
	}
	m.mu.Lock()
	st := m.stateLocked(sid)
	planOn := st.planEnabled
	planRefPath := st.planReferencePath
	needPlanRef := !planOn && !st.planReferenceSent && planRefPath != "" && planRefPath != defaultPlanFileURL
	goalState := cloneGoalState(st.goalState)
	forced := st.forcedTool
	st.forcedTool = ""
	var planPrompt string
	if planOn {
		planPrompt = m.buildPlanModeActivePrompt(ctx, st)
	}
	if needPlanRef {
		st.planReferenceSent = true
	}
	m.mu.Unlock()

	var primaryType, primaryContent string
	switch {
	case planOn && planPrompt != "":
		primaryType = "plan-mode-context"
		primaryContent = planPrompt
	case goalState != nil && goalState.Enabled && goalState.Goal.Status == GoalStatusActive:
		primaryType = "goal-mode-context"
		primaryContent = buildGoalModeContextMessage(ctx, goalState.Goal)
	case needPlanRef:
		if content, ok, err := readPlanFile(ctx, planRefPath); err == nil && ok && strings.TrimSpace(content) != "" {
			primaryType = "plan-mode-reference"
			primaryContent = renderPlanReferencePrompt(planRefPath, content)
		}
	}

	if prewalkPlan := m.takePrewalkPlanContext(sid); prewalkPlan != "" {
		if primaryContent == "" {
			primaryType = prewalkPlanMessageType
			primaryContent = prewalkPlan
		} else {
			_ = ctx.SendMessage(prewalkPlanMessageType, prewalkPlan, false, sdk.SendMessageOptions{
				TriggerTurn: sdk.Bool(false),
			})
		}
	}

	if forced != "" {
		forcedContent := fmt.Sprintf("<system-notice>You MUST invoke the `%s` tool on this turn.</system-notice>", forced)
		if primaryContent == "" {
			primaryType = "forced-tool-notice"
			primaryContent = forcedContent
		} else {
			_ = ctx.SendMessage("forced-tool-notice", forcedContent, false, sdk.SendMessageOptions{
				TriggerTurn: sdk.Bool(false),
			})
		}
	}

	if primaryContent == "" {
		return nil, nil
	}
	return map[string]any{
		"message": map[string]any{
			"customType": primaryType,
			"content":    primaryContent,
			"display":    false,
		},
	}, nil
}

func (m *manager) onAgentStart(ctx sdk.Context, _ map[string]any) (any, error) {
	sid := strictSessionID(ctx)
	if sid == "" {
		return nil, nil
	}
	now := m.now()

	m.mu.Lock()
	st := m.stateLocked(sid)
	st.planProposeUsedTurn = false
	st.planAskUsedTurn = false
	st.planAwaitingProgress = false
	goalAccounting := st.goalState != nil && st.goalState.Enabled && isGoalAccountingStatus(st.goalState.Goal)
	if goalAccounting {
		if st.goalWallActiveID != st.goalState.Goal.ID {
			st.goalWallActiveID = st.goalState.Goal.ID
			st.goalWallLastMs = now
		}
	} else {
		st.goalHasTurnBaseline = false
	}
	m.mu.Unlock()

	// Only walk the branch for a usage baseline when goal accounting is active.
	if goalAccounting {
		usage := m.readCurrentSessionUsage(ctx)
		m.mu.Lock()
		if st = m.sessions[sid]; st != nil && st.goalState != nil && st.goalState.Enabled {
			st.goalTurnBaseline = usage
			st.goalHasTurnBaseline = true
		}
		m.mu.Unlock()
	}
	return nil, nil
}

func (m *manager) onToolResult(ctx sdk.Context, data map[string]any) (any, error) {
	sid := strictSessionID(ctx)
	if sid == "" {
		return nil, nil
	}
	toolName, _ := data["toolName"].(string)
	isErr, _ := data["isError"].(bool)

	if toolName == "ask" && !isErr {
		m.mu.Lock()
		if st := m.sessions[sid]; st != nil {
			st.planAskUsedTurn = true
			st.planReminderCount = 0
			st.planAwaitingProgress = false
		}
		m.mu.Unlock()
	}

	m.recordPrewalkToolResult(sid, toolName, isErr, data)

	if toolName == goalToolName {
		m.flushGoalUsage(ctx, sid, false)
	} else {
		m.flushGoalUsage(ctx, sid, true)
	}
	return nil, nil
}

// onAgentBeforeSettle handles:
//  1. Plan-mode convergence reminder (up to PLAN_MODE_REMINDER_MAX = 3) when a
//     completed turn ends without calling `ask` or `propose`.
//  2. Goal-mode autonomous continuation when an active goal is open and making
//     progress.
//
// Skips both when `outcome != "completed"` (error / aborted), matching omp
// `agent-session.ts:13757-13759`.
func (m *manager) onAgentBeforeSettle(ctx sdk.Context, data map[string]any) (any, error) {
	sid := strictSessionID(ctx)
	if sid == "" {
		return nil, nil
	}
	m.flushGoalUsage(ctx, sid, false)

	// Respect boundary outcome: never inject reminders or continuations after
	// an aborted or errored turn.
	if outcome, _ := data["outcome"].(string); outcome != "" && outcome != "completed" {
		return nil, nil
	}

	m.mu.Lock()
	st := m.sessions[sid]
	if st == nil {
		m.mu.Unlock()
		return nil, nil
	}
	planOn := st.planEnabled
	planAsked := st.planAskUsedTurn
	planProposed := st.planProposeUsedTurn
	planAwaiting := st.planAwaitingProgress
	planRemCount := st.planReminderCount
	loopOn := st.loopEnabled
	goalState := cloneGoalState(st.goalState)
	suppressGoal := st.goalSuppressNext
	pendingCont := st.goalPendingContTurns
	m.mu.Unlock()

	// 1. Plan mode convergence: remind up to PLAN_MODE_REMINDER_MAX (3) times
	// when the turn ended without `ask` or `propose`.
	if planOn && !planAsked && !planProposed && !planAwaiting && planRemCount < planReminderMax {
		m.mu.Lock()
		if st = m.sessions[sid]; st != nil {
			st.planReminderCount++
			st.planAwaitingProgress = true
		}
		m.mu.Unlock()
		return appendBoundaryContinue(data, "plan-mode-reminder", renderPlanDecisionReminder(ctx)), nil
	}

	// 2. Goal mode auto-continuation (suppressed while loop or plan is active).
	if !planOn && !loopOn && goalState != nil && goalState.Enabled && goalState.Goal.Status == GoalStatusActive {
		if pendingCont > 0 {
			branch, _ := ctx.GetBranch()
			activity := GoalContinuationActivity(branch)
			m.mu.Lock()
			if st = m.sessions[sid]; st != nil {
				st.goalPendingContTurns--
				st.goalSuppressNext = activity == "" || activity == st.goalPrevActivity
				st.goalPrevActivity = activity
				suppressGoal = st.goalSuppressNext
			}
			m.mu.Unlock()
		}
		if !suppressGoal {
			m.mu.Lock()
			if st = m.sessions[sid]; st != nil {
				st.goalPendingContTurns++
			}
			m.mu.Unlock()
			return appendBoundaryContinue(data, "goal-continuation", RenderGoalPrompt("continuation", goalState.Goal)), nil
		}
	}

	return m.handlePreciseBeforeSettle(ctx, sid, data)
}

func appendBoundaryContinue(data map[string]any, customType, content string) map[string]any {
	entry := map[string]any{
		"type":       "custom_message",
		"customType": customType,
		"content":    content,
		"display":    false,
	}
	existing, _ := data["entries"].([]any)
	nextEntries := make([]any, 0, len(existing)+1)
	nextEntries = append(nextEntries, existing...)
	nextEntries = append(nextEntries, entry)
	return map[string]any{
		"entries":  nextEntries,
		"continue": true,
	}
}

// lastAssistantStopReason inspects `data["messages"]` from PiG's `agent_end`
// event (`{type, messages}` per `coding/extension/events.go:518-521`) and
// returns the `stopReason` of the last assistant message ("stop", "aborted",
// "error", "length", "toolUse", or "").
func lastAssistantStopReason(data map[string]any) string {
	rawMsgs, ok := data["messages"].([]any)
	if !ok {
		return ""
	}
	for i := len(rawMsgs) - 1; i >= 0; i-- {
		msg, ok := rawMsgs[i].(map[string]any)
		if !ok {
			continue
		}
		if role, _ := msg["role"].(string); role != "assistant" {
			continue
		}
		if reason, _ := msg["stopReason"].(string); reason != "" {
			return reason
		}
	}
	return ""
}

// onAgentEnd handles post-turn transitions:
//   - Opening the plan review dialog after `propose` succeeded (in non-command
//     context, offering context-preserving options + hint for `/plan-review`)
//   - Finalizing a completed goal (`mode == "exiting"`)
//   - Pausing an active goal on `stopReason == "aborted"` (Esc interrupt)
//   - Pausing an armed `/loop` on `stopReason == "aborted"` OR `"error"`, else
//     running the next `/loop` iteration after omp's 800 ms grace delay
//
// upstream: packages/coding-agent/src/modes/interactive-mode.ts:3151-3158
// upstream: packages/coding-agent/src/goals/runtime.ts:244-265
func (m *manager) onAgentEnd(ctx sdk.Context, data map[string]any) (any, error) {
	sid := strictSessionID(ctx)
	if sid == "" {
		return nil, nil
	}
	stopReason := lastAssistantStopReason(data)
	aborted := stopReason == "aborted"
	errored := stopReason == "error"

	m.flushGoalUsage(ctx, sid, false)

	m.mu.Lock()
	st := m.sessions[sid]
	if st == nil {
		m.mu.Unlock()
		return nil, nil
	}
	pendingReview := st.pendingPlanReview
	st.pendingPlanReview = nil
	goalExiting := st.goalState != nil && st.goalState.Mode == "exiting"
	goalActive := st.goalState != nil && st.goalState.Enabled && st.goalState.Goal.Status == GoalStatusActive
	if st.cleanseActive && st.cleanseCancel == nil {
		st.cleanseActive = false
	}
	m.mu.Unlock()

	if pendingReview != nil {
		if err := m.runPlanReviewDialog(ctx, sid, *pendingReview, false); err != nil {
			notifyError(ctx, fmt.Sprintf("Plan review failed: %v", err))
		}
		return nil, nil
	}

	if goalExiting {
		m.finalizeCompletedGoal(ctx, sid)
		return nil, nil
	}
	if aborted || errored {
		m.resetPreciseCorrections(sid)
		m.pauseLoop(ctx, sid)
		if aborted && goalActive {
			m.goalPause(ctx, sid)
			notifyInfo(ctx, "Goal mode paused.")
		}
		return nil, nil
	}
	if nextPrompt := m.maybeRunLoopIteration(ctx, sid); nextPrompt != "" {
		_ = ctx.SendUserMessage(nextPrompt, "followUp")
	}

	return m.handlePreciseBeforeSettle(ctx, sid, data)
}

// isEscapeInput reports whether data is one Escape key press, in legacy or
// Kitty form.
func isEscapeInput(data string) bool {
	legacy, ok := legacykeys.Data(data)
	return ok && legacy == "\x1b"
}
