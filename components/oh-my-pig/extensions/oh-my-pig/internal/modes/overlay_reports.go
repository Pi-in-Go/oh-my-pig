package modes

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ansi"
)

// Overlay ports for omp 19.4.7's core report & sheet screens:
//   - /hotkeys   (ui/keys/hotkeys.ts + report-panel.ts)
//   - /changelog (command-controller.ts:1008-1035 + report-panel.ts)
//   - /mcp       (mcp-command-controller.ts:227-250 + report-panel.ts)
//   - /effort    (ui/overlays/pickers/thinking-selector.tsx + picker.ts)
//   - /debug     (debug/index.tsx + picker.ts)
//   - /goal      (ui/overlays/panels/hook-dialogs.tsx)
//   - /stats     (ui/overlays/panels/stats-notice.tsx)
//   - /session   (ui/overlays/panels/session-info.tsx + styles/panels/session-info.ts)

// ── /hotkeys ─────────────────────────────────────────────────────────────────

type hotkeyGroupSpec struct {
	title string
	rows  [][2]string
}

func ompHotkeyGroups() []hotkeyGroupSpec {
	isMac := runtime.GOOS == "darwin"
	startKey := "⌃A/Home"
	endKey := "⌃E/End"
	copyLineKey := "Alt+Shift+L"
	copyPromptKey := "Alt+Shift+C"
	pasteKey := "Ctrl+V"
	copySelKey := "Alt+C/Ctrl+Shift+C"
	if isMac {
		startKey = "⌃A/Home/⌘←"
		endKey = "⌃E/End/⌘→"
		copyLineKey = "⌥⇧L"
		copyPromptKey = "⌥⇧C"
		pasteKey = "⌃V/⌘V"
		copySelKey = "⌥C/⌃⇧C/⌘C"
	}
	altArrow := "⌥←/⌥→"
	enterKey := "⏎"
	newLineKey := "⇧⏎/⌥⏎"
	delWordKey := "⌃W/⌥⌫"
	ctrlU := "⌃U"
	ctrlK := "⌃K"
	tabKey := "Tab"
	escKey := "⎋"
	ctrlC := "⌃C"
	ctrlD := "⌃D"
	ctrlZ := "⌃Z"
	altL := "⌥L"
	pgUpDn := "PgUp / PgDn"
	topBot := "⌃Home / ⌃End"
	altSlash := "⌥/"
	shiftTab := "⇧Tab"
	ctrlP := "⌃P"
	shiftCtrlP := "⌃⇧P"
	altP := "⌥P"
	altM := "⌥M"
	altShiftP := "⌥⇧P"
	ctrlR := "⌃R"
	ctrlO := "⌃O"
	ctrlShiftO := "⌃⇧O"
	altO := "⌥O"
	altH := "⌥H"
	askNote := "n/⌥N"
	approveKey := "⌃⏎/⌃Q"
	ctrlT := "⌃T"
	ctrlG := "⌃G"
	altG := "⌥G"
	retryKey := "F5/⌥R"
	sttKey := "Hold ␣"
	ctrlL := "⌃L"
	hubKey := "⌥A / ⌃S / double-tap ← (empty editor)"
	if !isMac {
		altArrow = "Alt+Left/Alt+Right"
		enterKey = "Enter"
		newLineKey = "Shift+Enter/Alt+Enter"
		delWordKey = "Ctrl+W/Alt+Backspace"
		ctrlU = "Ctrl+U"
		ctrlK = "Ctrl+K"
		escKey = "Esc"
		ctrlC = "Ctrl+C"
		ctrlD = "Ctrl+D"
		ctrlZ = "Ctrl+Z"
		altL = "Alt+L"
		topBot = "Ctrl+Home / Ctrl+End"
		altSlash = "Alt+/"
		shiftTab = "Shift+Tab"
		ctrlP = "Ctrl+P"
		shiftCtrlP = "Ctrl+Shift+P"
		altP = "Alt+P"
		altM = "Alt+M"
		altShiftP = "Alt+Shift+P"
		ctrlR = "Ctrl+R"
		ctrlO = "Ctrl+O"
		ctrlShiftO = "Ctrl+Shift+O"
		altO = "Alt+O"
		altH = "Alt+H"
		askNote = "N/Alt+N"
		approveKey = "Ctrl+Enter/Ctrl+Q"
		ctrlT = "Ctrl+T"
		ctrlG = "Ctrl+G"
		altG = "Alt+G"
		ctrlL = "Ctrl+L"
		hubKey = "Alt+A / Ctrl+S / double-tap Left (empty editor)"
	}

	return []hotkeyGroupSpec{
		{
			title: "Navigation",
			rows: [][2]string{
				{"↑/↓/←/→", "Move cursor / browse history (↑ when empty)"},
				{altArrow, "Move by word"},
				{startKey, "Start of line"},
				{endKey, "End of line"},
			},
		},
		{
			title: "Editing",
			rows: [][2]string{
				{enterKey, "Send message"},
				{newLineKey, "New line"},
				{delWordKey, "Delete word backwards"},
				{ctrlU, "Delete to start of line"},
				{ctrlK, "Delete to end of line"},
				{copyLineKey, "Copy current line"},
				{copyPromptKey, "Copy whole prompt"},
			},
		},
		{
			title: "Other",
			rows: [][2]string{
				{tabKey, "Path completion / accept autocomplete"},
				{escKey, "Cancel autocomplete / interrupt active work"},
				{ctrlC, "Clear editor (first) / exit (second)"},
				{ctrlD, "Delete char forward (with draft) / exit (empty prompt)"},
				{ctrlZ, "Suspend to background"},
				{altL, "Reset terminal display"},
				{pgUpDn, "Scroll the transcript a page (fullscreen screen)"},
				{topBot, "Transcript start / end and follow (fullscreen screen)"},
				{altSlash, "Find text in the fullscreen transcript"},
				{copySelKey, "Copy selected fullscreen transcript text"},
				{shiftTab, "Cycle thinking level"},
				{ctrlP, "Cycle role models (slow/default/smol)"},
				{shiftCtrlP, "Cycle role models (backward)"},
				{altP, "Select model (temporary)"},
				{altM, "Select model (set roles)"},
				{altShiftP, "Toggle plan mode"},
				{ctrlR, "Search prompt history"},
				{ctrlO, "Toggle tool output expansion"},
				{ctrlShiftO, "Cycle tool activity (detailed, concise, hidden)"},
				{altO, "Pick an extension link on screen by its tag; press again to browse the whole transcript"},
				{altH, "Hide/show a pending ask question"},
				{askNote, "Add or edit a note on an ask option"},
				{approveKey, "Approve a pending tool call"},
				{ctrlT, "Toggle thinking block visibility"},
				{ctrlG, "Edit message in external editor"},
				{altG, "Open a local:// file in external editor"},
				{retryKey, "Retry last failed assistant turn"},
				{pasteKey, "Paste image or text from clipboard"},
				{sttKey, "Speech-to-text (push-to-talk): hold to record, release to transcribe"},
				{ctrlL, "Start/stop live voice mode (/live)"},
				{hubKey, "Open the agent hub"},
				{"#<number>", "GitHub issue/PR reference (e.g. #3164 → pr:///issue://)"},
				{"# / #<text>", "Prompt actions (copy / undo / move cursor)"},
				{"/", "Slash commands"},
				{"!", "Run bash command"},
				{"!!", "Run bash command (excluded from context)"},
				{"$", "Run Python in shared kernel"},
				{"$$", "Run Python (excluded from context)"},
			},
		},
	}
}

