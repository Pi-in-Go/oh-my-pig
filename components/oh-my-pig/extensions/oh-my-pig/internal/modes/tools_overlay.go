package modes

import (
	"fmt"
	"math"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ansi"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/legacykeys"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/toolcmd"
)

// toolsOverlay implements omp 19.4.7's framed `Available Tools` overlay
// (report-panel.ts + markdown table with Tool/Description columns, scrollbar,
// and `PgUp/PgDn scroll · ⎋ to close` footer).
// upstream:
//   - packages/coding-agent/src/modes/controllers/command-controller.ts:1060-1066
//   - packages/coding-agent/src/ui/styles/panels/report-panel.ts:1-32
type toolsOverlay struct {
	theme      sdk.UITheme
	title      string
	rows       []toolsTableRow
	offset     int
	maxRows    int
	heightFn   func() int
	cachedW    int
	cachedBody []string
	maxOffset  int
}

type toolsTableRow struct {
	name string
	desc string
}

func newToolsOverlay(theme sdk.UITheme, active []sdk.ToolInfo, mounted []toolcmd.CommandEntry) *toolsOverlay {
	rows := make([]toolsTableRow, 0, len(active)+len(mounted))
	for _, t := range active {
		desc := escapeToolsMarkdownCell(t.Description)
		if desc == "" {
			desc = "No description provided."
		}
		rows = append(rows, toolsTableRow{name: t.Name, desc: desc})
	}
	for _, m := range mounted {
		desc := escapeToolsMarkdownCell(m.Summary)
		if desc == "" {
			desc = "No description provided."
		}
		rows = append(rows, toolsTableRow{name: m.Name, desc: desc})
	}
	return &toolsOverlay{
		theme:   theme,
		title:   "Available Tools",
		rows:    rows,
		maxRows: 40,
	}
}

func (o *toolsOverlay) buildBody(bodyWidth int) []string {
	if o.cachedW == bodyWidth && o.cachedBody != nil {
		return o.cachedBody
	}
	if len(o.rows) == 0 {
		o.cachedW = bodyWidth
		o.cachedBody = []string{"No tools are currently visible to the agent."}
		return o.cachedBody
	}

	// Column widths: Tool column fits widest tool name (min 4 for "Tool"),
	// Description gets the remaining width inside `┌─┬─┐`.
	toolColW := 4
	for _, r := range o.rows {
		if w := tui.VisibleWidth(r.name); w > toolColW {
			toolColW = w
		}
	}
	if toolColW > 24 {
		toolColW = 24
	}
	// Table horizontal overhead: "│ " + toolColW + " │ " + descColW + " │" = toolColW + descColW + 7
	descColW := bodyWidth - toolColW - 7
	if descColW < 10 {
		descColW = 10
	}

	topBorder := "┌" + strings.Repeat("─", toolColW+2) + "┬" + strings.Repeat("─", descColW+2) + "┐"
	midBorder := "├" + strings.Repeat("─", toolColW+2) + "┼" + strings.Repeat("─", descColW+2) + "┤"
	botBorder := "└" + strings.Repeat("─", toolColW+2) + "┴" + strings.Repeat("─", descColW+2) + "┘"

	var lines []string
	lines = append(lines, topBorder)

	// Header row: bold yellow/warning ("Tool" / "Description") matching omp's markdown table header.
	hdrTool := ansi.Bold(o.theme, ansi.Fg(o.theme, "pythonMode", padRightVisible("Tool", toolColW)))
	hdrDesc := ansi.Bold(o.theme, ansi.Fg(o.theme, "pythonMode", padRightVisible("Description", descColW)))
	lines = append(lines, "│ "+hdrTool+" │ "+hdrDesc+" │")
	lines = append(lines, midBorder)

	for i, r := range o.rows {
		if i > 0 {
			lines = append(lines, midBorder)
		}
		wrapped := wrapStyledInlineBackticks(o.theme, r.desc, descColW)
		if len(wrapped) == 0 {
			wrapped = []string{""}
		}
		nameStyled := ansi.Fg(o.theme, "mdCode", r.name)
		namePad := strings.Repeat(" ", max(0, toolColW-tui.VisibleWidth(r.name)))
		for j, dl := range wrapped {
			left := strings.Repeat(" ", toolColW)
			if j == 0 {
				left = nameStyled + namePad
			}
			pad := strings.Repeat(" ", max(0, descColW-tui.VisibleWidth(dl)))
			lines = append(lines, "│ "+left+" │ "+dl+pad+" │")
		}
	}
	lines = append(lines, botBorder)

	o.cachedW = bodyWidth
	o.cachedBody = lines
	return lines
}

