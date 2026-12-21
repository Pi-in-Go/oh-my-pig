package modes

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ansi"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/settings"
)

// Live omp-style `/settings` overlay backed strictly by PiG's sdk.SettingsManager
// and Context.ApplySetting(id, value). Covers every setting ID exposed by PiG's
// built-in SettingsSelectorComponent, including the warnings, notices, and
// model-thinking submenus.

type liveSettingRow struct {
	id      string
	section string
	label   string
	values  []string // cyclic values (booleans use "true"/"false")
	get     func() (string, error)
	set     func(string) error
	submenu func() *liveSettingsSubmenu
}

type liveSettingsSubmenu struct {
	title    string
	applyID  string // if set, passed to onApply(applyID, val) on change
	rows     []liveSettingRow
	selected int
}
type liveSettingsTab struct {
	id       string
	icon     string
	label    string
	sections []string
	rows     []liveSettingRow
}

type liveSettingsOverlay struct {
	theme     sdk.UITheme
	tabs      []liveSettingsTab
	tabIdx    int
	selected  int
	scroll    int
	maxRows   int
	heightFn  func() int
	onApply   func(id, value string) error
	activeSub *liveSettingsSubmenu
	status    string
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func parseBoolStr(s string) bool {
	return strings.EqualFold(strings.TrimSpace(s), "true")
}

// ompSettingRow creates a liveSettingRow backed by internal/settings (real
// config.yml read/write via settings.Any + settings.Set).
func ompSettingRow(ctx sdk.Context, id, section, label string, values []string) liveSettingRow {
	return liveSettingRow{
		id:      id,
		section: section,
		label:   label,
		values:  values,
		get: func() (string, error) {
			v := settings.Any(ctx, id)
			if v == nil {
				if len(values) > 0 {
					return values[0], nil
				}
				return "", nil
			}
			return fmt.Sprint(v), nil
		},
		set: func(v string) error {
			var typed any = v
			if len(values) == 2 && ((values[0] == "true" && values[1] == "false") || (values[0] == "false" && values[1] == "true")) {
				typed = parseBoolStr(v)
			} else if n, err := strconv.Atoi(v); err == nil {
				typed = n
			}
			return settings.Set(ctx, id, typed, true)
		},
	}
}

// buildLiveSettingsTabs constructs omp's 10 settings tabs containing ONLY rows
// backed by either PiG's sdk.SettingsManager or oh-my-pig's internal/settings.
func buildLiveSettingsTabs(sm sdk.SettingsManager, availableModels ...string) []liveSettingsTab {
	return buildLiveSettingsTabsWithContext(sdk.Context{}, sm, availableModels...)
}

func buildLiveSettingsTabsWithContext(ctx sdk.Context, sm sdk.SettingsManager, availableModels ...string) []liveSettingsTab {
	return []liveSettingsTab{
		{
			id:       "appearance",
			icon:     "🎨",
			label:    "Appearance",
			sections: []string{"Theme", "Composer", "Status Line", "Display", "Images"},
			rows: []liveSettingRow{
				{
					id: "theme", section: "Theme", label: "Theme",
					values: []string{"titanium", "dark", "light"},
					get: func() (string, error) {
						v, err := sm.GetTheme()
						if err != nil || v == nil {
							return "", err
						}
						return *v, nil
					},
					set: func(v string) error { return sm.SetTheme(v) },
				},
				ompSettingRow(ctx, "composer.shape", "Composer", "Composer Shape", []string{"band", "box", "claude", "pi", "borderless", "rule", "field", "rail"}),
				ompSettingRow(ctx, "statusLine.preset", "Status Line", "Status Line Preset", []string{"default", "minimal", "compact", "full", "nerd", "ascii", "custom"}),
				ompSettingRow(ctx, "statusLine.separator", "Status Line", "Status Line Separator", []string{"powerline-thin", "powerline", "slash", "pipe", "block", "none", "ascii"}),
				ompSettingRow(ctx, "statusLine.contextLine", "Status Line", "Context-Reactive Line", []string{"embedded", "off", "percentage", "annotated"}),
				ompSettingRow(ctx, "statusLine.sessionAccent", "Status Line", "Session Accent", []string{"true", "false"}),
				ompSettingRow(ctx, "statusLine.transparent", "Status Line", "Transparent Status Line", []string{"false", "true"}),
				ompSettingRow(ctx, "statusLine.compactThinkingLevel", "Status Line", "Compact Thinking Level", []string{"true", "false"}),
				ompSettingRow(ctx, "statusLine.showHookStatus", "Status Line", "Show Hook Status", []string{"true", "false"}),
				{
					id: "tui-mode", section: "Display", label: "TUI Mode",
					values: []string{"regular", "fullscreen"},
					get:    func() (string, error) { return sm.GetTuiMode() },
					set:    func(v string) error { return sm.SetTuiMode(v) },
				},
				{
					id: "show-hardware-cursor", section: "Display", label: "Show Hardware Cursor",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetShowHardwareCursor()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetShowHardwareCursor(parseBoolStr(v)) },
				},
				{
					id: "editor-padding", section: "Display", label: "Editor Padding",
					values: []string{"0", "1", "2", "3"},
					get: func() (string, error) {
						v, err := sm.GetEditorPaddingX()
						return strconv.Itoa(v), err
					},
					set: func(v string) error {
						n, err := strconv.Atoi(v)
						if err != nil {
							return err
						}
						return sm.SetEditorPaddingX(n)
					},
				},
				{
					id: "output-padding", section: "Display", label: "Output Padding",
					values: []string{"0", "1"},
					get: func() (string, error) {
						v, err := sm.GetOutputPad()
						return strconv.Itoa(v), err
					},
					set: func(v string) error {
						n, err := strconv.Atoi(v)
						if err != nil {
							return err
						}
						return sm.SetOutputPad(n)
					},
				},
				{
					id: "autocomplete-max-visible", section: "Display", label: "Autocomplete Max Items",
					values: []string{"3", "5", "7", "10", "15", "20"},
					get: func() (string, error) {
						v, err := sm.GetAutocompleteMaxVisible()
						return strconv.Itoa(v), err
					},
					set: func(v string) error {
						n, err := strconv.Atoi(v)
						if err != nil {
							return err
						}
						return sm.SetAutocompleteMaxVisible(n)
					},
				},
				{
					id: "clear-on-shrink", section: "Display", label: "Clear on Shrink",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetClearOnShrink()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetClearOnShrink(parseBoolStr(v)) },
				},
				{
					id: "terminal-progress", section: "Display", label: "Terminal Progress",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetShowTerminalProgress()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetShowTerminalProgress(parseBoolStr(v)) },
				},
				{
					id: "mermaid-rendering", section: "Display", label: "Mermaid Diagrams",
					values: []string{"off", "final", "streaming"},
					get:    func() (string, error) { return sm.GetMermaidRenderingMode() },
					set:    func(v string) error { return sm.SetMermaidRenderingMode(v) },
				},
				{
					id: "fullscreen-exit-output", section: "Display", label: "Fullscreen Exit Output",
					values: []string{"transcript", "resume-hint"},
					get:    func() (string, error) { return sm.GetFullscreenExitOutput() },
					set:    func(v string) error { return sm.SetFullscreenExitOutput(v) },
				},
				{
					id: "fullscreen-scrollbar", section: "Display", label: "Fullscreen Scrollbar",
					values: []string{"auto", "always", "hidden"},
					get:    func() (string, error) { return sm.GetFullscreenScrollbar() },
					set:    func(v string) error { return sm.SetFullscreenScrollbar(v) },
				},
				{
					id: "fullscreen-copy-on-select", section: "Display", label: "Fullscreen Copy on Select",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetFullscreenCopyOnSelect()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetFullscreenCopyOnSelect(parseBoolStr(v)) },
				},
				{
					id: "fullscreen-wheel-scroll-lines", section: "Display", label: "Fullscreen Wheel Scrolling",
					values: []string{"auto", "1", "2", "3", "5"},
					get: func() (string, error) {
						v, err := sm.GetFullscreenWheelScrollLines()
						if err != nil || v == nil {
							return "auto", err
						}
						return fmt.Sprint(v), nil
					},
					set: func(v string) error {
						if v == "auto" {
							return sm.SetFullscreenWheelScrollLines("auto")
						}
						n, err := strconv.Atoi(v)
						if err != nil {
							return err
						}
						return sm.SetFullscreenWheelScrollLines(n)
					},
				},
				{
					id: "show-images", section: "Images", label: "Show Images",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetShowImages()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetShowImages(parseBoolStr(v)) },
				},
				{
					id: "image-width-cells", section: "Images", label: "Image Width",
					values: []string{"60", "80", "120"},
					get: func() (string, error) {
						v, err := sm.GetImageWidthCells()
						return strconv.Itoa(v), err
					},
					set: func(v string) error {
						n, err := strconv.Atoi(v)
						if err != nil {
							return err
						}
						return sm.SetImageWidthCells(n)
					},
				},
				{
					id: "auto-resize-images", section: "Images", label: "Auto-Resize Images",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetImageAutoResize()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetImageAutoResize(parseBoolStr(v)) },
				},
				{
					id: "block-images", section: "Images", label: "Block Images",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetBlockImages()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetBlockImages(parseBoolStr(v)) },
				},
			},
		},
		{
			id:       "model",
			icon:     "🤖",
			label:    "Model",
			sections: []string{"Thinking", "Sampling", "Retry & Fallback", "Advisor", "Prewalk"},
			rows: []liveSettingRow{
				{
					id: "default-thinking-level", section: "Thinking", label: "Thinking Level",
					values: []string{"off", "minimal", "low", "medium", "high", "xhigh"},
					get: func() (string, error) {
						v, err := sm.GetDefaultThinkingLevel()
						if err != nil || v == nil {
							return "", err
						}
						return *v, nil
					},
					set: func(v string) error { return sm.SetDefaultThinkingLevel(v) },
				},
				{
					id: "model-thinking", section: "Thinking", label: "Default Thinking Level per Model",
					get: func() (string, error) {
						m, err := sm.GetAllModelThinkingLevels()
						if err != nil {
							return "none", err
						}
						if len(m) == 0 {
							return "none", nil
						}
						return fmt.Sprintf("%d configured", len(m)), nil
					},
					submenu: func() *liveSettingsSubmenu {
						return buildModelThinkingSubmenu(sm, availableModels)
					},
				},
				{
					id: "hide-thinking", section: "Thinking", label: "Hide Thinking Blocks",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetHideThinkingBlock()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetHideThinkingBlock(parseBoolStr(v)) },
				},
				ompSettingRow(ctx, "model.loopGuard.enabled", "Thinking", "Loop Guard", []string{"true", "false"}),
				ompSettingRow(ctx, "providers.autoThinkingMaxEffort", "Thinking", "Auto Thinking Ceiling", []string{"xhigh", "max"}),
				ompSettingRow(ctx, "tier.openai", "Sampling", "Service Tier — OpenAI", []string{"none", "auto", "default", "flex", "scale", "priority", "ultrafast"}),
				ompSettingRow(ctx, "tier.anthropic", "Sampling", "Service Tier — Anthropic", []string{"none", "priority"}),
				ompSettingRow(ctx, "tier.google", "Sampling", "Service Tier — Google", []string{"none", "flex", "priority"}),
				{
					id: "retry-enabled", section: "Retry & Fallback", label: "Auto-Retry Enabled",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetRetryEnabled()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetRetryEnabled(parseBoolStr(v)) },
				},
				ompSettingRow(ctx, "advisor.enabled", "Advisor", "Enable Advisor", []string{"false", "true"}),
				ompSettingRow(ctx, "advisor.reviewMode", "Advisor", "Advisor Review Mode", []string{"turn", "agent-end"}),
				ompSettingRow(ctx, "prewalk.enabled", "Prewalk", "Enable Prewalk", []string{"false", "true"}),
			},
		},
		{
			id:       "interaction",
			icon:     "⌨️",
			label:    "Interaction",
			sections: []string{"Input", "Approvals", "Notifications", "Magic Keywords", "Startup & Updates", "Skills"},
			rows: []liveSettingRow{
				{
					id: "steering-mode", section: "Input", label: "Steering Mode",
					values: []string{"one-at-a-time", "all"},
					get:    func() (string, error) { return sm.GetSteeringMode() },
					set:    func(v string) error { return sm.SetSteeringMode(v) },
				},
				{
					id: "follow-up-mode", section: "Input", label: "Follow-Up Mode",
					values: []string{"one-at-a-time", "all"},
					get:    func() (string, error) { return sm.GetFollowUpMode() },
					set:    func(v string) error { return sm.SetFollowUpMode(v) },
				},
				{
					id: "double-escape-action", section: "Input", label: "Double-Escape Action",
					values: []string{"tree", "fork", "none"},
					get:    func() (string, error) { return sm.GetDoubleEscapeAction() },
					set:    func(v string) error { return sm.SetDoubleEscapeAction(v) },
				},
				{
					id: "tree-filter-mode", section: "Input", label: "Tree Filter Mode",
					values: []string{"default", "no-tools", "user-only", "labeled-only", "all"},
					get:    func() (string, error) { return sm.GetTreeFilterMode() },
					set:    func(v string) error { return sm.SetTreeFilterMode(v) },
				},
				{
					id: "mask-secret-input", section: "Input", label: "Mask Secret Input",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetMaskSecretInput()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetMaskSecretInput(parseBoolStr(v)) },
				},
				ompSettingRow(ctx, "tools.approvalMode", "Approvals", "Tool Approval", []string{"yolo", "write", "always-ask-cached", "always-ask"}),
				ompSettingRow(ctx, "toolInterceptor.enabled", "Approvals", "Tool Interceptor", []string{"true", "false"}),
				ompSettingRow(ctx, "completion.notify", "Notifications", "Completion Notification", []string{"off", "on"}),
				ompSettingRow(ctx, "error.notify", "Notifications", "Error Notification", []string{"off", "on"}),
				ompSettingRow(ctx, "ask.notify", "Notifications", "Ask Notification", []string{"off", "on"}),
				ompSettingRow(ctx, "magicKeywords.enabled", "Magic Keywords", "Magic Keywords", []string{"true", "false"}),
				{
					id: "quiet-startup", section: "Startup & Updates", label: "Quiet Startup",
					values: []string{"true", "header", "false"},
					get: func() (string, error) {
						v, err := sm.GetQuietStartup()
						return fmt.Sprint(v), err
					},
					set: func(v string) error {
						switch v {
						case "true":
							return sm.SetQuietStartup(true)
						case "false":
							return sm.SetQuietStartup(false)
						default:
							return sm.SetQuietStartup(v)
						}
					},
				},
				{
					id: "collapse-changelog", section: "Startup & Updates", label: "Collapse Changelog",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetCollapseChangelog()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetCollapseChangelog(parseBoolStr(v)) },
				},
				{
					id: "default-project-trust", section: "Startup & Updates", label: "Default Project Trust",
					values: []string{"ask", "trust", "untrust"},
					get:    func() (string, error) { return sm.GetDefaultProjectTrust() },
					set:    func(v string) error { return sm.SetDefaultProjectTrust(v) },
				},
				{
					id: "warnings", section: "Startup & Updates", label: "Warnings",
					get: func() (string, error) { return "configure", nil },
					submenu: func() *liveSettingsSubmenu {
						return buildWarningsSubmenu(sm)
					},
				},
				{
					id: "notices", section: "Startup & Updates", label: "Notices",
					get: func() (string, error) { return "configure", nil },
					submenu: func() *liveSettingsSubmenu {
						return buildNoticesSubmenu(sm)
					},
				},
				{
					id: "skill-commands", section: "Skills", label: "Skill Commands",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetEnableSkillCommands()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetEnableSkillCommands(parseBoolStr(v)) },
				},
			},
		},
		{
			id:       "context",
			icon:     "📋",
			label:    "Context",
			sections: []string{"Compaction"},
			rows: []liveSettingRow{
				{
					id: "autocompact", section: "Compaction", label: "Auto-Compact",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetCompactionEnabled()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetCompactionEnabled(parseBoolStr(v)) },
				},
				ompSettingRow(ctx, "contextPromotion.enabled", "General", "Auto-Promote Context", []string{"true", "false"}),
				ompSettingRow(ctx, "compaction.midTurnEnabled", "Compaction", "Mid-Turn Compaction", []string{"true", "false"}),
				ompSettingRow(ctx, "compaction.asyncEnabled", "Compaction", "Async Compaction", []string{"true", "false"}),
				ompSettingRow(ctx, "compaction.supersedeReads", "Compaction", "Supersede Stale Reads", []string{"true", "false"}),
				ompSettingRow(ctx, "ttsr.builtinRules", "Rules (TTSR)", "Built-in Rules", []string{"true", "false"}),
				ompSettingRow(ctx, "snapcompact.systemPrompt", "Experimental", "Snapcompact System Prompt", []string{"none", "agents-md", "all"}),
				ompSettingRow(ctx, "snapcompact.toolResults", "Experimental", "Snapcompact Tool Results", []string{"false", "true"}),
			},
		},
		{
			id:       "memory",
			icon:     "🧠",
			label:    "Memory",
			sections: []string{"General", "Auto-Learn", "Hindsight", "Mnemopi"},
			rows: []liveSettingRow{
				ompSettingRow(ctx, "memory.backend", "General", "Memory Backend", []string{"off", "local", "hindsight", "mnemopi", "sharpshooter"}),
				ompSettingRow(ctx, "autolearn.enabled", "Auto-Learn", "Auto-Learn (experimental)", []string{"false", "true"}),
				ompSettingRow(ctx, "autolearn.autoContinue", "Auto-Learn", "Auto-run capture at stop", []string{"false", "true"}),
				ompSettingRow(ctx, "hindsight.globalScope", "Hindsight", "Hindsight Global Scope", []string{"false", "true"}),
				ompSettingRow(ctx, "hindsight.mentalModelsEnabled", "Hindsight", "Hindsight Mental Models", []string{"false", "true"}),
				ompSettingRow(ctx, "mnemopi.scoping", "Mnemopi", "Mnemopi Scoping", []string{"per-project", "global", "per-project-tagged"}),
				ompSettingRow(ctx, "mnemopi.noEmbeddings", "Mnemopi", "Mnemopi Disable Embeddings", []string{"false", "true"}),
			},
		},
		{
			id:       "files",
			icon:     "📁",
			label:    "Files",
			sections: []string{"Editing", "Reading", "LSP"},
			rows: []liveSettingRow{
				ompSettingRow(ctx, "edit.mode", "Editing", "Edit Mode", []string{"hashline", "apply_patch", "patch", "replace", "sloppy", "magic", "none"}),
				ompSettingRow(ctx, "edit.fuzzyMatch", "Editing", "Fuzzy Match", []string{"true", "false"}),
				ompSettingRow(ctx, "edit.blockAutoGenerated", "Editing", "Block Auto-Generated Files", []string{"true", "false"}),
				ompSettingRow(ctx, "edit.enforceSeenLines", "Editing", "Enforce Seen-Line Guard", []string{"true", "false"}),
				ompSettingRow(ctx, "read.toolResultPreview", "Reading", "Inline Read Previews", []string{"true", "false"}),
				ompSettingRow(ctx, "lsp.enabled", "LSP", "LSP", []string{"true", "false"}),
				ompSettingRow(ctx, "lsp.lazy", "LSP", "Lazy LSP Startup", []string{"true", "false"}),
				ompSettingRow(ctx, "lsp.formatOnWrite", "LSP", "Format on Write", []string{"false", "true"}),
				ompSettingRow(ctx, "lsp.diagnosticsOnWrite", "LSP", "Diagnostics on Write", []string{"true", "false"}),
				ompSettingRow(ctx, "lsp.diagnosticsOnEdit", "LSP", "Diagnostics on Edit", []string{"false", "true"}),
			},
		},
		{
			id:       "shell",
			icon:     "💻",
			label:    "Shell",
			sections: []string{"Bash", "Eval & Runtimes"},
			rows: []liveSettingRow{
				ompSettingRow(ctx, "bash.allowCompoundCommands", "Bash", "Allow Compound Commands", []string{"false", "true"}),
				ompSettingRow(ctx, "bash.autoBackground.enabled", "Bash", "Bash Auto-Background", []string{"true", "false"}),
				ompSettingRow(ctx, "bash.gitGuard", "Bash", "Git Guard", []string{"true", "false"}),
				ompSettingRow(ctx, "bashInterceptor.enabled", "Bash", "Bash Interceptor", []string{"true", "false"}),
				ompSettingRow(ctx, "bash.direnv", "Bash", "direnv Auto-Load", []string{"auto", "off"}),
				ompSettingRow(ctx, "eval.py", "Eval & Runtimes", "Python Eval Backend", []string{"true", "false"}),
				ompSettingRow(ctx, "eval.js", "Eval & Runtimes", "JavaScript Eval Backend", []string{"true", "false"}),
				ompSettingRow(ctx, "eval.tools.enabled", "Eval & Runtimes", "Eval-Defined Tools", []string{"true", "false"}),
				ompSettingRow(ctx, "eval.autoBackground.enabled", "Eval & Runtimes", "Eval Auto-Background", []string{"true", "false"}),
				ompSettingRow(ctx, "python.kernelMode", "Eval & Runtimes", "Python Kernel Mode", []string{"session", "per-call"}),
			},
		},
		{
			id:       "tools",
			icon:     "🔧",
			label:    "Tools",
			sections: []string{"Available Tools", "Todos", "Output Limits"},
			rows: []liveSettingRow{
				ompSettingRow(ctx, "todo.enabled", "Available Tools", "Todos", []string{"true", "false"}),
				ompSettingRow(ctx, "glob.enabled", "Available Tools", "Glob", []string{"true", "false"}),
				ompSettingRow(ctx, "grep.enabled", "Available Tools", "Grep", []string{"true", "false"}),
				ompSettingRow(ctx, "astGrep.enabled", "Available Tools", "AST Grep", []string{"true", "false"}),
				ompSettingRow(ctx, "astEdit.enabled", "Available Tools", "AST Edit", []string{"true", "false"}),
				ompSettingRow(ctx, "find.enabled", "Available Tools", "Find (semantic grep)", []string{"auto", "on", "off"}),
				ompSettingRow(ctx, "debug.enabled", "Available Tools", "Debug", []string{"true", "false"}),
				ompSettingRow(ctx, "launch.enabled", "Available Tools", "Services", []string{"true", "false"}),
				ompSettingRow(ctx, "todo.reminders", "Todos", "Todo Reminders", []string{"true", "false"}),
				ompSettingRow(ctx, "todo.midRunNudges", "Todos", "Mid-Run Todo Nudges", []string{"backoff", "off", "capped"}),
				ompSettingRow(ctx, "todo.eager", "Todos", "Create Todos Automatically", []string{"default", "preferred", "always"}),
			},
		},
		{
			id:       "tasks",
			icon:     "📦",
			label:    "Tasks",
			sections: []string{"Modes", "Subagents", "Isolation"},
			rows: []liveSettingRow{
				ompSettingRow(ctx, "goal.enabled", "Modes", "Goal Mode", []string{"true", "false"}),
				ompSettingRow(ctx, "plan.enabled", "Modes", "Plan Mode", []string{"true", "false"}),
				ompSettingRow(ctx, "plan.defaultOnStartup", "Modes", "Start in Plan Mode", []string{"false", "true"}),
				ompSettingRow(ctx, "plan.autosave", "Modes", "Autosave Plans", []string{"true", "false"}),
				ompSettingRow(ctx, "task.batch", "Subagents", "Batch Task Calls", []string{"true", "false"}),
				ompSettingRow(ctx, "task.steps", "Subagents", "Sequential Task Steps", []string{"true", "false"}),
				ompSettingRow(ctx, "task.structured", "Subagents", "Structured Task Results", []string{"true", "false"}),
				ompSettingRow(ctx, "task.enableEffort", "Subagents", "Per-Task Effort", []string{"true", "false"}),
				ompSettingRow(ctx, "task.perCallModel", "Subagents", "Per-Call Model", []string{"off", "eval", "on"}),
				ompSettingRow(ctx, "task.isolation.enabled", "Isolation", "Allow Isolated Subagents", []string{"true", "false"}),
				ompSettingRow(ctx, "task.isolation.merge", "Isolation", "Isolation Merge Strategy", []string{"patch", "branch"}),
			},
		},
		{
			id:       "providers",
			icon:     "🌐",
			label:    "Providers",
			sections: []string{"Services", "Protocol", "Timeouts", "Privacy"},
			rows: []liveSettingRow{
				ompSettingRow(ctx, "exa.enabled", "Services", "Exa", []string{"true", "false"}),
				ompSettingRow(ctx, "exa.searchMode", "Services", "Exa Search Mode", []string{"lite", "full"}),
				ompSettingRow(ctx, "providers.webKeyless", "Services", "Keyless Web Services", []string{"true", "false"}),
				{
					id: "transport", section: "Protocol", label: "Transport",
					values: []string{"sse", "websocket", "websocket-cached", "auto"},
					get:    func() (string, error) { return sm.GetTransport() },
					set:    func(v string) error { return sm.SetTransport(v) },
				},
				{
					id: "cache-warming-mode", section: "Protocol", label: "Cache Warming",
					values: []string{"off", "streaming", "idle"},
					get:    func() (string, error) { return sm.GetCacheWarmingMode() },
					set:    func(v string) error { return sm.SetCacheWarmingMode(v) },
				},
				{
					id: "http-idle-timeout", section: "Timeouts", label: "HTTP Idle Timeout (ms)",
					values: []string{"0", "30000", "60000", "120000", "300000"},
					get: func() (string, error) {
						v, err := sm.GetHttpIdleTimeoutMs()
						return strconv.FormatFloat(v, 'f', 0, 64), err
					},
					set: func(v string) error {
						f, err := strconv.ParseFloat(v, 64)
						if err != nil {
							return err
						}
						return sm.SetHttpIdleTimeoutMs(f)
					},
				},
				ompSettingRow(ctx, "secrets.enabled", "Privacy", "Hide Secrets", []string{"auto", "on", "off"}),
				{
					id: "enable-analytics", section: "Privacy", label: "Enable Analytics",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetEnableAnalytics()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetEnableAnalytics(parseBoolStr(v)) },
				},
			},
		},
	}
}