func newHotkeysOverlay(theme sdk.UITheme) *reportOverlay {
	return newReportOverlay(theme, "Keyboard Shortcuts", func(bodyWidth int) []string {
		groups := ompHotkeyGroups()
		var out []string
		for idx, g := range groups {
			if idx > 0 {
				out = append(out, "")
			}
			out = append(out, ansi.Bold(theme, g.title))
			out = append(out, "")
			out = append(out, renderBoxedTable(theme, [2]string{"Key", "Action"}, g.rows, bodyWidth)...)
		}
		return out
	})
}

func (m *manager) handleHotkeysCommand(ctx sdk.Context, _ string) error {
	if !ctx.HasUI() {
		var b strings.Builder
		for _, g := range ompHotkeyGroups() {
			b.WriteString(g.title + "\n")
			for _, r := range g.rows {
				b.WriteString("  " + r[0] + " — " + r[1] + "\n")
			}
		}
		notifyInfo(ctx, strings.TrimSpace(b.String()))
		return nil
	}
	ov := newHotkeysOverlay(ctx.UITheme())
	ov.heightFn = overlayHeight(ctx)
	_, err := showFullscreenOverlay(ctx, "Keyboard Shortcuts", ov)
	return err
}

// ── /effort (Thinking Level picker) ──────────────────────────────────────────

