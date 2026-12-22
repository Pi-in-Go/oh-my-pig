package modes

import (
	"math"
	"strings"
	"unicode/utf8"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ansi"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/legacykeys"
)

// Shared overlay primitives ported from omp 19.4.7:
//   - packages/tui/src/term/painters/picker.ts (boxTop, boxRow, boxRule, boxBottom,
//     scrollWindow, scrollbar, selectRow, inlineRow, queryRow, pointer)
//   - packages/coding-agent/src/ui/styles/panels/report-panel.ts (ReportPanel frame)
//   - packages/coding-agent/src/ui/styles/panels/common.ts (boxRows)

const (
	overlayDefaultMaxRows = 40
	overlayPointer        = "❯ "
	overlayNoPointer      = "  "
)

// overlayBoxTop draws `╭─ title ──╮` (title in bold accent, truncated to fit).
func overlayBoxTop(theme sdk.UITheme, width int, title string) string {
	if width < 2 {
		return ansi.Fg(theme, "border", strings.Repeat("╭", max(0, width)))
	}
	if title == "" {
		return ansi.Fg(theme, "border", "╭"+strings.Repeat("─", width-2)+"╮")
	}
	room := max(0, width-4)
	label := truncateVisibleEllipsis(" "+title+" ", room)
	fill := max(0, width-3-tui.VisibleWidth(label))
	return ansi.Fg(theme, "border", "╭─") +
		ansi.Bold(theme, ansi.Fg(theme, "accent", label)) +
		ansi.Fg(theme, "border", strings.Repeat("─", fill)+"╮")
}

// overlayBoxTopSplit draws a two-pane top border: `╭─ title ──┬──╮`.
func overlayBoxTopSplit(theme sdk.UITheme, leftW, rightW int, title string) string {
	// Total width = 1 (╭) + leftW + 1 (┬) + rightW + 1 (╮)
	if title == "" {
		return ansi.Fg(theme, "border", "╭"+strings.Repeat("─", max(0, leftW))+"┬"+strings.Repeat("─", max(0, rightW))+"╮")
	}
	room := max(0, leftW-2)
	label := truncateVisibleEllipsis(" "+title+" ", room)
	fill := max(0, leftW-1-tui.VisibleWidth(label))
	return ansi.Fg(theme, "border", "╭─") +
		ansi.Bold(theme, ansi.Fg(theme, "accent", label)) +
		ansi.Fg(theme, "border", strings.Repeat("─", fill)+"┬"+strings.Repeat("─", max(0, rightW))+"╮")
}

// overlayBoxBottomSplit draws a two-pane bottom border: `╰──┴──╯`.
func overlayBoxBottomSplit(theme sdk.UITheme, leftW, rightW int) string {
	return ansi.Fg(theme, "border", "╰"+strings.Repeat("─", max(0, leftW))+"┴"+strings.Repeat("─", max(0, rightW))+"╯")
}

// overlayBoxRow draws `│ content │`, padded or truncated to width-4.
func overlayBoxRow(theme sdk.UITheme, width int, content string) string {
	inner := max(0, width-4)
	v := ansi.Fg(theme, "border", "│")
	fit := truncateVisiblePlain(content, inner)
	pad := strings.Repeat(" ", max(0, inner-tui.VisibleWidth(fit)))
	return v + " " + fit + pad + " " + v
}

// overlayBoxRowSplit draws `│ left │ right │` where left fits in leftW-2 and right in rightW-2.
func overlayBoxRowSplit(theme sdk.UITheme, leftW, rightW int, left, right string) string {
	v := ansi.Fg(theme, "border", "│")
	lInner := max(0, leftW-2)
	rInner := max(0, rightW-2)
	lFit := truncateVisiblePlain(left, lInner)
	lPad := strings.Repeat(" ", max(0, lInner-tui.VisibleWidth(lFit)))
	rFit := truncateVisiblePlain(right, rInner)
	rPad := strings.Repeat(" ", max(0, rInner-tui.VisibleWidth(rFit)))
	return v + " " + lFit + lPad + " " + v + " " + rFit + rPad + " " + v
}

// overlayBoxRule draws `├──┤`.
func overlayBoxRule(theme sdk.UITheme, width int) string {
	return ansi.Fg(theme, "border", "├"+strings.Repeat("─", max(0, width-2))+"┤")
}

