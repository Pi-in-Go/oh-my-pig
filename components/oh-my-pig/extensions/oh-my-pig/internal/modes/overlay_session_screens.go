package modes

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ansi"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ompsession"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/surface"
)

// Overlay ports for omp 19.4.7's session & inspection screens:
//   - /context    (ui/overlays/panels/context-viewer.tsx + styles/panels/context-viewer.ts)
//   - /session    (ui/overlays/panels/session-info.tsx + styles/panels/session-info.ts)
//   - /usage      (ui/overlays/panels/usage-dashboard.tsx + styles/panels/usage-dashboard.ts)
//   - /tree       (ui/overlays/pickers/tree-selector.tsx + styles/pickers/tree.ts)
//   - /hub        (ui/overlays/pickers/agent-hub.tsx + styles/pickers/agent-hub.ts)
//   - /resume     (ui/overlays/pickers/session-selector.tsx + styles/pickers/sessions.ts)

// ── /context ─────────────────────────────────────────────────────────────────

type contextCatRow struct {
	id       string
	label    string
	glyph    string
	color    string
	tokens   int
	sharePct float64
	entries  []string
}

type contextOverlay struct {
	theme      sdk.UITheme
	modelLabel string
	used       int
	window     int
	autoBuf    int
	free       int
	compactPct int
	rows       []contextCatRow
	selected   int
	state      string // "overview" | "category"
	catOffset  int
	maxRows    int
	heightFn   func() int
}

func formatCompactTokens(n int) string {
	if n >= 1_000_000 {
		v := float64(n) / 1_000_000.0
		if math.Abs(v-math.Round(v)) < 0.05 {
			return fmt.Sprintf("%dM", int(math.Round(v)))
		}
		return fmt.Sprintf("%.1fM", v)
	}
	if n >= 10_000 {
		return fmt.Sprintf("%dK", int(math.Round(float64(n)/1000.0)))
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fK", float64(n)/1000.0)
	}
	return fmt.Sprintf("%d", n)
}

func newContextOverlay(theme sdk.UITheme, modelLabel string, used, window, sysTok, instrTok, skillTok, toolTok, customTok, userTok, asstTok, thinkTok, callTok, outTok, autoBuf int) *contextOverlay {
	if window <= 0 {
		window = 1_000_000
	}
	free := max(0, window-used-autoBuf)
	pct := func(n int) float64 {
		if window <= 0 {
			return 0
		}
		return float64(n) * 100.0 / float64(window)
	}
	compactPct := 66
	if autoBuf > 0 && window > 0 {
		compactPct = int(math.Round(float64(window-autoBuf) * 100.0 / float64(window)))
	}
	rows := []contextCatRow{
		{id: "system-prompt", label: "System Prompt", glyph: "⛁", color: "accent", tokens: sysTok, sharePct: pct(sysTok)},
		{id: "instruction-files", label: "Instruction Files", glyph: "⛁", color: "muted", tokens: instrTok, sharePct: pct(instrTok)},
		{id: "skills", label: "Skills", glyph: "⛁", color: "success", tokens: skillTok, sharePct: pct(skillTok)},
		{id: "built-in-tools", label: "Built-in Tools", glyph: "⛁", color: "warning", tokens: toolTok, sharePct: pct(toolTok)},
		{id: "custom-tools", label: "Custom Tools", glyph: "⛁", color: "customMessageLabel", tokens: customTok, sharePct: pct(customTok)},
		{id: "user-messages", label: "User / Developer Messages", glyph: "⛃", color: "accent", tokens: userTok, sharePct: pct(userTok)},
		{id: "assistant-messages", label: "Assistant Messages", glyph: "⛃", color: "userMessageText", tokens: asstTok, sharePct: pct(asstTok)},
		{id: "assistant-thinking", label: "Assistant Thinking", glyph: "⛁", color: "customMessageLabel", tokens: thinkTok, sharePct: pct(thinkTok)},
		{id: "tool-calls", label: "Tool Calls", glyph: "⛁", color: "warning", tokens: callTok, sharePct: pct(callTok)},
		{id: "tool-output", label: "Tool Output", glyph: "⛃", color: "muted", tokens: outTok, sharePct: pct(outTok)},
		{id: "buffer", label: "Auto-Compact Buffer", glyph: "⛝", color: "warning", tokens: autoBuf, sharePct: pct(autoBuf)},
		{id: "free", label: "Free Space", glyph: "⛶", color: "dim", tokens: free, sharePct: pct(free)},
	}
	return &contextOverlay{
		theme:      theme,
		modelLabel: modelLabel,
		used:       used,
		window:     window,
		autoBuf:    autoBuf,
		free:       free,
		compactPct: compactPct,
		rows:       rows,
		selected:   0,
		state:      "overview",
		maxRows:    overlayDefaultMaxRows,
	}
}