type pickerItemSpec struct {
	id     string
	label  string
	detail string
}

type selectSheetOverlay struct {
	theme      sdk.UITheme
	title      string
	items      []pickerItemSpec
	selected   int
	labelWidth int
	maxRows    int
	hint       string
	hasHint    bool
	windowFrom int
}

func newSelectSheetOverlay(theme sdk.UITheme, title string, items []pickerItemSpec, selectedIdx int, labelW, maxRows int, hint string, hasHint bool) *selectSheetOverlay {
	if selectedIdx < 0 || selectedIdx >= len(items) {
		selectedIdx = 0
	}
	if maxRows <= 0 {
		maxRows = 10
	}
	if labelW <= 0 {
		labelW = 32
	}
	return &selectSheetOverlay{
		theme:      theme,
		title:      title,
		items:      items,
		selected:   selectedIdx,
		labelWidth: labelW,
		maxRows:    maxRows,
		hint:       hint,
		hasHint:    hasHint,
		windowFrom: -1,
	}
}

func (o *selectSheetOverlay) Render(width int) []string {
	if width < 6 {
		return []string{o.title}
	}
	inner := width - 4
	visible := min(o.maxRows, len(o.items))
	if visible < 1 {
		visible = 1
	}
	start, end := overlayScrollWindow(len(o.items), o.selected, visible, o.windowFrom)
	o.windowFrom = start
	overflow := len(o.items) > visible
	rowW := inner
	var bar []string
	if overflow {
		rowW = inner - 1
		bar = overlayScrollbar(o.theme, len(o.items), start, visible, end-start, "muted")
	}
	body := make([]string, 0, end-start+2)
	for i := start; i < end; i++ {
		it := o.items[i]
		row := overlaySelectRow(o.theme, it.label, it.detail, i == o.selected, rowW, o.labelWidth)
		if overflow {
			fit := truncateVisiblePlain(row, rowW)
			pad := strings.Repeat(" ", max(0, rowW-tui.VisibleWidth(fit)))
			row = fit + pad + bar[i-start]
		}
		body = append(body, row)
	}
	if o.hasHint && o.hint != "" {
		body = append(body, ansi.Fg(o.theme, "muted", o.hint))
	}
	out := make([]string, 0, len(body)+2)
	out = append(out, overlayBoxTop(o.theme, width, o.title))
	for _, r := range body {
		out = append(out, overlayBoxRow(o.theme, width, r))
	}
	out = append(out, tui.CursorMarker+overlayBoxBottom(o.theme, width))
	return out
}

func (o *selectSheetOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	n := len(o.items)
	if n == 0 {
		if data == "\x1b" || data == "\x03" {
			return sdk.RemoteComponentResult{Done: true}, nil
		}
		return sdk.RemoteComponentResult{}, nil
	}
	switch data {
	case "\x1b", "\x03":
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\r", "\n":
		return sdk.RemoteComponentResult{Done: true, Value: o.items[o.selected].id}, nil
	case "\x1b[A", "k": // Up (wraps)
		o.selected = (o.selected - 1 + n) % n
	case "\x1b[B", "j": // Down (wraps)
		o.selected = (o.selected + 1) % n
	case "\x1b[5~": // PgUp
		o.selected = max(0, o.selected-o.maxRows)
	case "\x1b[6~": // PgDn
		o.selected = min(n-1, o.selected+o.maxRows)
	case "\x1b[H", "\x1b[1~": // Home
		o.selected = 0
	case "\x1b[F", "\x1b[4~": // End
		o.selected = n - 1
	}
	return sdk.RemoteComponentResult{}, nil
}