// overlayBoxRuleSplit draws `├──┬──┤`.
func overlayBoxRuleSplit(theme sdk.UITheme, leftW, rightW int) string {
	return ansi.Fg(theme, "border", "├"+strings.Repeat("─", max(0, leftW))+"┬"+strings.Repeat("─", max(0, rightW))+"┤")
}

// overlayBoxBottom draws `╰──╯`.
func overlayBoxBottom(theme sdk.UITheme, width int) string {
	return ansi.Fg(theme, "border", "╰"+strings.Repeat("─", max(0, width-2))+"╯")
}

// overlayScrollWindow computes the visible slice [start, end) of total rows showing index.
// When from < 0 (initial open), centers index; otherwise scrolls minimally to keep index visible.
func overlayScrollWindow(total, index, visible, from int) (start, end int) {
	if total <= visible {
		return 0, total
	}
	at := max(0, min(index, total-1))
	last := total - visible
	if from < 0 {
		start = at - visible/2
	} else {
		start = from
		if at < start {
			start = at
		} else if at >= start+visible {
			start = at - visible + 1
		}
	}
	start = max(0, min(start, last))
	return start, start + visible
}

// overlayScrollbar renders height scrollbar cells (accent █ thumb on dim │ track).
func overlayScrollbar(theme sdk.UITheme, total, start, visible, height int, trackToken string) []string {
	if height <= 0 {
		return nil
	}
	if trackToken == "" {
		trackToken = "dim"
	}
	thumb := max(1, min(height, (height*visible)/max(1, total)))
	travel := height - thumb
	rng := max(1, total-visible)
	top := min(travel, int(math.Round(float64(start*travel)/float64(rng))))
	out := make([]string, height)
	for i := range height {
		if i >= top && i < top+thumb {
			out[i] = ansi.Fg(theme, "accent", "█")
		} else {
			out[i] = ansi.Fg(theme, trackToken, "│")
		}
	}
	return out
}

// overlaySelectRow renders a picker column row: pointer + label in labelW + detail.
// Matches picker.ts:245-267.
func overlaySelectRow(theme sdk.UITheme, label, detail string, selected bool, width, labelW int) string {
	lead := overlayNoPointer
	if selected {
		lead = overlayPointer
	}
	leadW := tui.VisibleWidth(lead)
	if labelW <= 0 {
		labelW = 32
	}
	if detail != "" && width > 40 {
		col := max(1, min(labelW, width-leadW-4))
		shown := truncateVisiblePlain(label, max(1, col-2))
		gap := strings.Repeat(" ", max(1, col-tui.VisibleWidth(shown)))
		room := width - leadW - tui.VisibleWidth(shown) - len(gap) - 2
		if room > 10 {
			cut := truncateVisiblePlain(detail, room)
			if selected {
				return ansi.Fg(theme, "accent", lead+shown+gap+cut)
			}
			return lead + shown + ansi.Fg(theme, "muted", gap+cut)
		}
	}
	shown := truncateVisiblePlain(label, max(1, width-leadW-2))
	if selected {
		return ansi.Fg(theme, "accent", lead+shown)
	}
	return lead + shown
}

// overlayQueryRow draws `> query` with muted placeholder when query is empty.
func overlayQueryRow(theme sdk.UITheme, query, placeholder string, width int) string {
	text := query
	if text == "" && placeholder != "" {
		text = ansi.Fg(theme, "muted", placeholder)
	}
	return truncateVisibleEllipsis("> "+text, width)
}

// truncateVisiblePlain truncates s to at most maxW visible cells without adding an ellipsis.
func truncateVisiblePlain(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if tui.VisibleWidth(s) <= maxW {
		return s
	}
	return tui.TruncateToWidth(s, maxW, "", false)
}

// truncateVisibleEllipsis truncates s to at most maxW visible cells with `…`.
func truncateVisibleEllipsis(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if tui.VisibleWidth(s) <= maxW {
		return s
	}
	return tui.TruncateToWidth(s, maxW, "…", false)
}

// reportOverlay is omp's reusable framed scrolling report panel (`ReportPanel` /
// `omp.report`), used by `/hotkeys`, `/changelog`, `/mcp`, and other scrollable
// report screens.
type reportOverlay struct {
	theme     sdk.UITheme
	title     string
	buildBody func(bodyWidth int) []string
	maxRows   int
	heightFn  func() int
	offset    int
	maxOffset int
}

