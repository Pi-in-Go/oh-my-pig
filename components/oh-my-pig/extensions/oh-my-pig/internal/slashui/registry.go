package slashui

import (
	"slices"
	"strings"
)

// commandSpec holds omp 19.4.7's canonical metadata for a built-in slash command:
// its display order index (order), its icon glyph (icon), its aliases, and its
// omp static description (used for description-match ranking and fallback).
//
// upstream:
//   - packages/coding-agent/src/slash-commands/builtin-registry.ts
//   - packages/coding-agent/src/slash-commands/builtin-*.ts
//   - packages/tui/src/theme/data/symbols.json (unicode preset + commandIcons)
type commandSpec struct {
	name    string
	order   int
	icon    string
	aliases []string
	desc    string
}

// Default icons matching omp 19.4.7 symbols.json unicode preset.
// Built-in commands without a dedicated icon (and PiG-only builtins) use ""
// rather than omp's `cmd.action` ("❯", symbols.json:124), which collides with
// `nav.cursor` ("❯", symbols.json:15) and would render `❯ ❯  cmd` when selected.
const (
	iconSkill     = "✦"
	iconExtension = "🧩"
	iconPrompt    = "✎"
	iconAction    = ""
	iconMCP       = "🔌"
)

// ompOrder defines omp 19.4.7's slash command order and per-command icons.
// The top entries match the omp 19.4.7 interactive slash popup ordering (skill:,
// compact, session, tree, context, settings, resume, model, goal, fork),
// followed by the remaining entries from BUILTIN_SLASH_COMMAND_REGISTRY in
// builtin-registry.ts order.
var ompSpecs = []commandSpec{
	// Priority / top-of-popup commands matching omp 19.4.7 capture order:
	{name: "compact", icon: "🗜", desc: "Manually compact the session context"},
	{name: "session", icon: "🆔", desc: "Session management commands"},
	{name: "tree", icon: "🌳", desc: "Navigate session tree (switch branches)"},
	{name: "context", icon: "◫", desc: "Browse context usage and detailed content"},
	{name: "settings", icon: "🎛", desc: "Open settings menu"},
	{name: "resume", icon: "🕘", desc: "Resume a different session"},
	{name: "model", icon: "⬢", aliases: []string{"models"}, desc: "Switch model for this session"},
	{name: "goal", icon: "🎯", desc: "Toggle goal mode (persistent autonomous objective for this session)"},
	{name: "fork", icon: "⑂", desc: "Fork this session, or open it in a multiplexer pane or window"},

	// Remaining BUILTIN_MODE_SLASH_COMMANDS (builtin-modes.ts):
	{name: "security", icon: "🛡", desc: "Plan, run, inspect, import, and compare OMP-native security assessments"},
	{name: "setup", icon: "⚙", aliases: []string{"providers"}, desc: "Open provider setup"},
	{name: "plan", icon: "🗺", desc: "Toggle plan mode (agent plans before executing)"},
	{name: "plan-review", icon: "🗺", desc: "Re-open the plan review for the latest plan (plan mode only)"},
	{name: "vibe", icon: "∿", desc: "Toggle vibe mode (direct persistent fast/good worker sessions; read-only toolset)"},
	{name: "precise", icon: "⌖", desc: "Toggle precise mode (auto-continues when Jev detects cut corners)"},
	{name: "guided-goal", icon: "🧭", desc: "Have the agent interview you in chat, then set up goal mode"},
	{name: "loop", icon: "↻", desc: "Toggle loop mode. While enabled, the next prompt you send re-submits after every yield."},
	{name: "queue", icon: "📥", desc: "Queue a message for after the agent yields"},
	{name: "switch", icon: "⇄", desc: "Switch model for this session (same as alt+p); accepts fuzzy ids, provider/id, @role, :level, :speed"},
	{name: "fast", icon: "⚡", desc: "Toggle fast service (priority tier)"},
	{name: "ultrafast", icon: "🚀", desc: "Toggle Ultrafast service on supported OpenAI-family models"},
	{name: "slow", icon: "⚡", desc: "Toggle slow mode: flex tier on OpenAI/Google; on Anthropic, continue at low priority after the Claude session limit"},
	{name: "skillful", icon: "🧭", desc: "Toggle listing available skills in the system prompt (session only)"},
	{name: "extended-context", icon: "⤢", desc: "Toggle extended context windows"},
	{name: "text-tools", icon: "🧭", desc: "Dangerously allow the current model to call tools by writing them as text (saved per model)"},
	{name: "computer", icon: "🖥", desc: "Toggle computer use for this session"},
	{name: "ratchet", icon: "↻", desc: "Build (or reuse) an eval for an LLM flow, then hillclimb it"},
	{name: "prewalk", icon: "🏃", desc: "Arm, restart, or cancel a one-shot model handoff"},
	{name: "modelpreset", icon: "⬢", desc: "Save and switch model presets (role models + thinking level)"},
	{name: "sampling", icon: "⚡", desc: "Show or set sampling overrides for this session (provider support varies)"},
	{name: "effort", icon: "⚡", desc: "Set reasoning effort (thinking level, intelligence) for this session; shift+tab cycles levels"},

	// BUILTIN_COLLABORATION_SLASH_COMMANDS (builtin-collaboration.ts):
	{name: "advisor", icon: "👁", desc: "Toggle the advisor (a second model that reviews each turn and injects advice)"},
	{name: "export", icon: "📤", desc: "Export session to HTML file"},
	{name: "trace", icon: "📊", desc: "Open this session's trace in the stats dashboard"},
	{name: "dump", icon: "📋", desc: "Copy session transcript to clipboard"},
	{name: "share", icon: "↗", desc: "Share session via an encrypted link"},
	{name: "collab", icon: "📡", desc: "Share this session live via a relay"},
	{name: "join", icon: "⤵", desc: "Join a shared collab session"},
	{name: "leave", icon: "⤴", desc: "Leave the collab session"},
	{name: "browser", icon: "🌐", desc: "Toggle browser eval-prelude headless vs visible mode"},
	{name: "copy", icon: "⧉", desc: "Pick text or code from the conversation to copy"},
	{name: "open", icon: "🌐", desc: "Open the last link from the conversation in your browser (or pick one with /copy)"},

	// BUILTIN_SESSION_SLASH_COMMANDS (builtin-session.ts):
	{name: "secrets", icon: "🔒", desc: "Manage saved and session secrets (list, add, rm)"},
	{name: "schedule", icon: "🕘", desc: "Send a prompt later: after a duration, at a time, or when the agent yields"},
	{name: "todo", icon: "☑", desc: "View or modify the agent's todo list"},
	{name: "jobs", icon: "⚙", desc: "Show async background jobs status"},
	{name: "usage", icon: "⚡", desc: "Show provider usage and limits"},
	{name: "stats", icon: "📊", desc: "Launch the local stats dashboard"},
	{name: "changelog", icon: "📰", desc: "Show changelog entries"},
	{name: "hotkeys", icon: "⌨", desc: "Show all keyboard shortcuts"},
	{name: "tools", icon: "🛠", desc: "Show tools currently visible to the agent"},
	{name: "extensions", icon: "🧩", aliases: []string{"status"}, desc: "Open Extension Control Center dashboard"},
	{name: "agents", icon: "👥", desc: "Open the agents hub (per-agent model, prewalk, and advisor)"},
	{name: "git", icon: "⑂", desc: "Open the git UI (split diff viewer, staging, commit composer)"},
	{name: "local", icon: "✏", desc: "Open a session local:// file in $EDITOR (picker when no name given)"},
	{name: "hub", icon: "👥", aliases: []string{"subagents"}, desc: "Open the live Agent Hub (subagents, including finished ones)"},
	{name: "branch", icon: "⑂", aliases: []string{"rewind"}, desc: "Rewind to a previous message in a new session, keeping this one unchanged"},
	{name: "login", icon: "⤵", desc: "Login with OAuth provider"},
	{name: "logout", icon: "⤴", desc: "Logout from OAuth provider"},
	{name: "mcp", icon: "🔌", desc: "Manage MCP servers (add, list, remove, test)"},

	// BUILTIN_COMMIT_SLASH_COMMANDS (builtin-commit.ts):
	{name: "commit", icon: "⑂", desc: "Commit only the changes this agent and its subagents made"},

	// BUILTIN_LIFECYCLE_SLASH_COMMANDS (builtin-lifecycle.ts):
	{name: "ssh", icon: "🖥", desc: "Manage SSH hosts (add, list, remove)"},
	{name: "new", icon: "✚", desc: "Start a new session"},
	{name: "fresh", icon: "↻", desc: "Reset provider stream state without changing the local transcript"},
	{name: "clear", icon: "🧹", desc: "Clear the conversation context in place, keeping the session"},
	{name: "delete", icon: "🗑", desc: "Delete the current session and start a new one"},
	// `/reload` is the host's built-in; internal/modes registers the alias.
	{name: "reload", icon: "↻", aliases: []string{"refresh"}, desc: "Reload everything that reaches the context (prompt files, rules, skills, agents, commands, MCP)"},
	{name: "shake", icon: "📳", desc: "Drop heavy content from context (tool results, large blocks)"},
	{name: "handoff", icon: "➦", desc: "Compact in the background with a handoff summary (alias for /compact handoff)"},
	{name: "pin", icon: "📌", desc: "Pin or unpin a session at the top of the resume list"},
	{name: "unpin", icon: "📌", desc: "Unpin a session from the top of the resume list"},
	{name: "btw", icon: "❓", desc: "Ask a side question, or browse this session's BTW history"},
	{name: "tan", icon: "🚀", desc: "Run a full background agent on tangential work"},
	{name: "omfg", icon: "⚖", desc: "Forge a TTSR rule from a complaint to stop a recurring behavior"},
	{name: "cleanse", icon: "🩺", desc: "Detect and fix project diagnostics with weighted parallel subagents"},
	{name: "retry", icon: "🔁", desc: "Retry the last failed agent turn"},
	{name: "debug", icon: "🐛", desc: "Open debug tools selector"},
	{name: "memory", icon: "🧠", desc: "Inspect and operate memory maintenance"},
	{name: "rename", icon: "✏", desc: "Rename the current session (omit title to generate)"},
	{name: "move", icon: "📂", aliases: []string{"cd"}, desc: "Move the current session to a different directory"},
	{name: "wt", icon: "📂", aliases: []string{"worktree"}, desc: "Move this session into a new worktree, changes included"},
	{name: "add-dir", icon: "📁", desc: "Add a workspace directory to this session (multi-root)"},
	{name: "remove-dir", icon: "📁", desc: "Remove a workspace directory from this session"},
	{name: "dirs", icon: "", desc: "List this session's workspace directories"},
	{name: "exit", icon: "", desc: "Exit the application"},
	{name: "restart", icon: "↻", desc: "Restart omp with the same launch flags, resuming this session"},

	// BUILTIN_MARKETPLACE_SLASH_COMMANDS (builtin-marketplace.ts):
	{name: "marketplace", icon: "🛒", desc: "Manage marketplace plugin sources and installed plugins"},
	{name: "plugins", icon: "📦", aliases: []string{"plugin"}, desc: "View and manage installed plugins"},
	// Pre-19.8 name of /reload, still registered by internal/modes.
	{name: "reload-plugins", icon: "↻", desc: "Reload skills, commands and tools (old name; /reload reloads everything)"},

	// BUILTIN_SKILLS_SLASH_COMMANDS (builtin-skills.ts):
	{name: "skills", icon: "✦", desc: "Search, install, and update registry skills; review learned skills"},

	// BUILTIN_CONTROL_SLASH_COMMANDS (builtin-control.ts):
	{name: "force", icon: "🔨", aliases: []string{"force:"}, desc: "Force next turn to use a specific tool"},
	{name: "live", icon: "🎤", desc: "Start Codex-backed realtime voice mode"},
	{name: "record", icon: "📤", desc: "Start or stop recording this screen to a replayable file (omp play)"},
	{name: "pause", icon: "⏸", desc: "Freeze all agents (main, subagents, advisor) until resumed"},
	{name: "forget-approvals", icon: "🗑", desc: "Forget every file and folder approval Ask and remember has recorded"},
	{name: "quit", icon: "⏻", aliases: []string{"q"}, desc: "Quit the application"},

	// Bundled / extension commands that appear after builtins in omp (slash_end.txt):
	{name: "autoresearch", icon: iconExtension, desc: "Toggle builtin autoresearch mode, or pass off / clear, or a goal message."},
	{name: "green", icon: iconPrompt, desc: "Generate a prompt to iterate on CI failures until the branch is green (bundled)"},
	{name: "review", icon: iconPrompt, desc: "Launch interactive code review (bundled)"},
	{name: "annotate", icon: iconPrompt, desc: "Annotate a diff or text from a file, prompt, latest reply, or session (bundled)"},
	{name: "init", icon: iconPrompt, desc: "Generate AGENTS.md for current codebase"},
}