func newLiveSettingsOverlay(theme sdk.UITheme, tabs []liveSettingsTab) *liveSettingsOverlay {
	return &liveSettingsOverlay{
		theme:   theme,
		tabs:    tabs,
		maxRows: overlayDefaultMaxRows,
	}
}

func (o *liveSettingsOverlay) Render(width int) []string {
	if width < 20 || len(o.tabs) == 0 {
		return []string{"Settings"}
	}
	inner := width - 4
	tab := o.tabs[o.tabIdx]
	if o.selected >= len(tab.rows) {
		o.selected = max(0, len(tab.rows)-1)
	}

	var tabParts []string
	usedW := 0
	for i, t := range o.tabs {
		full := fmt.Sprintf(" %s %s ", t.icon, t.label)
		compact := fmt.Sprintf(" %s ", t.icon)
		piece := full
		if i > o.tabIdx+4 && usedW+tui.VisibleWidth(full) > inner-16 {
			piece = compact
		}
		usedW += tui.VisibleWidth(piece) + 2
		if i == o.tabIdx {
			piece = ansi.Bold(o.theme, ansi.Fg(o.theme, "accent", piece))
		} else {
			piece = ansi.Fg(o.theme, "muted", piece)
		}
		tabParts = append(tabParts, piece)
	}
	tabLine := strings.Join(tabParts, "  ")

	sideW := 20
	bodyW := max(10, width-sideW-7)
	bodyH := max(1, resolveOverlayRows(o.heightFn, o.maxRows)-6)

	curSec := ""
	if len(tab.rows) > 0 && o.selected < len(tab.rows) {
		curSec = tab.rows[o.selected].section
	}
	sideRows := make([]string, 0, bodyH)
	for _, s := range tab.sections {
		lbl := "  " + s
		if s == curSec {
			lbl = ansi.Bold(o.theme, ansi.Fg(o.theme, "accent", lbl))
		} else {
			lbl = ansi.Fg(o.theme, "muted", lbl)
		}
		sideRows = append(sideRows, lbl)
	}
	for len(sideRows) < bodyH {
		sideRows = append(sideRows, "")
	}

	var disp []string
	selDispIdx := 0
	if o.activeSub != nil {
		disp = append(disp, "  "+ansi.Bold(o.theme, o.activeSub.title))
		for i, r := range o.activeSub.rows {
			if i == o.activeSub.selected {
				selDispIdx = len(disp)
			}
			ptr := "  "
			if i == o.activeSub.selected {
				ptr = ansi.Fg(o.theme, "accent", "❯ ")
			}
			val, _ := r.get()
			lbl := r.label
			if i == o.activeSub.selected {
				lbl = ansi.Fg(o.theme, "accent", lbl)
				val = ansi.Fg(o.theme, "accent", val)
			} else {
				val = ansi.Fg(o.theme, "muted", val)
			}
			pad := strings.Repeat(" ", max(1, 32-tui.VisibleWidth(r.label)))
			disp = append(disp, ptr+lbl+pad+val)
		}
	} else {
		lastSec := ""
		for i, r := range tab.rows {
			if r.section != lastSec {
				lastSec = r.section
				disp = append(disp, "  "+ansi.Bold(o.theme, r.section))
			}
			if i == o.selected {
				selDispIdx = len(disp)
			}
			ptr := "  "
			if i == o.selected {
				ptr = ansi.Fg(o.theme, "accent", "❯ ")
			}
			val, _ := r.get()
			lbl := r.label
			if i == o.selected {
				lbl = ansi.Fg(o.theme, "accent", lbl)
				val = ansi.Fg(o.theme, "accent", val)
			} else {
				val = ansi.Fg(o.theme, "muted", val)
			}
			pad := strings.Repeat(" ", max(1, 32-tui.VisibleWidth(r.label)))
			disp = append(disp, ptr+lbl+pad+val)
		}
	}
	overflow := len(disp) > bodyH
	start, end := overlayScrollWindow(len(disp), selDispIdx, bodyH, o.scroll)
	o.scroll = start
	var bar []string
	rowW := bodyW
	if overflow {
		rowW = bodyW - 1
		bar = overlayScrollbar(o.theme, len(disp), start, bodyH, end-start, "dim")
	}
	bodyRows := make([]string, 0, bodyH)
	for i := start; i < end; i++ {
		line := disp[i]
		if overflow {
			fit := truncateVisiblePlain(line, rowW)
			pad := strings.Repeat(" ", max(0, rowW-tui.VisibleWidth(fit)))
			line = fit + pad + bar[i-start]
		}
		bodyRows = append(bodyRows, line)
	}
	for len(bodyRows) < bodyH {
		bodyRows = append(bodyRows, "")
	}

	hint := "←/→ tabs · ↑/↓ navigate · ⏎ cycle value · ⎋ close"
	if o.activeSub != nil {
		hint = "↑/↓ navigate · ⏎ toggle/cycle · ⎋ back"
	}
	if o.status != "" {
		hint = o.status
	}
	leftPaneW := sideW + 2
	rightPaneW := bodyW + 2
	out := make([]string, 0, bodyH+6)
	out = append(out, overlayBoxTop(o.theme, width, "Settings"))
	out = append(out, overlayBoxRow(o.theme, width, tabLine))
	out = append(out, overlayBoxRule(o.theme, width))
	for i := range bodyH {
		out = append(out, overlayBoxRowSplit(o.theme, leftPaneW, rightPaneW, sideRows[i], bodyRows[i]))
	}
	out = append(out, overlayBoxRule(o.theme, width))
	out = append(out, overlayBoxRow(o.theme, width, ansi.Fg(o.theme, "dim", hint)))
	out = append(out, tui.CursorMarker+overlayBoxBottom(o.theme, width))
	return out
}