func overlayHeight(ctx sdk.Context) func() int {
	return func() int {
		if h := ctx.Height(); h > 0 {
			return h
		}
		return overlayDefaultMaxRows
	}
}

func resolveOverlayRows(heightFn func() int, fallback int) int {
	if heightFn != nil {
		if h := heightFn(); h > 0 {
			return h
		}
	}
	if fallback > 0 {
		return fallback
	}
	return overlayDefaultMaxRows
}

func newReportOverlay(theme sdk.UITheme, title string, buildBody func(bodyWidth int) []string) *reportOverlay {
	return &reportOverlay{
		theme:     theme,
		title:     title,
		buildBody: buildBody,
		maxRows:   overlayDefaultMaxRows,
	}
}

func (o *reportOverlay) Render(width int) []string {
	if width < 6 {
		return []string{o.title}
	}
	innerW := width - 4
	rows := resolveOverlayRows(o.heightFn, o.maxRows)
	maxBodyRows := max(1, rows-5)
	body := o.buildBody(innerW)
	scrollable := len(body) > maxBodyRows
	if scrollable {
		body = o.buildBody(innerW - 1)
	}

	visible := body
	o.maxOffset = 0
	if scrollable {
		total := len(body)
		o.maxOffset = max(0, total-maxBodyRows)
		o.offset = max(0, min(o.offset, o.maxOffset))
		bar := overlayScrollbar(o.theme, total, o.offset, maxBodyRows, maxBodyRows, "dim")
		slice := body[o.offset:min(total, o.offset+maxBodyRows)]
		visible = make([]string, len(slice))
		for i, row := range slice {
			fit := truncateVisiblePlain(row, innerW-1)
			pad := strings.Repeat(" ", max(0, innerW-1-tui.VisibleWidth(fit)))
			visible[i] = fit + pad + bar[i]
		}
	}

	footerText := "⎋ to close"
	if scrollable {
		footerText = "PgUp/PgDn scroll · ⎋ to close"
	}
	footer := ansi.Fg(o.theme, "muted", footerText)

	out := make([]string, 0, len(visible)+5)
	out = append(out, overlayBoxTop(o.theme, width, o.title))
	out = append(out, overlayBoxRow(o.theme, width, ""))
	for _, r := range visible {
		out = append(out, overlayBoxRow(o.theme, width, r))
	}
	out = append(out, overlayBoxRow(o.theme, width, ""))
	out = append(out, overlayBoxRow(o.theme, width, footer))
	out = append(out, tui.CursorMarker+overlayBoxBottom(o.theme, width))
	return out
}