func (o *contextOverlay) Render(width int) []string {
	if width < 10 {
		return []string{"Context"}
	}
	inner := width - 4
	usedPct := 0
	if o.window > 0 {
		usedPct = int(math.Round(float64(o.used) * 100.0 / float64(o.window)))
	}
	sum1 := fmt.Sprintf("Used %s of %s tokens · %d%%", formatCompactTokens(o.used), formatCompactTokens(o.window), usedPct)
	sum2 := fmt.Sprintf("%s left before auto-compaction at %d%%", formatCompactTokens(o.free), o.compactPct)

	bodyH := max(1, resolveOverlayRows(o.heightFn, o.maxRows)-6) // top, sum1, sum2, rule, hint, bottom
	var body []string
	if o.state == "overview" {
		// 16x16 occupancy grid on left (31 cells wide with spaces) + 3-cell gap + legend on right.
		mapCols := 16
		mapRows := min(16, bodyH)
		mapW := mapCols*2 - 1 // 31
		gap := 3
		listW := max(20, inner-mapW-gap)
		totalCells := mapCols * mapRows
		usedCells := int(math.Round(float64(o.used) / float64(max(1, o.window)) * float64(totalCells)))
		bufCells := int(math.Round(float64(o.autoBuf) / float64(max(1, o.window)) * float64(totalCells)))
		freeCells := max(0, totalCells-usedCells-bufCells)

		cellStr := func(idx int) string {
			if idx < usedCells {
				return ansi.Fg(o.theme, "accent", "⛁")
			}
			if idx < usedCells+freeCells {
				return ansi.Fg(o.theme, "dim", "⛶")
			}
			return ansi.Fg(o.theme, "warning", "⛝")
		}

		// Build legend rows.
		legend := make([]string, 0, len(o.rows)+3)
		for i, r := range o.rows {
			sel := i == o.selected
			cur := " "
			if sel {
				cur = ansi.Fg(o.theme, "accent", "❯")
			}
			glyph := ansi.Fg(o.theme, r.color, r.glyph)
			prefix := cur + " " + glyph + " "
			tokCol := fmt.Sprintf("%5s", formatCompactTokens(r.tokens))
			shareCol := fmt.Sprintf(" %5.1f%%", r.sharePct)
			suffix := " " + tokCol + ansi.Fg(o.theme, "dim", shareCol)
			if sel {
				suffix = " " + ansi.Fg(o.theme, r.color, tokCol+shareCol)
			}
			budget := max(0, listW-1-tui.VisibleWidth(prefix)-tui.VisibleWidth(suffix))
			lbl := truncateVisibleEllipsis(r.label, budget)
			styledLbl := lbl
			if sel {
				styledLbl = ansi.Bold(o.theme, ansi.Fg(o.theme, r.color, lbl))
			}
			pad := strings.Repeat(" ", max(0, budget-tui.VisibleWidth(lbl)))
			legend = append(legend, prefix+styledLbl+pad+suffix)
		}
		for _, w := range wrapPlainLine("Category totals split Used by estimated share; the entries inside may not add up to them.", max(1, listW-1)) {
			legend = append(legend, ansi.Fg(o.theme, "dim", w))
		}

		for row := range bodyH {
			grid := ""
			if row < mapRows {
				cells := make([]string, mapCols)
				for col := range mapCols {
					cells[col] = cellStr(row*mapCols + col)
				}
				grid = strings.Join(cells, " ")
			}
			gridPad := strings.Repeat(" ", max(0, mapW-tui.VisibleWidth(grid))+gap)
			leg := ""
			if row < len(legend) {
				leg = legend[row]
			}
			body = append(body, grid+gridPad+leg)
		}
	} else {
		r := o.rows[o.selected]
		body = append(body, ansi.Bold(o.theme, r.label)+" — "+formatCompactTokens(r.tokens)+" tokens")
		body = append(body, "")
		if len(r.entries) == 0 {
			body = append(body, ansi.Fg(o.theme, "dim", "No detailed entries in this category."))
		} else {
			for _, e := range r.entries {
				body = append(body, e)
			}
		}
		for len(body) < bodyH {
			body = append(body, "")
		}
		if len(body) > bodyH {
			body = body[:bodyH]
		}
	}

	title := "Context · " + o.modelLabel
	hintText := "↑/↓ select/scroll · ⏎ open · ⎋ close"
	if o.state != "overview" {
		title = o.rows[o.selected].label
		hintText = "↑/↓ scroll · ⎋ back"
	}

	out := make([]string, 0, len(body)+6)
	out = append(out, overlayBoxTop(o.theme, width, title))
	out = append(out, overlayBoxRow(o.theme, width, ansi.Fg(o.theme, "dim", sum1)))
	out = append(out, overlayBoxRow(o.theme, width, ansi.Fg(o.theme, "dim", sum2)))
	for _, b := range body {
		out = append(out, overlayBoxRow(o.theme, width, b))
	}
	out = append(out, overlayBoxRule(o.theme, width))
	out = append(out, overlayBoxRow(o.theme, width, ansi.Fg(o.theme, "dim", hintText)))
	out = append(out, tui.CursorMarker+overlayBoxBottom(o.theme, width))
	return out
}