var (
	ompSpecByName  map[string]commandSpec
	ompAliasToSpec map[string]commandSpec
)

func init() {
	ompSpecByName = make(map[string]commandSpec, len(ompSpecs))
	ompAliasToSpec = make(map[string]commandSpec)
	for i := range ompSpecs {
		ompSpecs[i].order = i
		ompSpecByName[ompSpecs[i].name] = ompSpecs[i]
		for _, a := range ompSpecs[i].aliases {
			ompAliasToSpec[a] = ompSpecs[i]
		}
	}
}

// lookupSpec returns the omp commandSpec for name (exact or alias).
func lookupSpec(name string) (commandSpec, bool) {
	if s, ok := ompSpecByName[name]; ok {
		return s, true
	}
	if s, ok := ompAliasToSpec[name]; ok {
		return s, true
	}
	return commandSpec{}, false
}

// iconForCommand resolves the omp icon glyph for a command name and source.
func iconForCommand(name, source string) string {
	if strings.HasPrefix(name, skillNamespace) || name == skillNamespace {
		return iconSkill
	}
	if spec, ok := lookupSpec(name); ok && spec.icon != "" {
		return spec.icon
	}
	switch source {
	case "skill":
		return iconSkill
	case "prompt":
		return iconPrompt
	case "extension":
		return iconExtension
	default:
		return iconAction
	}
}