func (o *reportOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	pageStep := max(1, resolveOverlayRows(o.heightFn, o.maxRows)-6)
	switch data {
	case "\x1b", "\x03": // Esc, Ctrl+C
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\x1b[6~", " ", "\x06": // PgDn, Space, Ctrl+F
		o.offset = min(o.maxOffset, o.offset+pageStep)
	case "\x1b[5~", "\x02": // PgUp, Ctrl+B
		o.offset = max(0, o.offset-pageStep)
	case "\x1b[B", "j": // Down
		o.offset = min(o.maxOffset, o.offset+1)
	case "\x1b[A", "k": // Up
		o.offset = max(0, o.offset-1)
	case "\x1b[H", "\x1b[1~", "g": // Home
		o.offset = 0
	case "\x1b[F", "\x1b[4~", "G": // End
		o.offset = o.maxOffset
	}
	return sdk.RemoteComponentResult{}, nil
}

// showFullscreenOverlay mounts a component at 100% width & height via ctx.Custom.
func showFullscreenOverlay(ctx sdk.Context, title string, comp any) (any, error) {
	pct100 := sdk.OverlayPercent(100)
	return ctx.Custom(legacykeys.Of(comp), sdk.RemoteOverlayOptions{
		Title:          title,
		Overlay:        true,
		WidthFraction:  1.0,
		HeightFraction: 1.0,
		OverlayOptions: &sdk.OverlayOptions{
			Width:     pct100,
			MaxHeight: pct100,
			Anchor:    "center",
		},
	})
}

// showInlineSheet mounts a compact inline component (Overlay: false) in the
// editor slot, matching omp's `#showInEditorArea` for /effort, /debug, /goal, /tree.
// Hides `omp-status-band` while the sheet is open and restores it on close.
func showInlineSheet(ctx sdk.Context, title string, comp any) (any, error) {
	ansi.HideStatusBand(ctx)
	defer ansi.RestoreStatusBand(ctx)
	return ctx.Custom(legacykeys.Of(comp), sdk.RemoteOverlayOptions{
		Title:   title,
		Overlay: false,
	})
}

// showCompactOverlay mounts a bottom-anchored overlay.
func showCompactOverlay(ctx sdk.Context, title string, comp any) (any, error) {
	pct100 := sdk.OverlayPercent(100)
	return ctx.Custom(legacykeys.Of(comp), sdk.RemoteOverlayOptions{
		Title:          title,
		Overlay:        true,
		WidthFraction:  1.0,
		HeightFraction: 1.0,
		OverlayOptions: &sdk.OverlayOptions{
			Width:     pct100,
			MaxHeight: pct100,
			Anchor:    "bottom-center",
		},
	})
}

// handleTextEditKey applies printable runes and Backspace to a single-line query string.
// Returns (nextQuery, handled).
func handleTextEditKey(query, data string) (string, bool) {
	if data == "\x7f" || data == "\x08" { // Backspace
		if len(query) == 0 {
			return query, true
		}
		_, size := utf8.DecodeLastRuneInString(query)
		return query[:len(query)-size], true
	}
	if data == "\x15" { // Ctrl+U clear
		return "", true
	}
	if len(data) > 0 && !strings.HasPrefix(data, "\x1b") {
		r, size := utf8.DecodeRuneInString(data)
		if size == len(data) && r >= 0x20 && r != 0x7f {
			return query + data, true
		}
	}
	return query, false
}

// renderBoxedTable renders a 2-column markdown-style box table matching omp's
// markdown table renderer (`┌───┬───┐ │ Key │ Action │ ├───┼───┤ ... └───┴───┘`).
func renderBoxedTable(theme sdk.UITheme, headers [2]string, rows [][2]string, maxWidth int) []string {
	c0 := tui.VisibleWidth(headers[0])
	c1 := tui.VisibleWidth(headers[1])
	for _, r := range rows {
		if w := tui.VisibleWidth(r[0]); w > c0 {
			c0 = w
		}
		if w := tui.VisibleWidth(r[1]); w > c1 {
			c1 = w
		}
	}
	// Total width = 1(┌) + (c0+2) + 1(┬) + (c1+2) + 1(┐) = c0 + c1 + 7
	if maxWidth > 10 && c0+c1+7 > maxWidth {
		avail := maxWidth - 7
		if c0 > 34 {
			c0 = 34
		}
		c1 = max(4, avail-c0)
	}
	bdr := func(s string) string { return ansi.Fg(theme, "border", s) }
	top := bdr("┌" + strings.Repeat("─", c0+2) + "┬" + strings.Repeat("─", c1+2) + "┐")
	mid := bdr("├" + strings.Repeat("─", c0+2) + "┼" + strings.Repeat("─", c1+2) + "┤")
	bot := bdr("└" + strings.Repeat("─", c0+2) + "┴" + strings.Repeat("─", c1+2) + "┘")
	v := bdr("│")
	emitRow := func(a, b string, bold bool) []string {
		al := wrapPlainLine(a, c0)
		bl := wrapPlainLine(b, c1)
		n := max(len(al), len(bl))
		lines := make([]string, 0, n)
		for i := range n {
			at, bt := "", ""
			if i < len(al) {
				at = al[i]
			}
			if i < len(bl) {
				bt = bl[i]
			}
			af := truncateVisiblePlain(at, c0)
			bf := truncateVisiblePlain(bt, c1)
			ap := strings.Repeat(" ", max(0, c0-tui.VisibleWidth(af)))
			bp := strings.Repeat(" ", max(0, c1-tui.VisibleWidth(bf)))
			if bold {
				af = ansi.Bold(theme, af)
				bf = ansi.Bold(theme, bf)
			}
			lines = append(lines, v+" "+af+ap+" "+v+" "+bf+bp+" "+v)
		}
		return lines
	}

	out := make([]string, 0, len(rows)*2+3)
	out = append(out, top)
	out = append(out, emitRow(headers[0], headers[1], true)...)
	for _, r := range rows {
		out = append(out, mid)
		out = append(out, emitRow(r[0], r[1], false)...)
	}
	out = append(out, bot)
	return out
}