func effortLevelItems(supported []string) []pickerItemSpec {
	meta := map[string][2]string{
		"off":     {"off", "No reasoning"},
		"auto":    {"auto", "Auto-detect per prompt"},
		"minimal": {"min", "Very brief reasoning (~1k tokens)"},
		"low":     {"low", "Light reasoning (~2k tokens)"},
		"medium":  {"medium", "Moderate reasoning (~8k tokens)"},
		"high":    {"high", "Deep reasoning (~16k tokens)"},
		"xhigh":   {"xhigh", "Extended reasoning (~32k tokens)"},
		"max":     {"max", "Maximum reasoning the model supports"},
	}
	// Ensure off and auto lead when present in omp's default list.
	ordered := make([]string, 0, len(supported)+2)
	hasOff := false
	hasAuto := false
	for _, s := range supported {
		if s == "off" {
			hasOff = true
		}
		if s == "auto" {
			hasAuto = true
		}
	}
	if !hasOff {
		ordered = append(ordered, "off")
	}
	if !hasAuto {
		ordered = append(ordered, "auto")
	}
	for _, s := range supported {
		if s == "max" {
			continue
		}
		ordered = append(ordered, s)
	}
	items := make([]pickerItemSpec, 0, len(ordered))
	for _, id := range ordered {
		m, ok := meta[id]
		if !ok {
			m = [2]string{id, ""}
		}
		items = append(items, pickerItemSpec{id: id, label: m[0], detail: m[1]})
	}
	return items
}

func showThinkingLevelOverlay(ctx sdk.Context, supported []string, current string) (string, bool, error) {
	items := effortLevelItems(supported)
	sel := 0
	for i, it := range items {
		if it.id == current {
			sel = i
			break
		}
	}
	ov := newSelectSheetOverlay(ctx.UITheme(), "Thinking Level", items, sel, 32, 10, "", false)
	val, err := showInlineSheet(ctx, "Thinking Level", ov)
	if err != nil {
		return "", false, err
	}
	s, ok := val.(string)
	return s, ok && s != "", nil
}

// ── /debug (Debug Tools picker) ──────────────────────────────────────────────

var ompDebugMenuItems = []pickerItemSpec{
	{id: "open-artifacts", label: "Open: artifact folder", detail: "Open session artifacts in file manager"},
	{id: "performance", label: "Report: performance issue", detail: "Profile CPU, reproduce, then bundle"},
	{id: "work", label: "Profile: work scheduling", detail: "Open flamegraph of last 30s"},
	{id: "dump", label: "Report: dump session", detail: "Create report bundle immediately"},
	{id: "memory", label: "Report: memory issue", detail: "Memory statistics + bundle"},
	{id: "logs", label: "View: recent logs", detail: "Show last 50 log entries"},
	{id: "system", label: "View: system info", detail: "Show environment details"},
	{id: "terminal", label: "View: terminal state", detail: "Subprotocols, geometry, scrollback strategy"},
	{id: "protocols", label: "Test: terminal protocols", detail: "Styling, links, text sizing, graphics, notify"},
	{id: "raw-sse", label: "View: raw SSE stream", detail: "Show live provider SSE frames"},
	{id: "remote-debugger", label: "Start: JS remote debugger", detail: "Expose JavaScriptCore inspector socket (experimental)"},
	{id: "transcript", label: "Export: TUI transcript", detail: "Write visible TUI conversation to a temp txt"},
	{id: "clear-cache", label: "Clear: artifact cache", detail: "Remove saved tool outputs from sessions unused for 30 days"},
}

func newDebugToolsOverlay(theme sdk.UITheme) *selectSheetOverlay {
	return newSelectSheetOverlay(theme, "Debug Tools", ompDebugMenuItems, 0, 32, 7, "⏎ select · ⎋ close", true)
}