func (o *liveSettingsOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	if len(o.tabs) == 0 {
		if data == "\x1b" || data == "\x03" {
			return sdk.RemoteComponentResult{Done: true}, nil
		}
		return sdk.RemoteComponentResult{}, nil
	}
	if o.activeSub != nil {
		sub := o.activeSub
		sn := len(sub.rows)
		switch data {
		case "\x1b", "\x03":
			o.activeSub = nil
			o.status = ""
			return sdk.RemoteComponentResult{}, nil
		case "\x1b[B", "j":
			if sn > 0 {
				sub.selected = min(sn-1, sub.selected+1)
			}
		case "\x1b[A", "k":
			if sn > 0 {
				sub.selected = max(0, sub.selected-1)
			}
		case "\r", "\n", " ":
			if sn > 0 && sub.selected < sn {
				r := sub.rows[sub.selected]
				if len(r.values) > 0 {
					cur, err := r.get()
					if err != nil {
						o.status = err.Error()
						return sdk.RemoteComponentResult{}, nil
					}
					next := r.values[0]
					for i, v := range r.values {
						if v == cur {
							next = r.values[(i+1)%len(r.values)]
							break
						}
					}
					if err := r.set(next); err != nil {
						o.status = err.Error()
						return sdk.RemoteComponentResult{}, nil
					}
					if o.onApply != nil && sub.applyID != "" {
						_ = o.onApply(sub.applyID, next)
					}
					o.status = fmt.Sprintf("%s = %s", r.label, next)
				}
			}
		}
		return sdk.RemoteComponentResult{}, nil
	}

	tab := o.tabs[o.tabIdx]
	n := len(tab.rows)
	switch data {
	case "\x1b", "\x03":
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\x1b[C", "\t":
		o.tabIdx = (o.tabIdx + 1) % len(o.tabs)
		o.selected = 0
		o.scroll = 0
		o.status = ""
	case "\x1b[D", "\x1b[Z":
		o.tabIdx = (o.tabIdx - 1 + len(o.tabs)) % len(o.tabs)
		o.selected = 0
		o.scroll = 0
		o.status = ""
	case "\x1b[B", "j":
		if n > 0 {
			o.selected = min(n-1, o.selected+1)
		}
	case "\x1b[A", "k":
		if n > 0 {
			o.selected = max(0, o.selected-1)
		}
	case "\x1b[6~":
		if n > 0 {
			o.selected = min(n-1, o.selected+10)
		}
	case "\x1b[5~":
		if n > 0 {
			o.selected = max(0, o.selected-10)
		}
	case "\x1b[H", "\x1b[1~":
		o.selected = 0
		o.scroll = 0
	case "\x1b[F", "\x1b[4~":
		if n > 0 {
			o.selected = n - 1
		}
	case "\r", "\n", " ":
		if n > 0 && o.selected < n {
			r := tab.rows[o.selected]
			if r.submenu != nil {
				o.activeSub = r.submenu()
				o.status = ""
				return sdk.RemoteComponentResult{}, nil
			}
			if len(r.values) > 0 {
				cur, err := r.get()
				if err != nil {
					o.status = err.Error()
					return sdk.RemoteComponentResult{}, nil
				}
				next := r.values[0]
				for i, v := range r.values {
					if v == cur {
						next = r.values[(i+1)%len(r.values)]
						break
					}
				}
				if err := r.set(next); err != nil {
					o.status = err.Error()
					return sdk.RemoteComponentResult{}, nil
				}
				if o.onApply != nil {
					if err := o.onApply(r.id, next); err != nil {
						o.status = err.Error()
						return sdk.RemoteComponentResult{}, nil
					}
				}
				o.status = fmt.Sprintf("%s = %s", r.label, next)
			}
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

func buildWarningsSubmenu(sm sdk.SettingsManager) *liveSettingsSubmenu {
	return &liveSettingsSubmenu{
		title:   "Warnings",
		applyID: "warnings",
		rows: []liveSettingRow{
			{
				id: "anthropic-extra-usage", label: "Anthropic Extra Usage",
				values: []string{"true", "false"},
				get: func() (string, error) {
					w, err := sm.GetWarnings()
					if err != nil {
						return "true", err
					}
					if v, ok := w["anthropicExtraUsage"].(bool); ok {
						return boolStr(v), nil
					}
					return "true", nil
				},
				set: func(v string) error {
					w, err := sm.GetWarnings()
					if err != nil || w == nil {
						w = map[string]any{}
					}
					w["anthropicExtraUsage"] = parseBoolStr(v)
					return sm.SetWarnings(w)
				},
			},
		},
	}
}

func buildNoticesSubmenu(sm sdk.SettingsManager) *liveSettingsSubmenu {
	keys := []struct{ id, label string }{
		{"cacheMisses", "Cache Misses"},
		{"cacheWarming", "Cache Warming"},
		{"compactionCosts", "Compaction Costs"},
		{"reasoningDrops", "Reasoning Drops"},
	}
	rows := make([]liveSettingRow, 0, len(keys))
	for _, k := range keys {
		key := k.id
		rows = append(rows, liveSettingRow{
			id: key, label: k.label,
			values: []string{"true", "false"},
			get: func() (string, error) {
				n, err := sm.GetNotices()
				if err != nil {
					return "false", err
				}
				return boolStr(n[key]), nil
			},
			set: func(v string) error {
				return sm.SetNotice(key, parseBoolStr(v))
			},
		})
	}
	return &liveSettingsSubmenu{
		title:   "Notices",
		applyID: "notices",
		rows:    rows,
	}
}

func buildModelThinkingSubmenu(sm sdk.SettingsManager, availableModels []string) *liveSettingsSubmenu {
	seen := map[string]bool{}
	var keys []string
	for _, spec := range availableModels {
		if spec != "" && !seen[spec] {
			seen[spec] = true
			keys = append(keys, spec)
		}
	}
	if overrides, err := sm.GetAllModelThinkingLevels(); err == nil {
		for k := range overrides {
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	sort.Strings(keys)
	rows := make([]liveSettingRow, 0, len(keys))
	for _, spec := range keys {
		prov, modelID, ok := strings.Cut(spec, "/")
		if !ok {
			continue
		}
		p, id := prov, modelID
		rows = append(rows, liveSettingRow{
			id: spec, label: spec,
			values: []string{"(inherit)", "off", "minimal", "low", "medium", "high", "xhigh"},
			get: func() (string, error) {
				v, err := sm.GetModelThinkingLevel(p, id)
				if err != nil || v == nil || *v == "" {
					return "(inherit)", err
				}
				return *v, nil
			},
			set: func(v string) error {
				if v == "(inherit)" {
					return sm.RemoveModelThinkingLevel(p, id)
				}
				return sm.SetModelThinkingLevel(p, id, v)
			},
		})
	}
	return &liveSettingsSubmenu{
		title:   "Per-Model Thinking Level",
		applyID: "model-thinking",
		rows:    rows,
	}
}

func (m *manager) handleSettingsCommand(ctx sdk.Context, _ string) error {
	if !ctx.HasUI() {
		notifyInfo(ctx, "Settings require interactive TUI mode.")
		return nil
	}
	sm, err := sdk.SettingsManagerCreate(ctx, ctx.Cwd(), nil, nil)
	if err != nil {
		notifyError(ctx, fmt.Sprintf("Failed to open settings: %v", err))
		return nil
	}
	var specs []string
	if avail, err := ctx.ModelRegistry().GetAvailable(); err == nil {
		for _, item := range avail {
			p, _ := item["provider"].(string)
			id, _ := item["id"].(string)
			if p != "" && id != "" {
				specs = append(specs, p+"/"+id)
			}
		}
	}
	ov := newLiveSettingsOverlay(ctx.UITheme(), buildLiveSettingsTabsWithContext(ctx, sm, specs...))
	ov.heightFn = overlayHeight(ctx)
	ov.onApply = func(id, value string) error {
		if strings.Contains(id, ".") {
			return nil // internal/settings.Set already persisted and fired OnChange
		}
		return ctx.ApplySetting(id, value)
	}
	_, err = showFullscreenOverlay(ctx, "Settings", ov)
	return err
}