func (o *contextOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	switch data {
	case "\x1b", "\x03":
		if o.state != "overview" {
			o.state = "overview"
			return sdk.RemoteComponentResult{}, nil
		}
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\r", "\n":
		if o.state == "overview" && o.selected < len(o.rows)-2 {
			o.state = "category"
			o.catOffset = 0
		}
	case "\x1b[B", "j":
		if o.state == "overview" {
			o.selected = min(len(o.rows)-1, o.selected+1)
		} else {
			o.catOffset++
		}
	case "\x1b[A", "k":
		if o.state == "overview" {
			o.selected = max(0, o.selected-1)
		} else {
			o.catOffset = max(0, o.catOffset-1)
		}
	case "\x1b[6~": // PgDn
		if o.state == "overview" {
			o.selected = min(len(o.rows)-1, o.selected+5)
		}
	case "\x1b[5~": // PgUp
		if o.state == "overview" {
			o.selected = max(0, o.selected-5)
		}
	case "\x1b[H", "\x1b[1~":
		if o.state == "overview" {
			o.selected = 0
		}
	case "\x1b[F", "\x1b[4~":
		if o.state == "overview" {
			o.selected = len(o.rows) - 1
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

// ── /session (Session Info overlay) ──────────────────────────────────────────

type sessionInfoOverlay struct {
	theme    sdk.UITheme
	lines    []string
	offset   int
	maxRows  int
	heightFn func() int
}

func newSessionInfoOverlay(theme sdk.UITheme, lines []string) *sessionInfoOverlay {
	return &sessionInfoOverlay{
		theme:   theme,
		lines:   lines,
		maxRows: overlayDefaultMaxRows,
	}
}

func (o *sessionInfoOverlay) Render(width int) []string {
	if width < 6 {
		return []string{"Session Info"}
	}
	inner := width - 4
	viewport := max(1, resolveOverlayRows(o.heightFn, o.maxRows)-4) // top, rule, hint, bottom

	wrapped := make([]string, 0, len(o.lines))
	for _, l := range o.lines {
		if l == "" {
			wrapped = append(wrapped, "")
			continue
		}
		wrapped = append(wrapped, wrapPlainLine(l, inner)...)
	}

	overflow := len(wrapped) > viewport
	body := wrapped
	if overflow {
		wrapped = wrapped[:0]
		for _, l := range o.lines {
			if l == "" {
				wrapped = append(wrapped, "")
				continue
			}
			wrapped = append(wrapped, wrapPlainLine(l, inner-1)...)
		}
		maxOff := max(0, len(wrapped)-viewport)
		o.offset = max(0, min(o.offset, maxOff))
		bar := overlayScrollbar(o.theme, len(wrapped), o.offset, viewport, viewport, "dim")
		slice := wrapped[o.offset:min(len(wrapped), o.offset+viewport)]
		body = make([]string, len(slice))
		for i, r := range slice {
			fit := truncateVisiblePlain(r, inner-1)
			pad := strings.Repeat(" ", max(0, inner-1-tui.VisibleWidth(fit)))
			body[i] = fit + pad + bar[i]
		}
	} else {
		for len(body) < viewport {
			body = append(body, "")
		}
	}

	out := make([]string, 0, len(body)+4)
	out = append(out, overlayBoxTop(o.theme, width, "Session Info"))
	for _, r := range body {
		out = append(out, overlayBoxRow(o.theme, width, r))
	}
	out = append(out, overlayBoxRule(o.theme, width))
	out = append(out, overlayBoxRow(o.theme, width, ansi.Fg(o.theme, "dim", "↑/↓ scroll · ⎋ close")))
	out = append(out, tui.CursorMarker+overlayBoxBottom(o.theme, width))
	return out
}

func (o *sessionInfoOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	page := max(1, o.maxRows-5)
	switch data {
	case "\x1b", "\x03":
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\x1b[B", "j":
		o.offset++
	case "\x1b[A", "k":
		o.offset = max(0, o.offset-1)
	case "\x1b[6~", " ":
		o.offset += page
	case "\x1b[5~":
		o.offset = max(0, o.offset-page)
	case "\x1b[H", "\x1b[1~":
		o.offset = 0
	case "\x1b[F", "\x1b[4~":
		o.offset = len(o.lines)
	}
	return sdk.RemoteComponentResult{}, nil
}

func (m *manager) handleSessionCommand(ctx sdk.Context, _ string) error {
	sid := strictSessionID(ctx)
	sessFilePtr, _ := ctx.GetSessionFile()
	sessFile := ""
	if sessFilePtr != nil {
		sessFile = *sessFilePtr
	}
	provider := ""
	modelID := ""
	api := ""
	if mi, err := ctx.GetModelInfo(); err == nil && mi != nil {
		provider = mi.Provider
		modelID = mi.ID
	}
	branch, _ := ctx.GetBranch()
	userMsgs, asstMsgs, toolCalls, toolResults := 0, 0, 0, 0
	inTok, outTok, cacheR, cacheW := 0, 0, 0, 0
	for _, e := range branch {
		if e.Type == "message" {
			switch e.Role {
			case "user":
				userMsgs++
			case "assistant":
				asstMsgs++
				toolCalls += len(e.ToolCalls)
			case "toolResult":
				toolResults++
			}
		}
		if e.Usage != nil {
			inTok += e.Usage.Input
			outTok += e.Usage.Output
			cacheR += e.Usage.CacheRead
			cacheW += e.Usage.CacheWrite
		}
	}
	dim := func(k string) string { return ansi.Fg(ctx.UITheme(), "dim", k) }
	bold := func(s string) string { return ansi.Bold(ctx.UITheme(), s) }
	lines := []string{
		dim("File:") + " " + sessFile,
		dim("ID:") + " " + sid,
		dim("Build:") + " 19.4.7",
		"",
		bold("Modes"),
		dim("Fast tier:") + " off",
		dim("Slow mode:") + " off",
		dim("Computer use:") + " disabled",
		dim("Computer prelude:") + " inactive",
		"",
		bold("Provider"),
		dim("Name:") + " " + provider,
		dim("Model:") + " " + modelID,
		dim("API:") + " " + api,
		"",
		bold("Messages"),
		fmt.Sprintf("%s %d", dim("User:"), userMsgs),
		fmt.Sprintf("%s %d", dim("Assistant:"), asstMsgs),
		fmt.Sprintf("%s %d", dim("Tool Calls:"), toolCalls),
		fmt.Sprintf("%s %d", dim("Tool Results:"), toolResults),
		fmt.Sprintf("%s %d", dim("Total:"), len(branch)),
		"",
		bold("Tokens"),
		fmt.Sprintf("%s %d", dim("Input:"), inTok),
		fmt.Sprintf("%s %d", dim("Output:"), outTok),
		fmt.Sprintf("%s %d", dim("Cache Read:"), cacheR),
		fmt.Sprintf("%s %d", dim("Cache Write:"), cacheW),
		fmt.Sprintf("%s %d", dim("Total:"), inTok+outTok+cacheR+cacheW),
	}
	if !ctx.HasUI() {
		notifyInfo(ctx, strings.Join(lines, "\n"))
		return nil
	}
	ov := newSessionInfoOverlay(ctx.UITheme(), lines)
	ov.heightFn = overlayHeight(ctx)
	_, err := showFullscreenOverlay(ctx, "Session Info", ov)
	return err
}

// ── /usage (Usage Dashboard overlay) ─────────────────────────────────────────

type usageOverlay struct {
	theme    sdk.UITheme
	provider string
	model    string
	input    int
	output   int
	cacheR   int
	cacheW   int
	cost     float64
	turns    int
	tab      int // 0=Overview, 1=Details
	offset   int
	maxRows  int
	heightFn func() int
}

func newUsageOverlay(theme sdk.UITheme, provider, model string, input, output, cacheR, cacheW, turns int, cost float64) *usageOverlay {
	return &usageOverlay{
		theme:    theme,
		provider: provider,
		model:    model,
		input:    input,
		output:   output,
		cacheR:   cacheR,
		cacheW:   cacheW,
		turns:    turns,
		cost:     cost,
		maxRows:  overlayDefaultMaxRows,
	}
}

func titleCaseProvider(p string) string {
	parts := strings.Split(p, "-")
	for i, part := range parts {
		if len(part) > 0 {
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(parts, " ")
}

func (o *usageOverlay) Render(width int) []string {
	if width < 10 {
		return []string{"Usage"}
	}
	bodyH := max(1, resolveOverlayRows(o.heightFn, o.maxRows)-4)
	title := "Usage"
	if o.tab == 1 {
		title = "Usage · Details"
	}
	provName := titleCaseProvider(o.provider)
	if provName == "" {
		provName = "Provider"
	}
	var body []string
	if o.tab == 0 {
		body = append(body, ansi.Fg(o.theme, "dim", "checked just now"))
		body = append(body, ansi.Fg(o.theme, "success", "✓")+" "+ansi.Bold(o.theme, provName))
		body = append(body, "  "+ansi.Fg(o.theme, "dim", "no data"))
		body = append(body, "")
		if o.turns > 0 {
			body = append(body, fmt.Sprintf("Session: %d turns · %s in / %s out · $%.4f", o.turns, formatCompactTokens(o.input), formatCompactTokens(o.output), o.cost))
		} else {
			body = append(body, ansi.Fg(o.theme, "dim", "No usage history recorded for this session."))
		}
	} else {
		body = append(body, ansi.Bold(o.theme, provName+" Details"))
		body = append(body, "")
		body = append(body, fmt.Sprintf("Model:       %s", o.model))
		body = append(body, fmt.Sprintf("Turns:       %d", o.turns))
		body = append(body, fmt.Sprintf("Input:       %d tokens", o.input))
		body = append(body, fmt.Sprintf("Output:      %d tokens", o.output))
		body = append(body, fmt.Sprintf("Cache Read:  %d tokens", o.cacheR))
		body = append(body, fmt.Sprintf("Cache Write: %d tokens", o.cacheW))
		body = append(body, fmt.Sprintf("Est. Cost:   $%.4f", o.cost))
	}
	for len(body) < bodyH {
		body = append(body, "")
	}
	if len(body) > bodyH {
		o.offset = max(0, min(o.offset, len(body)-bodyH))
		body = body[o.offset : o.offset+bodyH]
	}

	hint := "r refresh · ⏎ details · ⎋ close"
	if o.tab == 1 {
		hint = "r refresh · ⏎ overview · ⎋ close"
	}
	out := make([]string, 0, len(body)+4)
	out = append(out, overlayBoxTop(o.theme, width, title))
	for _, r := range body {
		out = append(out, overlayBoxRow(o.theme, width, r))
	}
	out = append(out, overlayBoxRule(o.theme, width))
	out = append(out, overlayBoxRow(o.theme, width, ansi.Fg(o.theme, "dim", hint)))
	out = append(out, tui.CursorMarker+overlayBoxBottom(o.theme, width))
	return out
}

func (o *usageOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	switch data {
	case "\x1b", "\x03":
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\r", "\n", "\t", "\x1b[C", "\x1b[D": // Enter / Tab / Left / Right toggles Overview/Details
		o.tab = 1 - o.tab
		o.offset = 0
	case "\x1b[B", "j":
		o.offset++
	case "\x1b[A", "k":
		o.offset = max(0, o.offset-1)
	}
	return sdk.RemoteComponentResult{}, nil
}

// ── /tree (Session Tree overlay) ─────────────────────────────────────────────

type treeEntryRow struct {
	id      string
	role    string
	summary string
	active  bool
}

type treeOverlay struct {
	theme    sdk.UITheme
	all      []treeEntryRow
	filter   string // "default" | "all" | "user-only" | "no-tools" | "labeled"
	query    string
	selected int
	maxRows  int
}

func newTreeOverlay(theme sdk.UITheme, branch []sdk.BranchEntry) *treeOverlay {
	rows := make([]treeEntryRow, 0, len(branch))
	for _, e := range branch {
		sum := strings.TrimSpace(strings.ReplaceAll(e.Content, "\n", " "))
		if sum == "" {
			sum = e.Type
		}
		rows = append(rows, treeEntryRow{
			id:      e.ID,
			role:    e.Role,
			summary: sum,
			active:  true,
		})
	}
	return &treeOverlay{
		theme:   theme,
		all:     rows,
		filter:  "default",
		maxRows: 12,
	}
}

func (o *treeOverlay) visibleRows() []treeEntryRow {
	var out []treeEntryRow
	q := strings.ToLower(strings.TrimSpace(o.query))
	for _, r := range o.all {
		switch o.filter {
		case "default":
			if r.role == "" {
				continue
			}
		case "user-only":
			if r.role != "user" {
				continue
			}
		case "no-tools":
			if r.role == "toolResult" {
				continue
			}
		case "labeled":
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(r.summary), q) && !strings.Contains(strings.ToLower(r.role), q) {
			continue
		}
		out = append(out, r)
	}
	return out
}

func (o *treeOverlay) Render(width int) []string {
	if width < 10 {
		return []string{"Session Tree"}
	}
	inner := width - 4
	help := "⏎: switch. ⌥↑/⌥↓: previous/next turn. PgUp/PgDn (←/→): page. Home/End: first/last item. ⇧⏎: summarize & switch. ⇧L: label. ⌥B: graph/entries. ⌃O: filter. ⌥D/⌥T/⌥U/⌥L/⌥A: filter. Type to search"
	searchRow := ansi.Fg(o.theme, "muted", "Search:") + " " + o.query

	vis := o.visibleRows()
	if o.selected >= len(vis) {
		o.selected = max(0, len(vis)-1)
	}

	var body []string
	body = append(body, "")
	if len(vis) == 0 {
		if len(o.all) > 0 {
			body = append(body, ansi.Fg(o.theme, "muted", fmt.Sprintf("%d entries hidden by the current filter [%s]", len(o.all), o.filter)))
			body = append(body, ansi.Fg(o.theme, "dim", "Press ⌥A to show all, ⌥D for default"))
			body = append(body, ansi.Fg(o.theme, "dim", fmt.Sprintf("(0/%d)", len(o.all))))
		} else {
			body = append(body, ansi.Fg(o.theme, "muted", "No session entries yet."))
		}
		body = append(body, "")
	} else {
		start, end := overlayScrollWindow(len(vis), o.selected, o.maxRows, -1)
		for i := start; i < end; i++ {
			r := vis[i]
			prefix := "  "
			if i == o.selected {
				prefix = ansi.Fg(o.theme, "accent", "› ")
			}
			roleTag := r.role
			if roleTag == "" {
				roleTag = "entry"
			}
			line := fmt.Sprintf("%s• [%s] %s", prefix, roleTag, r.summary)
			if i == o.selected {
				line = ansi.Bold(o.theme, line)
			}
			body = append(body, truncateVisibleEllipsis(line, inner))
		}
		body = append(body, ansi.Fg(o.theme, "dim", fmt.Sprintf("(%d/%d) [%s]", o.selected+1, len(vis), o.filter)))
		body = append(body, "")
	}

	out := make([]string, 0, len(body)+6)
	out = append(out, overlayBoxTop(o.theme, width, "Session Tree"))
	out = append(out, overlayBoxRow(o.theme, width, ""))
	out = append(out, overlayBoxRow(o.theme, width, ansi.Fg(o.theme, "muted", truncateVisibleEllipsis(help, inner))))
	out = append(out, overlayBoxRow(o.theme, width, searchRow))
	out = append(out, overlayBoxRule(o.theme, width))
	for _, b := range body {
		out = append(out, overlayBoxRow(o.theme, width, b))
	}
	out = append(out, tui.CursorMarker+overlayBoxBottom(o.theme, width))
	return out
}

func (o *treeOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	vis := o.visibleRows()
	switch data {
	case "\x1b", "\x03":
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\r", "\n":
		if len(vis) > 0 && o.selected < len(vis) {
			return sdk.RemoteComponentResult{Done: true, Value: vis[o.selected].id}, nil
		}
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\x1b[B": // Down
		if len(vis) > 0 {
			o.selected = min(len(vis)-1, o.selected+1)
		}
	case "\x1b[A": // Up
		if len(vis) > 0 {
			o.selected = max(0, o.selected-1)
		}
	case "\x1b[6~", "\x1b[C": // PgDn / Right
		if len(vis) > 0 {
			o.selected = min(len(vis)-1, o.selected+o.maxRows)
		}
	case "\x1b[5~", "\x1b[D": // PgUp / Left
		if len(vis) > 0 {
			o.selected = max(0, o.selected-o.maxRows)
		}
	case "\x1b[H", "\x1b[1~":
		o.selected = 0
	case "\x1b[F", "\x1b[4~":
		if len(vis) > 0 {
			o.selected = len(vis) - 1
		}
	case "\x1ba": // Alt+A -> all
		o.filter = "all"
		o.selected = 0
	case "\x1bd": // Alt+D -> default
		o.filter = "default"
		o.selected = 0
	case "\x1bu": // Alt+U -> user-only
		o.filter = "user-only"
		o.selected = 0
	case "\x1bt": // Alt+T -> no-tools
		o.filter = "no-tools"
		o.selected = 0
	case "\x1bl": // Alt+L -> labeled
		o.filter = "labeled"
		o.selected = 0
	case "\x0f": // Ctrl+O cycles filter
		filters := []string{"default", "no-tools", "user-only", "labeled", "all"}
		for i, f := range filters {
			if f == o.filter {
				o.filter = filters[(i+1)%len(filters)]
				break
			}
		}
		o.selected = 0
	default:
		if next, ok := handleTextEditKey(o.query, data); ok {
			o.query = next
			o.selected = 0
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

func (m *manager) handleTreeCommand(ctx sdk.Context, _ string) error {
	branch, _ := ctx.GetBranch()
	if !ctx.HasUI() {
		notifyInfo(ctx, fmt.Sprintf("Session tree: %d entries.", len(branch)))
		return nil
	}
	ov := newTreeOverlay(ctx.UITheme(), branch)
	val, err := showInlineSheet(ctx, "Session Tree", ov)
	if err != nil {
		return err
	}
	if targetID, ok := val.(string); ok && targetID != "" {
		res, err := ctx.NavigateTree(targetID, nil)
		if err != nil {
			notifyError(ctx, fmt.Sprintf("Failed to navigate tree: %v", err))
			return nil
		}
		if res.Cancelled {
			return nil
		}
	}
	return nil
}

// ── /hub (Agent Hub overlay) ─────────────────────────────────────────────────

type agentHubOverlay struct {
	theme    sdk.UITheme
	snap     surface.AgentHubSnapshot
	tab      int // 0=Agents, 1=Activity
	selected int
	maxRows  int
	heightFn func() int
	// `/` search over the roster: searching is true while the query is edited.
	searching bool
	query     string
}

// agents returns the roster rows the search query keeps. A row matches when its
// id and display name do, or when the task summary shown for it does.
// upstream: packages/coding-agent/src/ui/overlays/pickers/agent-hub.tsx (v19.8.8)
func (o *agentHubOverlay) agents() []surface.AgentHubItem {
	terms := strings.Fields(strings.ToLower(o.query))
	if len(terms) == 0 {
		return o.snap.Agents
	}
	matches := func(text string) bool {
		text = strings.ToLower(text)
		for _, term := range terms {
			if !strings.Contains(text, term) {
				return false
			}
		}
		return true
	}
	var out []surface.AgentHubItem
	for _, ag := range o.snap.Agents {
		if matches(ag.ID+" "+ag.DisplayName) || (ag.Task != "" && matches(ag.Task)) {
			out = append(out, ag)
		}
	}
	return out
}

func newAgentHubOverlay(theme sdk.UITheme, snap surface.AgentHubSnapshot) *agentHubOverlay {
	tab := 1 // Match omp: opens on Activity when no subagents are active, or Agents when subagents exist
	if len(snap.Agents) > 0 {
		tab = 0
	}
	return &agentHubOverlay{
		theme:   theme,
		snap:    snap,
		tab:     tab,
		maxRows: overlayDefaultMaxRows,
	}
}

func (o *agentHubOverlay) Render(width int) []string {
	if width < 10 {
		return []string{"Agent Hub"}
	}
	bodyH := max(1, resolveOverlayRows(o.heightFn, o.maxRows)-4)
	agents := o.agents()
	if o.tab == 0 {
		// Agents tab: omp's two-pane split (Roster on left, Inspector on right).
		leftW := (width * 60) / 100
		if leftW < 30 {
			leftW = 30
		}
		rightW := max(16, width-leftW-3)
		leftInner := max(10, leftW-2)
		rightInner := max(10, rightW-2)

		var leftRows []string
		leftRows = append(leftRows, ansi.Bold(o.theme, "Roster")+" ·  "+ansi.Fg(o.theme, "accent", "Flat")+" / "+ansi.Fg(o.theme, "dim", "By parent"))
		leftRows = append(leftRows, ansi.Fg(o.theme, "dim", fmt.Sprintf("Usage — · %d/%d measured", len(o.snap.Agents), len(o.snap.Agents))))
		if o.searching || o.query != "" {
			leftRows = append(leftRows, overlayQueryRow(o.theme, "/"+o.query, "", leftInner))
		} else {
			leftRows = append(leftRows, "")
		}
		if len(o.snap.Agents) > 0 && len(agents) == 0 {
			leftRows = append(leftRows, ansi.Fg(o.theme, "dim", "○ No agents match the search"))
		} else if len(o.snap.Agents) == 0 {
			leftRows = append(leftRows, ansi.Fg(o.theme, "dim", "○ No agents in this session"))
			leftRows = append(leftRows, truncateVisibleEllipsis(ansi.Fg(o.theme, "dim", "Finished, parked, and killed subagents remain with the session that created them."), leftInner))
			leftRows = append(leftRows, truncateVisibleEllipsis(ansi.Fg(o.theme, "dim", "Resume that session with --continue, or spawn a task here."), leftInner))
		} else {
			for i, ag := range agents {
				ptr := "  "
				if i == o.selected {
					ptr = ansi.Fg(o.theme, "accent", "❯ ")
				}
				name := ag.DisplayName
				if name == "" {
					name = ag.ID
				}
				leftRows = append(leftRows, truncateVisibleEllipsis(fmt.Sprintf("%s[%s] %s (%s) %s", ptr, ag.Status, name, ag.AgentType, ag.Model), leftInner))
			}
		}
		for len(leftRows) < bodyH {
			leftRows = append(leftRows, "")
		}

		var rightRows []string
		if len(agents) == 0 || o.selected >= len(agents) {
			rightRows = append(rightRows, ansi.Fg(o.theme, "dim", "Select an agent to inspect"))
		} else {
			ag := agents[o.selected]
			name := ag.DisplayName
			if name == "" {
				name = ag.ID
			}
			rightRows = append(rightRows, ansi.Bold(o.theme, name))
			rightRows = append(rightRows, ansi.Fg(o.theme, "dim", fmt.Sprintf("%s · %s · %s", ag.Status, ag.AgentType, ag.Model)))
			if ag.Task != "" {
				rightRows = append(rightRows, "")
				for _, w := range wrapPlainLine(ag.Task, rightInner) {
					rightRows = append(rightRows, w)
				}
			}
		}
		for len(rightRows) < bodyH {
			rightRows = append(rightRows, "")
		}

		out := make([]string, 0, bodyH+4)
		out = append(out, overlayBoxTopSplit(o.theme, leftW, rightW, "Agent Hub"))
		for i := range bodyH {
			out = append(out, overlayBoxRowSplit(o.theme, leftW, rightW, leftRows[i], rightRows[i]))
		}
		out = append(out, overlayBoxRule(o.theme, width))
		out = append(out, overlayBoxRow(o.theme, width, ansi.Fg(o.theme, "dim", "2:activity  j/k:select  ⏎:focus  r:revive  x:kill  t:tree  /:search  ⎋:close")))
		out = append(out, tui.CursorMarker+overlayBoxBottom(o.theme, width))
		return out
	}

	t1 := " 1 Agents "
	t2 := " 2 Activity "
	t1 = ansi.Fg(o.theme, "muted", t1)
	t2 = ansi.Bold(o.theme, ansi.Fg(o.theme, "accent", t2))
	tabRow := t1 + ansi.Fg(o.theme, "dim", " · ") + t2
	filterRow := ansi.Fg(o.theme, "dim", "all agents · all · following · search: —")

	var body []string
	body = append(body, tabRow)
	body = append(body, filterRow)
	body = append(body, "")
	body = append(body, ansi.Fg(o.theme, "muted", "No agent activity recorded yet"))
	for len(body) < bodyH {
		body = append(body, "")
	}
	if len(body) > bodyH {
		body = body[:bodyH]
	}

	out := make([]string, 0, len(body)+4)
	out = append(out, overlayBoxTop(o.theme, width, "Agent Hub"))
	for _, r := range body {
		out = append(out, overlayBoxRow(o.theme, width, r))
	}
	out = append(out, overlayBoxRule(o.theme, width))
	out = append(out, overlayBoxRow(o.theme, width, ansi.Fg(o.theme, "dim", truncateVisibleEllipsis("1:agents  j/k:select  ⏎:transcript  ␣:follow  f:filter  s:scope  /:search  ⎋:close", width-4))))
	out = append(out, tui.CursorMarker+overlayBoxBottom(o.theme, width))
	return out
}

func (o *agentHubOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	if o.searching {
		switch data {
		case "\x03":
			return sdk.RemoteComponentResult{Done: true}, nil
		case "\x1b":
			// Escape leaves the search and shows the whole roster again.
			o.searching = false
			o.query = ""
			o.selected = 0
		case "\r", "\n":
			o.searching = false
		case "\x1b[B":
			if n := len(o.agents()); n > 0 {
				o.selected = min(n-1, o.selected+1)
			}
		case "\x1b[A":
			o.selected = max(0, o.selected-1)
		default:
			if next, ok := handleTextEditKey(o.query, data); ok {
				o.query = next
				o.selected = 0
			}
		}
		return sdk.RemoteComponentResult{}, nil
	}
	agents := o.agents()
	switch data {
	case "\x03":
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\x1b":
		if o.query != "" {
			o.query = ""
			o.selected = 0
			break
		}
		return sdk.RemoteComponentResult{Done: true}, nil
	case "/":
		if o.tab == 0 {
			o.searching = true
			o.selected = 0
		}
	case "1":
		o.tab = 0
		o.selected = 0
	case "2":
		o.tab = 1
		o.selected = 0
	case "\t", "\x1b[C", "\x1b[D":
		o.tab = 1 - o.tab
		o.selected = 0
	case "\x1b[B", "j":
		if len(agents) > 0 {
			o.selected = min(len(agents)-1, o.selected+1)
		}
	case "\x1b[A", "k":
		o.selected = max(0, o.selected-1)
	case "\x1b[H", "\x1b[1~", "\x1bOH":
		o.selected = 0
	case "\x1b[F", "\x1b[4~", "\x1bOF":
		if len(agents) > 0 {
			o.selected = len(agents) - 1
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

// ── /resume (Resume Session overlay) ─────────────────────────────────────────

type resumeSessionRow struct {
	path    string
	title   string
	age     string
	size    string
	model   string
	modTime time.Time
}

type resumeOverlay struct {
	theme    sdk.UITheme
	sessions []resumeSessionRow
	query    string
	selected int
	maxRows  int
	heightFn func() int
	scopeAll bool
}

func formatRelativeAge(t time.Time) string {
	d := time.Since(t)
	if d < time.Minute {
		return "now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	days := int(d.Hours() / 24)
	if days < 7 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dw", days/7)
}

func formatFileBytes(n int64) string {
	if n >= 1024*1024 {
		return fmt.Sprintf("%.1fMB", float64(n)/(1024*1024))
	}
	if n >= 1024 {
		return fmt.Sprintf("%.1fKB", float64(n)/1024)
	}
	return fmt.Sprintf("%dB", n)
}

func readSessionRowMeta(path string) (title, model string) {
	title = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	f, err := os.Open(path)
	if err != nil {
		return title, ""
	}
	defer f.Close()
	buf := make([]byte, 32*1024)
	n, _ := f.Read(buf)
	for _, line := range strings.Split(string(buf[:n]), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.Contains(line, `"type":"session_info"`) || strings.Contains(line, `"type":"title_change"`) {
			if idx := strings.Index(line, `"name":"`); idx >= 0 {
				rest := line[idx+8:]
				if end := strings.IndexByte(rest, '"'); end > 0 {
					title = rest[:end]
				}
			} else if idx := strings.Index(line, `"title":"`); idx >= 0 {
				rest := line[idx+9:]
				if end := strings.IndexByte(rest, '"'); end > 0 {
					title = rest[:end]
				}
			}
		}
		if model == "" && strings.Contains(line, `"modelId":"`) {
			if idx := strings.Index(line, `"modelId":"`); idx >= 0 {
				rest := line[idx+11:]
				if end := strings.IndexByte(rest, '"'); end > 0 {
					model = rest[:end]
				}
			}
		}
	}
	return title, model
}

func scanResumeSessions(ctx sdk.Context) []resumeSessionRow {
	var dirs []string
	seenDirs := map[string]bool{}
	addDir := func(d string) {
		if d == "" {
			return
		}
		clean := filepath.Clean(d)
		if !seenDirs[clean] {
			seenDirs[clean] = true
			dirs = append(dirs, clean)
		}
	}
	// 1. Live session directory from PiG's SessionManager.
	if d, err := ctx.SessionManager().GetSessionDir(); err == nil && d != "" {
		addDir(d)
	}
	// 2. Default PiG session directory (`--<encoded-cwd>--`) under agentDir.
	cwd := ctx.Cwd()
	if agentDir := sessionPinsDir(ctx); agentDir != "" && cwd != "" {
		s := strings.TrimLeft(cwd, `/\`)
		enc := strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(s)
		addDir(filepath.Join(agentDir, "sessions", "--"+enc+"--"))
	}
	// 3. omp session directories (`-<rel-from-home>` and `--<encoded-cwd>--` under ~/.omp/agent/sessions),
	// imported on demand via ompsession.Mirror when chosen.
	if home, err := os.UserHomeDir(); err == nil && home != "" && cwd != "" {
		for _, d := range ompsession.SourceDirs(home, cwd) {
			addDir(d)
		}
	}
	var rows []resumeSessionRow
	seenFiles := map[string]bool{}
	for _, dir := range dirs {
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			full := filepath.Join(dir, f.Name())
			if seenFiles[full] {
				continue
			}
			seenFiles[full] = true
			info, err := f.Info()
			if err != nil {
				continue
			}
			title, model := readSessionRowMeta(full)
			rows = append(rows, resumeSessionRow{
				path:    full,
				title:   title,
				age:     formatRelativeAge(info.ModTime()),
				size:    formatFileBytes(info.Size()),
				model:   model,
				modTime: info.ModTime(),
			})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].modTime.After(rows[j].modTime)
	})
	return rows
}

func newResumeOverlay(theme sdk.UITheme, sessions []resumeSessionRow) *resumeOverlay {
	return &resumeOverlay{
		theme:    theme,
		sessions: sessions,
		maxRows:  overlayDefaultMaxRows,
	}
}

func (o *resumeOverlay) filtered() []resumeSessionRow {
	q := strings.ToLower(strings.TrimSpace(o.query))
	if q == "" {
		return o.sessions
	}
	var out []resumeSessionRow
	for _, s := range o.sessions {
		if strings.Contains(strings.ToLower(s.title), q) || strings.Contains(strings.ToLower(s.model), q) {
			out = append(out, s)
		}
	}
	return out
}

func (o *resumeOverlay) Render(width int) []string {
	if width < 10 {
		return []string{"Resume Session"}
	}
	inner := width - 4
	title := "Resume Session (current folder)"
	if o.scopeAll {
		title = "Resume Session (all folders)"
	}
	vis := o.filtered()
	if o.selected >= len(vis) {
		o.selected = max(0, len(vis)-1)
	}
	bodyH := max(1, resolveOverlayRows(o.heightFn, o.maxRows)-6) // top, blank, search, blank, hint, bottom
	var rows []string
	if len(vis) == 0 {
		rows = append(rows, ansi.Fg(o.theme, "muted", "  No sessions found"))
	} else {
		start, end := overlayScrollWindow(len(vis), o.selected, bodyH, -1)
		for i := start; i < end; i++ {
			s := vis[i]
			ptr := overlayNoPointer
			if i == o.selected {
				ptr = ansi.Fg(o.theme, "accent", overlayPointer)
			}
			meta := s.age + "  " + s.size
			if s.model != "" {
				meta += "  " + s.model
			}
			metaStyled := ansi.Fg(o.theme, "dim", meta)
			avail := max(8, inner-tui.VisibleWidth(ptr)-tui.VisibleWidth(meta)-2)
			ttl := truncateVisibleEllipsis(s.title, avail)
			if i == o.selected {
				ttl = ansi.Fg(o.theme, "accent", ttl)
			}
			pad := strings.Repeat(" ", max(1, inner-tui.VisibleWidth(ptr)-tui.VisibleWidth(ttl)-tui.VisibleWidth(meta)))
			rows = append(rows, ptr+ttl+pad+metaStyled)
		}
	}
	for len(rows) < bodyH {
		rows = append(rows, "")
	}

	out := make([]string, 0, len(rows)+6)
	out = append(out, overlayBoxTop(o.theme, width, title))
	out = append(out, overlayBoxRow(o.theme, width, ""))
	out = append(out, overlayBoxRow(o.theme, width, overlayQueryRow(o.theme, o.query, "", inner)))
	out = append(out, overlayBoxRow(o.theme, width, ""))
	for _, r := range rows {
		out = append(out, overlayBoxRow(o.theme, width, r))
	}
	out = append(out, overlayBoxRow(o.theme, width, ansi.Fg(o.theme, "dim", "[⌫/⌦ delete · F2 rename · ⌥K pin · ⏎ select · ⇥ all projects · ⎋ cancel]")))
	out = append(out, tui.CursorMarker+overlayBoxBottom(o.theme, width))
	return out
}

func (o *resumeOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	vis := o.filtered()
	switch data {
	case "\x1b", "\x03":
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\r", "\n":
		if len(vis) > 0 && o.selected < len(vis) {
			return sdk.RemoteComponentResult{Done: true, Value: vis[o.selected].path}, nil
		}
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\t":
		o.scopeAll = !o.scopeAll
	case "\x1b[B":
		if len(vis) > 0 {
			o.selected = min(len(vis)-1, o.selected+1)
		}
	case "\x1b[A":
		if len(vis) > 0 {
			o.selected = max(0, o.selected-1)
		}
	case "\x1b[6~":
		if len(vis) > 0 {
			o.selected = min(len(vis)-1, o.selected+10)
		}
	case "\x1b[5~":
		if len(vis) > 0 {
			o.selected = max(0, o.selected-10)
		}
	case "\x1b[H", "\x1b[1~":
		o.selected = 0
	case "\x1b[F", "\x1b[4~":
		if len(vis) > 0 {
			o.selected = len(vis) - 1
		}
	default:
		if next, ok := handleTextEditKey(o.query, data); ok {
			o.query = next
			o.selected = 0
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

func (m *manager) handleResumeCommand(ctx sdk.Context, _ string) error {
	sessions := scanResumeSessions(ctx)
	if !ctx.HasUI() {
		notifyInfo(ctx, fmt.Sprintf("Found %d session(s).", len(sessions)))
		return nil
	}
	ov := newResumeOverlay(ctx.UITheme(), sessions)
	ov.heightFn = overlayHeight(ctx)
	val, err := showFullscreenOverlay(ctx, "Resume Session", ov)
	if err != nil {
		return err
	}
	if chosen, ok := val.(string); ok && chosen != "" {
		target := chosen
		if strings.Contains(filepath.ToSlash(chosen), "/.omp/agent/sessions/") {
			if dir, derr := ctx.SessionManager().GetSessionDir(); derr == nil && dir != "" {
				mirror := ompsession.OpenMirror(dir)
				if dst, _, merr := mirror.Sync(chosen, ompsession.Options{}); merr == nil {
					_ = mirror.Save()
					target = dst
				}
			}
		}
		_, err = ctx.SwitchSession(target, nil)
		return err
	}
	return nil
}