// wrapStyledInlineBackticks parses inline “ `code` “ spans across the full
// description first, then word-wraps while keeping `mdCode` styling across
// multi-word code spans and adjacent spans like “ `read`/`search` “ (no
// literal backticks left behind on any line).
func wrapStyledInlineBackticks(theme sdk.UITheme, desc string, width int) []string {
	if width <= 1 {
		return []string{desc}
	}
	var styledWords []string
	var curWord strings.Builder
	flushWord := func() {
		if curWord.Len() > 0 {
			styledWords = append(styledWords, curWord.String())
			curWord.Reset()
		}
	}
	appendPlain := func(p string) {
		for i := 0; i < len(p); {
			if p[i] == ' ' || p[i] == '\t' {
				flushWord()
				for i < len(p) && (p[i] == ' ' || p[i] == '\t') {
					i++
				}
				continue
			}
			j := i
			for j < len(p) && p[j] != ' ' && p[j] != '\t' {
				j++
			}
			curWord.WriteString(p[i:j])
			i = j
		}
	}
	appendCode := func(c string) {
		for i := 0; i < len(c); {
			if c[i] == ' ' || c[i] == '\t' {
				flushWord()
				for i < len(c) && (c[i] == ' ' || c[i] == '\t') {
					i++
				}
				continue
			}
			j := i
			for j < len(c) && c[j] != ' ' && c[j] != '\t' {
				j++
			}
			curWord.WriteString(ansi.Fg(theme, "mdCode", c[i:j]))
			i = j
		}
	}

	s := desc
	for len(s) > 0 {
		start := strings.IndexByte(s, '`')
		if start < 0 {
			appendPlain(s)
			break
		}
		rest := s[start+1:]
		end := strings.IndexByte(rest, '`')
		if end < 0 {
			appendPlain(s)
			break
		}
		appendPlain(s[:start])
		appendCode(rest[:end])
		s = rest[end+1:]
	}
	flushWord()
	if len(styledWords) == 0 {
		return []string{""}
	}
	var out []string
	cur := ""
	curW := 0
	for _, w := range styledWords {
		ww := tui.VisibleWidth(w)
		if cur == "" {
			cur = w
			curW = ww
			continue
		}
		if curW+1+ww <= width {
			cur += " " + w
			curW += 1 + ww
		} else {
			out = append(out, cur)
			cur = w
			curW = ww
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
func padRightVisible(s string, width int) string {
	w := tui.VisibleWidth(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// Render paints omp's framed report panel (`╭─ Available Tools ───╮ ... ╰───╯`)
// with a 1-column scrollbar on the right of the body and the footer
// `PgUp/PgDn scroll · ⎋ to close` (or `⎋ to close` when all rows fit).
func (o *toolsOverlay) Render(width int) []string {
	if width < 10 {
		return []string{"Available Tools"}
	}
	innerW := width - 4 // "│ " + content + " │"
	maxBodyRows := resolveOverlayRows(o.heightFn, o.maxRows) - 5
	if maxBodyRows < 5 {
		maxBodyRows = 5
	}

	body := o.buildBody(innerW)
	scrollable := len(body) > maxBodyRows
	if scrollable {
		// Reserve 1 column for the scrollbar (matching report-panel.ts:15).
		body = o.buildBody(innerW - 1)
	}

	visible := body
	o.maxOffset = 0
	if scrollable {
		total := len(body)
		o.maxOffset = max(0, total-maxBodyRows)
		if o.offset > o.maxOffset {
			o.offset = o.maxOffset
		}
		if o.offset < 0 {
			o.offset = 0
		}
		thumbLen := max(1, (maxBodyRows*maxBodyRows)/total)
		thumbTop := 0
		if o.maxOffset > 0 {
			thumbTop = int(math.Round(float64(o.offset) / float64(o.maxOffset) * float64(maxBodyRows-thumbLen)))
		}
		slice := body[o.offset:min(total, o.offset+maxBodyRows)]
		visible = make([]string, len(slice))
		for i, row := range slice {
			bar := ansi.Fg(o.theme, "dim", "│")
			if i >= thumbTop && i < thumbTop+thumbLen {
				bar = ansi.Fg(o.theme, "accent", "█")
			}
			pad := strings.Repeat(" ", max(0, innerW-1-tui.VisibleWidth(row)))
			visible[i] = row + pad + bar
		}
	}

	footerText := "⎋ to close"
	if scrollable {
		footerText = "PgUp/PgDn scroll · ⎋ to close"
	}
	footer := ansi.Fg(o.theme, "muted", footerText)

	// Assemble rounded frame matching report-panel.ts:29-31.
	titleChunk := " " + o.title + " "
	fillW := max(0, width-3-tui.VisibleWidth(titleChunk)) // "╭─" + titleChunk + fill + "╮"
	topLine := ansi.Fg(o.theme, "border", "╭─") +
		ansi.Bold(o.theme, ansi.Fg(o.theme, "accent", titleChunk)) +
		ansi.Fg(o.theme, "border", strings.Repeat("─", fillW)+"╮")
	botLine := ansi.Fg(o.theme, "border", "╰"+strings.Repeat("─", width-2)+"╯")

	leftWall := ansi.Fg(o.theme, "border", "│") + " "
	rightWall := " " + ansi.Fg(o.theme, "border", "│")
	frameRow := func(content string) string {
		pad := strings.Repeat(" ", max(0, innerW-tui.VisibleWidth(content)))
		return leftWall + content + pad + rightWall
	}

	out := make([]string, 0, len(visible)+5)
	out = append(out, topLine)
	out = append(out, frameRow(""))
	for _, r := range visible {
		out = append(out, frameRow(r))
	}
	out = append(out, frameRow(""))
	out = append(out, frameRow(footer))
	out = append(out, tui.CursorMarker+botLine)
	return out
}

func (o *toolsOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	pageStep := max(1, resolveOverlayRows(o.heightFn, o.maxRows)-6)
	switch data {
	case "\x1b", "q", "Q", "\x03": // Esc, q, Ctrl+C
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

// showToolsOverlay opens omp's framed `Available Tools` overlay via ctx.Custom.
func showToolsOverlay(ctx sdk.Context, active []sdk.ToolInfo, mounted []toolcmd.CommandEntry) error {
	ov := newToolsOverlay(ctx.UITheme(), active, mounted)
	ov.heightFn = overlayHeight(ctx)
	pct100 := sdk.OverlayPercent(100)
	_, err := ctx.Custom(legacykeys.Of(ov), sdk.RemoteOverlayOptions{
		Title:          "Available Tools",
		Overlay:        true,
		WidthFraction:  1.0,
		HeightFraction: 1.0,
		OverlayOptions: &sdk.OverlayOptions{
			Width:     pct100,
			MaxHeight: pct100,
			Anchor:    "center",
		},
	})
	return err
}

func showInlineReportWidget(ctx sdk.Context, title string, bodyLines []string) {
	ansi.ShowInlineReportWidget(ctx, title, bodyLines)
}

// Verify fmt is used if needed; keep error formatting clean.
var _ = fmt.Sprintf