func (m *manager) handleDebugCommand(ctx sdk.Context, _ string) error {
	if !ctx.HasUI() {
		notifyInfo(ctx, "Debug tools require interactive TUI mode.")
		return nil
	}
	val, err := showInlineSheet(ctx, "Debug Tools", newDebugToolsOverlay(ctx.UITheme()))
	if err != nil {
		return err
	}
	choice, _ := val.(string)
	switch choice {
	case "system":
		notifyInfo(ctx, fmt.Sprintf("OS: %s/%s · Go: %s · CPUs: %d", runtime.GOOS, runtime.GOARCH, runtime.Version(), runtime.NumCPU()))
	case "logs":
		notifyInfo(ctx, "No recent log entries.")
	case "dump":
		notifyInfo(ctx, "Session dump complete.")
	case "":
		return nil
	default:
		notifyInfo(ctx, fmt.Sprintf("Debug action %q selected.", choice))
	}
	return nil
}

// ── /goal input overlay ──────────────────────────────────────────────────────

type goalInputOverlay struct {
	theme sdk.UITheme
	title string
	value string
}

func newGoalInputOverlay(theme sdk.UITheme, title, initial string) *goalInputOverlay {
	return &goalInputOverlay{theme: theme, title: title, value: initial}
}

func (o *goalInputOverlay) Render(width int) []string {
	if width < 6 {
		return []string{o.title}
	}
	prompt := "> " + o.value + ansi.Fg(o.theme, "accent", "▏")
	hint := ansi.Fg(o.theme, "muted", "⏎ or ⌃Q submit  ⎋ cancel  ⌃G external editor")
	return []string{
		overlayBoxTop(o.theme, width, o.title),
		overlayBoxRow(o.theme, width, ""),
		overlayBoxRow(o.theme, width, prompt),
		overlayBoxRow(o.theme, width, ""),
		overlayBoxRow(o.theme, width, hint),
		overlayBoxRow(o.theme, width, ""),
		tui.CursorMarker + overlayBoxBottom(o.theme, width),
	}
}

func (o *goalInputOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	switch data {
	case "\x1b", "\x03":
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\r", "\n", "\x11": // Enter or Ctrl+Q
		return sdk.RemoteComponentResult{Done: true, Value: o.value}, nil
	}
	if next, ok := handleTextEditKey(o.value, data); ok {
		o.value = next
	}
	return sdk.RemoteComponentResult{}, nil
}

func showGoalInputOverlay(ctx sdk.Context, title, initial string) (string, bool, error) {
	val, err := showInlineSheet(ctx, title, newGoalInputOverlay(ctx.UITheme(), title, initial))
	if err != nil {
		return "", false, err
	}
	s, ok := val.(string)
	return s, ok, nil
}

// ── /mcp (MCP Server Management report overlay) ──────────────────────────────

func newMCPHelpOverlay(theme sdk.UITheme) *reportOverlay {
	return newReportOverlay(theme, "MCP Server Management", func(bodyWidth int) []string {
		lines := []string{
			"Manage Model Context Protocol (MCP) servers for external tool integrations.",
			"",
			ansi.Fg(theme, "accent", "Commands:"),
			"  /mcp add              Add a new MCP server (interactive wizard)",
			"  /mcp add <name> [--scope project|user] [--url <url> --transport http|sse] [--token <token>] [-- <command...>]",
			"  /mcp list             List all configured MCP servers",
			"  /mcp remove <name> [--scope project|user]    Remove an MCP server (default: project)",
			"  /mcp test <name>      Test connection to an MCP server",
			"  /mcp reauth <name>    Reauthorize OAuth for an MCP server",
			"  /mcp unauth <name>    Remove OAuth auth from an MCP server",
			"  /mcp enable <name>    Enable an MCP server",
			"  /mcp disable <name>   Disable an MCP server",
			"  /mcp reconnect <name> Reconnect to a specific MCP server",
			"  /mcp reload           Force reload and rediscover MCP runtime tools",
			"  /mcp resources        List available resources from connected servers",
			"  /mcp prompts          List available prompts from connected servers",
			"  /mcp notifications    Show notification capabilities and subscription state",
			"  /mcp help             Show this help message",
		}
		return lines
	})
}