// canonicalOrder returns the sort key for a command name: omp's registry index
// for shared commands, or a stable sentinel after all omp commands for
// PiG-only / third-party commands.
// canonicalOrder returns the sort key for a command name: omp's registry index
// for primary omp commands, or a stable sentinel after all omp commands for
// PiG-only / third-party commands.
func canonicalOrder(name string) (int, bool) {
	if spec, ok := ompSpecByName[name]; ok {
		return spec.order, true
	}
	return len(ompSpecs), false
}

// isStandaloneAliasOfOmpPrimary reports whether name is an omp alias (like "cd",
// "rewind", "subagents", "q", "models", "providers", "worktree", "status",
// "plugin") registered as its own slash command alongside its primary.
func isStandaloneAliasOfOmpPrimary(name string) bool {
	if _, isPrimary := ompSpecByName[name]; isPrimary {
		return false
	}
	_, isAlias := ompAliasToSpec[name]
	return isAlias
}

// ompBuiltinNames returns all omp built-in command names in registry order (for tests/reporting).
func ompBuiltinNames() []string {
	out := make([]string, len(ompSpecs))
	for i, s := range ompSpecs {
		out[i] = s.name
	}
	return out
}

// isOmpAliasOf reports whether alias is a known omp alias for primary.
func isOmpAliasOf(alias, primary string) bool {
	spec, ok := ompSpecByName[primary]
	if !ok {
		return false
	}
	return slices.Contains(spec.aliases, alias)
}
