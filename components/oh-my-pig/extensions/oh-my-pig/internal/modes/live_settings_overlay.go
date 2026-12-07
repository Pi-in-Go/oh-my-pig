package modes

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/ansi"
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

// buildLiveSettingsTabs constructs omp's settings tabs containing ONLY rows that
// have a real getter and setter on sdk.SettingsManager.
func buildLiveSettingsTabs(sm sdk.SettingsManager, availableModels ...string) []liveSettingsTab {
	return []liveSettingsTab{
		{
			id:       "appearance",
			icon:     "🎨",
			label:    "Appearance",
			sections: []string{"Theme", "Display", "Images"},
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
			sections: []string{"Thinking", "Retry & Fallback"},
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
				{
					id: "retry-enabled", section: "Retry & Fallback", label: "Auto-Retry Enabled",
					values: []string{"true", "false"},
					get: func() (string, error) {
						v, err := sm.GetRetryEnabled()
						return boolStr(v), err
					},
					set: func(v string) error { return sm.SetRetryEnabled(parseBoolStr(v)) },
				},
			},
		},
		{
			id:       "interaction",
			icon:     "⌨️",
			label:    "Interaction",
			sections: []string{"Input", "Startup & Updates", "Skills"},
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
			},
		},
		{
			id:       "providers",
			icon:     "🌐",
			label:    "Providers",
			sections: []string{"Protocol", "Timeouts", "Privacy"},
			rows: []liveSettingRow{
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
	ov := newLiveSettingsOverlay(ctx.UITheme(), buildLiveSettingsTabs(sm, specs...))
	ov.heightFn = overlayHeight(ctx)
	ov.onApply = func(id, value string) error {
		return ctx.ApplySetting(id, value)
	}
	_, err = showFullscreenOverlay(ctx, "Settings", ov)
	return err
}