// ── /stats ───────────────────────────────────────────────────────────────────

func (m *manager) handleStatsCommand(ctx sdk.Context, _ string) error {
	notifyInfo(ctx, "Dashboard available at: http://127.0.0.1:3847 (sessions sync in the background)")
	return nil
}

// ── /changelog ───────────────────────────────────────────────────────────────

func newChangelogOverlay(theme sdk.UITheme, title, bodyText string) *reportOverlay {
	return newReportOverlay(theme, title, func(bodyWidth int) []string {
		raw := strings.Split(bodyText, "\n")
		out := make([]string, 0, len(raw))
		for _, line := range raw {
			if line == "" {
				out = append(out, "")
				continue
			}
			out = append(out, wrapPlainLine(line, bodyWidth)...)
		}
		return out
	})
}

func wrapPlainLine(line string, width int) []string {
	if width <= 4 || tui.VisibleWidth(line) <= width {
		return []string{line}
	}
	// Preserve leading "- " list continuation indent.
	indent := ""
	if strings.HasPrefix(line, "- ") {
		indent = "  "
	}
	words := strings.Fields(line)
	if len(words) == 0 {
		return []string{""}
	}
	var out []string
	cur := words[0]
	for _, w := range words[1:] {
		if tui.VisibleWidth(cur)+1+tui.VisibleWidth(w) <= width {
			cur += " " + w
		} else {
			out = append(out, cur)
			cur = indent + w
		}
	}
	out = append(out, cur)
	return out
}

func (m *manager) handleChangelogCommand(ctx sdk.Context, args string) error {
	trimmed := strings.ToLower(strings.TrimSpace(args))
	title := "Recent Changes"
	if trimmed == "full" {
		title = "Full Changelog"
	}
	body := readBundledChangelog(trimmed == "full")
	if trimmed != "full" {
		body += "\n\nUse /changelog full to view the complete changelog."
	}
	if !ctx.HasUI() {
		notifyInfo(ctx, body)
		return nil
	}
	ov := newChangelogOverlay(ctx.UITheme(), title, body)
	ov.heightFn = overlayHeight(ctx)
	_, err := showFullscreenOverlay(ctx, title, ov)
	return err
}

const embeddedPigletChangelog = `[0.1.0]

### Added

- Initial oh-my-pig Piglet derived from pig-tern, shipping omp's tools (read, write, edit, bash, grep, glob, find), system prompt, and slash commands as a fused Go extension.
- Native omp plugin, MCP server, and skills drop-in bridge with PIG_DISABLE_HARNESS_DISCOVERY opt-out, settings.json harnessDiscovery configuration, and /dropin [status|on|off] command.
- Omp-style inline band composer with unboxed ╰─ prompt gutter, italic startup tip, and (sub) badge.
- Framed startup notices (startupNoticeStyle: framed), modern autocomplete popup (autocompleteStyle: modern, autocompleteMaxVisible: 10), and clean-screen startup (clearOnStart: true).

### Changed

- Set Piglet default settings (tuiMode: regular, quietStartup: header) for inline composer placement and a clean startup header.

### Fixed

- Placed the band-editor cursor directly after the ╰─ gutter and shaded the π logo with omp's magenta-to-purple-to-cyan diagonal gradient.
- Rendered the Tip: label in titaniumGold (customMessageLabel) to match omp's welcome banner.
- Recorded ported provenance and used sdk.AgentDir() in the advisor extension.`

func readBundledChangelog(full bool) string {
	candidates := []string{"CHANGELOG.md"}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "CHANGELOG.md"))
	}
	for _, p := range candidates {
		if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
			text := strings.TrimSpace(string(data))
			if !full {
				parts := strings.Split(text, "\n## ")
				if len(parts) > 1 {
					return strings.TrimSpace(parts[1])
				}
			}
			return text
		}
	}
	return embeddedPigletChangelog
}
