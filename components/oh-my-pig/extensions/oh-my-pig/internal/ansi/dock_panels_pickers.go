package ansi

import (
	"fmt"
	"math"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// ═══════════════════════════════════════════════════════════════════════════
// Dock tray, subagents HUD, deferred outputs HUD, picker painters (history,
// copy, rewind, link-browser), and panel painters (approval-dialog,
// btw-overlay, btw-inject, move-overlay, pause-screen, context-viewer,
// setup wizard, forms).
//
// upstream:
//   packages/coding-agent/src/ui/dock/{tray,subagents,deferred,pills}.tsx
//   packages/coding-agent/src/ui/styles/pickers/{history,copy,rewind,link-browser,fork-graph,transcript-view}.ts
//   packages/coding-agent/src/ui/styles/panels/{approval-dialog,btw,move-overlay,pause-screen,context-viewer,cleanse-panel}.ts
//   packages/coding-agent/src/ui/forms/field.tsx
//   packages/coding-agent/src/ui/setup/wizard.tsx
// ═══════════════════════════════════════════════════════════════════════════

// TerminalPadding returns omp's horizontal terminal margin (1 col normally,
// 0 in compact/dense mode).
// upstream: packages/coding-agent/src/ui/styles/terminal-padding.ts:4
func TerminalPadding(compact bool) int {
	if compact {
		return 0
	}
	return 1
}

// ── Dock Tray & Subagents HUD ───────────────────────────────────────────────

// TrayItem represents one agent, job, or done-bucket card in `omp.tray`.
type TrayItem struct {
	Kind       string // "agent" | "job" | "done"
	ID         string
	Name       string
	Status     string // "running" | "queued" | "done" | "failed" | "stopped"
	Unread     int
	Elapsed    string
	ToolCount  int
	Doing      string
	Outcome    string
	Model      string
	Stats      string
	Glance     string
	Spark      []float64
	DoneNames  []string
	OutputTail []string
}

// TrayStatusGlyph returns omp's status dot glyph and palette tone for a tray item.
// upstream: packages/coding-agent/src/ui/dock/tray.tsx:30
func TrayStatusGlyph(status string) (glyph, tone string) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "failed", "error":
		return "▲", "error"
	case "queued", "pending":
		return "○", "muted"
	case "running", "active":
		return "●", "accent"
	case "done", "completed", "success":
		return "✓", "success"
	default:
		return "■", "muted"
	}
}

// RenderDockTray renders omp's dock tray (`col[omp.tray]`) with agent cards,
// job cards, done-bucket rollup card, and optional peek drawer.
// upstream: packages/coding-agent/src/ui/dock/tray.tsx:209-610
func RenderDockTray(theme sdk.UITheme, items []TrayItem, peekID string, width int) []string {
	if width <= 0 || len(items) == 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	var rows []string
	var peekItem *TrayItem
	for i := range items {
		it := items[i]
		if peekID != "" && it.ID == peekID {
			peekItem = &items[i]
		}
		switch it.Kind {
		case "done":
			label := fmt.Sprintf("✓ Done (%d)", len(it.DoneNames))
			summary := previewLine(strings.Join(it.DoneNames, ", "), max(12, width-20))
			row := " " + p.fg("success", label)
			if summary != "" {
				row += "  " + p.fg("dim", summary)
			}
			rows = append(rows, row)
		case "job":
			g, tone := TrayStatusGlyph(it.Status)
			head := " " + p.fg(tone, g) + " " + p.bold(p.fg("text", sanitizeDisplayText(it.Name)))
			if it.ID != "" {
				head += " " + p.fg("dim", it.ID)
			}
			if it.Elapsed != "" {
				head += "  " + p.fg("dim", it.Elapsed)
			}
			if it.Glance != "" {
				head += "  " + p.fg("accent", sanitizeDisplayText(it.Glance))
			}
			if len(it.Spark) > 0 {
				head += " " + p.fg("accent", renderSparkline(it.Spark, 8))
			}
			rows = append(rows, head)
		default: // "agent"
			g, tone := TrayStatusGlyph(it.Status)
			head := " " + p.fg(tone, g) + " " + p.bold(p.fg("text", sanitizeDisplayText(it.Name)))
			if it.Unread > 0 {
				head += " " + p.fg("accent", fmt.Sprintf("(%d)", it.Unread))
			}
			var meta []string
			if it.Model != "" {
				meta = append(meta, it.Model)
			}
			if it.ToolCount > 0 {
				meta = append(meta, fmt.Sprintf("⚙ %d", it.ToolCount))
			}
			if it.Elapsed != "" {
				meta = append(meta, it.Elapsed)
			}
			if it.Outcome != "" {
				meta = append(meta, it.Outcome)
			}
			if len(meta) > 0 {
				head += "  " + p.fg("dim", strings.Join(meta, " · "))
			}
			rows = append(rows, head)
			if it.Doing != "" {
				rows = append(rows, "   "+p.fg("muted", previewLine(it.Doing, max(12, width-4))))
			}
		}
	}
	if peekItem != nil {
		rows = append(rows, p.renderTrayPeek(*peekItem, width)...)
	}
	return clampRows(rows, width)
}

func (p palette) renderTrayPeek(it TrayItem, width int) []string {
	title := fmt.Sprintf("Peek · %s", sanitizeDisplayText(it.Name))
	if it.Elapsed != "" {
		title += " · " + it.Elapsed
	}
	var body []string
	if it.Kind == "done" {
		limit := min(len(it.DoneNames), 6)
		for _, n := range it.DoneNames[:limit] {
			body = append(body, p.fg("success", "✓")+" "+p.fg("text", sanitizeDisplayText(n)))
		}
		if len(it.DoneNames) > limit {
			body = append(body, p.fg("dim", fmt.Sprintf("+%d earlier", len(it.DoneNames)-limit)))
		}
	} else {
		if it.Doing != "" {
			body = append(body, p.fg("muted", sanitizeDisplayText(it.Doing)))
		}
		tail := it.OutputTail
		if len(tail) > 4 {
			tail = tail[len(tail)-4:]
		}
		for _, l := range tail {
			body = append(body, p.fg("toolOutput", sanitizeDisplayText(l)))
		}
	}
	if len(body) == 0 {
		body = []string{p.fg("dim", "(no output)")}
	}
	return p.renderOutputBlock(blockOpts{
		header:      " " + p.bold(p.fg("accent", title)),
		state:       "pending",
		borderColor: "borderMuted",
		sections:    []blockSection{{lines: body}},
		width:       width,
	})
}

// RenderSubagentsHUD renders omp's dock subagents HUD (`col[omp.hud.subagents]`),
// capped at 3 rows when collapsed or showing all when expanded.
// upstream: packages/coding-agent/src/ui/dock/subagents.tsx:86
func RenderSubagentsHUD(theme sdk.UITheme, agents []TrayItem, expanded bool, width int) []string {
	if width <= 0 || len(agents) == 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	limit := len(agents)
	if !expanded && limit > 3 {
		limit = 3
	}
	rows := []string{" " + p.bold(p.fg("accent", fmt.Sprintf("%s Subagents (%d)", unicodeSymbols.iconAgents, len(agents))))}
	for _, ag := range agents[:limit] {
		g, tone := TrayStatusGlyph(ag.Status)
		line := "  " + p.fg(tone, g) + " " + p.fg("text", sanitizeDisplayText(ag.Name))
		if ag.Model != "" {
			line += " " + p.fg("dim", ag.Model)
		}
		if ag.Doing != "" {
			line += " " + p.fg("muted", previewLine(ag.Doing, max(10, width/2)))
		}
		if ag.Elapsed != "" {
			line += " " + p.fg("dim", ag.Elapsed)
		}
		rows = append(rows, line)
	}
	if !expanded && len(agents) > 3 {
		rows = append(rows, "  "+p.fg("dim", fmt.Sprintf("… +%d more subagents", len(agents)-3)))
	}
	return clampRows(rows, width)
}

// RenderDeferredOutputsHUD renders omp's dock deferred command outputs HUD
// (`col[omp.hud.deferred]`).
// upstream: packages/coding-agent/src/ui/dock/deferred.tsx:17
func RenderDeferredOutputsHUD(theme sdk.UITheme, outputs []string, maxRows int, hideKey string, width int) []string {
	if width <= 0 || len(outputs) == 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	if maxRows < 6 {
		maxRows = 6
	}
	if hideKey == "" {
		hideKey = "Esc"
	}
	var rows []string
	for _, out := range outputs {
		for _, l := range sanitizeDisplayLines(out) {
			rows = append(rows, " "+p.fg("toolOutput", l))
			if len(rows) >= maxRows-1 {
				break
			}
		}
		if len(rows) >= maxRows-1 {
			break
		}
	}
	noun := "command output"
	if len(outputs) != 1 {
		noun = "command outputs"
	}
	footer := fmt.Sprintf(" %d %s — shown in full in the transcript when the agent pauses · %s to hide", len(outputs), noun, hideKey)
	rows = append(rows, p.fg("dim", footer))
	return clampRows(rows, width)
}

// ── Panel Painters ──────────────────────────────────────────────────────────

// RenderApprovalDialog renders omp's tool approval dialog (`col[omp.editor.ask.approval]`).
// upstream: packages/coding-agent/src/ui/styles/panels/approval-dialog.ts:3
func RenderApprovalDialog(theme sdk.UITheme, title string, details []string, choices []string, selectedIdx int, drafting bool, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	var body []string
	const maxDetailRows = 8
	shown := details
	if len(shown) > maxDetailRows {
		shown = shown[:maxDetailRows]
	}
	for _, d := range shown {
		body = append(body, p.fg("text", sanitizeDisplayText(d)))
	}
	if len(details) > maxDetailRows {
		body = append(body, p.fg("dim", fmt.Sprintf("… +%d more lines", len(details)-maxDetailRows)))
	}
	var choiceRows []string
	for i, ch := range choices {
		label := sanitizeDisplayText(ch)
		if drafting && strings.EqualFold(strings.TrimSpace(ch), "deny") {
			label = "Deny and send message"
		}
		if i == selectedIdx {
			choiceRows = append(choiceRows, p.fg("accent", "❯ ")+p.bold(p.fg("accent", label)))
		} else {
			choiceRows = append(choiceRows, "  "+p.fg("text", label))
		}
	}
	footer := p.fg("dim", "↑/↓ select · Enter confirm · Esc cancel")
	return p.renderOutputBlock(blockOpts{
		header:      " " + p.bold(p.fg("accent", sanitizeDisplayText(title))),
		state:       "pending",
		borderColor: "border",
		sections: []blockSection{
			{lines: body},
			{lines: choiceRows},
			{lines: []string{footer}},
		},
		width: width,
	})
}

// RenderBTWInjectCallout renders omp's BTW `<inject>` callout (`card[omp.btw.inject]`).
// upstream: packages/coding-agent/src/ui/styles/panels/btw.ts:2
func RenderBTWInjectCallout(theme sdk.UITheme, body string, sent bool, statusText string, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	tone := "customMessageLabel"
	mark := " "
	if sent {
		tone = "success"
		mark = p.bold("➤")
	}
	rail := p.fg(tone, "▎")
	innerW := max(1, width-4)
	var rows []string
	for i, wl := range wrapAnsi(p.fg("text", sanitizeDisplayText(body)), innerW) {
		prefix := " "
		if i == 0 {
			prefix = mark
		}
		rows = append(rows, rail+" "+prefix+" "+wl)
	}
	if strings.TrimSpace(statusText) != "" {
		rows = append(rows, rail+"   "+p.fg(tone, sanitizeDisplayText(statusText)))
	}
	return clampRows(rows, width)
}

// RenderBTWOverlay renders omp's BTW streaming dock overlay (`col[omp.overlay.btw]`).
// upstream: packages/coding-agent/src/ui/styles/panels/btw.ts:50
func RenderBTWOverlay(theme sdk.UITheme, title string, copied bool, bodyLines []string, statusTone, statusText, hints string, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	head := p.bold(p.fg("accent", sanitizeDisplayText(title)))
	if copied {
		head += " " + p.fg("success", "✓ Copied")
	}
	var styledBody []string
	for _, l := range bodyLines {
		styledBody = append(styledBody, p.styleMarkdownLine(sanitizeDisplayText(l)))
	}
	var footParts []string
	if statusText != "" {
		t := statusTone
		if t == "" {
			t = "muted"
		}
		footParts = append(footParts, p.fg(t, sanitizeDisplayText(statusText)))
	}
	if hints != "" {
		footParts = append(footParts, p.fg("muted", sanitizeDisplayText(hints)))
	}
	sections := []blockSection{{lines: styledBody}}
	if len(footParts) > 0 {
		sections = append(sections, blockSection{lines: []string{strings.Join(footParts, p.fg("dim", " · "))}})
	}
	return p.renderOutputBlock(blockOpts{
		header:      " " + head,
		state:       "pending",
		borderColor: "border",
		sections:    sections,
		width:       width,
	})
}

// RenderPauseScreen renders omp's responsive pause screen (`col[omp.pause]`).
// upstream: packages/coding-agent/src/ui/styles/panels/pause-screen.ts:25
func RenderPauseScreen(theme sdk.UITheme, sessionName string, ready bool, unsettledTurns, unsettledJobs int, elapsed string, width, height int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	if height <= 2 || width < 36 {
		st := "Paused"
		if !ready {
			st = "Pausing"
		}
		return clampRows([]string{p.fg("accent", st) + p.fg("dim", " · Esc to resume")}, width)
	}
	var lines []string
	if sessionName != "" {
		lines = append(lines, p.bold(p.fg("text", sanitizeDisplayText(sessionName))), "")
	}
	if width >= 64 && height >= 16 {
		glyph := []string{
			"█████    █████",
			"█████    █████",
			"█████    █████",
			"█████    █████",
			"█████    █████",
			"█████    █████",
			"█████    █████",
		}
		for _, g := range glyph {
			lines = append(lines, p.fg("accent", g))
		}
		lines = append(lines, "", p.bold(p.fg("accent", "P A U S E D")), "")
	} else {
		lines = append(lines, p.bold(p.fg("accent", "▌▌ P A U S E D")), "")
	}
	if ready {
		lines = append(lines, p.fg("success", "Paused — ready to suspend"))
	} else {
		lines = append(lines, p.fg("warning", "Pausing — waiting for work to settle"))
		if unsettledTurns > 0 || unsettledJobs > 0 {
			lines = append(lines, p.fg("muted", fmt.Sprintf("%d turns · %d jobs settling", unsettledTurns, unsettledJobs)))
		}
	}
	if elapsed != "" {
		lines = append(lines, p.fg("dim", "paused for "+elapsed))
	}
	lines = append(lines, "", p.fg("dim", "Esc · Enter · Space — resume"))
	return centerLines(lines, width)
}

// ── Picker Painters (History, Copy, Rewind, Link-Browser) ───────────────────

// HistoryRow is one entry in `omp.history`.
type HistoryRow struct {
	Text string
	When string
}

// RenderHistoryPicker renders omp's prompt history search picker (`omp.history`).
// upstream: packages/coding-agent/src/ui/styles/pickers/history.ts
func RenderHistoryPicker(theme sdk.UITheme, query string, rows []HistoryRow, selectedIdx int, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	inputRow := p.fg("accent", "> ") + p.fg("text", sanitizeDisplayText(query)) + "\x1b[7m \x1b[27m"
	var body []string
	body = append(body, inputRow)
	if len(rows) == 0 {
		msg := "No history yet"
		if strings.TrimSpace(query) != "" {
			msg = "No matching history"
		}
		body = append(body, p.fg("muted", unicodeSymbols.statusInfo+" "+msg))
	} else {
		innerW := max(12, width-6)
		for i, r := range rows {
			marker := "  "
			textStyled := p.fg("text", truncateWidth(flattenLine(r.Text), max(8, innerW-len(r.When)-4)))
			if i == selectedIdx {
				marker = p.fg("accent", "❯ ")
				textStyled = p.bold(p.fg("accent", truncateWidth(flattenLine(r.Text), max(8, innerW-len(r.When)-4))))
			}
			line := marker + textStyled
			if r.When != "" && innerW >= 14+len(r.When) {
				gap := max(1, innerW-tui.VisibleWidth(line)-len(r.When))
				line += strings.Repeat(" ", gap) + p.fg("dim", r.When)
			}
			body = append(body, line)
		}
	}
	body = append(body, p.fg("dim", "↑/↓ navigate · Enter insert · Esc cancel"))
	return p.renderOutputBlock(blockOpts{
		header:      " " + p.bold(p.fg("accent", "History Search")),
		state:       "pending",
		borderColor: "border",
		sections:    []blockSection{{lines: body}},
		width:       width,
	})
}

// RenderCopyPicker renders omp's copy picker frame (`omp.copy`).
// upstream: packages/coding-agent/src/ui/styles/pickers/copy.ts
func RenderCopyPicker(theme sdk.UITheme, items []string, selectedIdx int, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	rule := p.fg("border", strings.Repeat(unicodeSymbols.boxHoriz, width))
	head := " " + p.fg("accent", "⧉") + " " + p.bold(p.fg("text", "Copy")) + p.fg("dim", " · pick what to put on the clipboard")
	out := []string{head, rule}
	innerW := max(10, width-4)
	for i, it := range items {
		txt := truncateWidth(flattenLine(it), innerW)
		if i == selectedIdx {
			top := " " + p.fg("success", "╭┄"+strings.Repeat("┄", max(1, innerW))+"╮")
			mid := " " + p.fg("success", "┆") + " " + p.fg("text", txt) + strings.Repeat(" ", max(0, innerW-tui.VisibleWidth(txt)-1)) + p.fg("success", "┆")
			bot := " " + p.fg("success", "╰┄"+strings.Repeat("┄", max(1, innerW))+"╯")
			out = append(out, top, mid, bot)
		} else {
			out = append(out, "  "+p.fg("muted", txt))
		}
	}
	out = append(out, rule, " "+p.fg("dim", "↑/↓ select · Enter copy · Esc cancel"))
	return clampRows(out, width)
}

// RenderSetupWizardStep renders one step of omp's first-run setup wizard (`omp.setup`).
// upstream: packages/coding-agent/src/ui/setup/wizard.tsx
func RenderSetupWizardStep(theme sdk.UITheme, step, total int, title, subtitle string, options []string, selectedIdx int, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	progress := fmt.Sprintf("Step %d/%d", step, total)
	barCells := 16
	filled := 0
	if total > 0 {
		filled = int(math.Round(float64(step) / float64(total) * float64(barCells)))
	}
	bar := p.fg("accent", strings.Repeat("━", filled)) + p.fg("dim", strings.Repeat("─", max(0, barCells-filled)))
	body := []string{
		p.bold(p.fg("text", sanitizeDisplayText(title))) + "  " + p.fg("dim", progress) + " " + bar,
	}
	if subtitle != "" {
		body = append(body, p.fg("muted", sanitizeDisplayText(subtitle)))
	}
	body = append(body, "")
	for i, opt := range options {
		if i == selectedIdx {
			body = append(body, p.fg("accent", "❯ ")+p.bold(p.fg("accent", sanitizeDisplayText(opt))))
		} else {
			body = append(body, "  "+p.fg("text", sanitizeDisplayText(opt)))
		}
	}
	body = append(body, "", p.fg("dim", "↑/↓ navigate · Enter continue · Esc skip"))
	return p.renderOutputBlock(blockOpts{
		header:      " " + p.bold(p.fg("accent", "Setup Wizard")),
		state:       "pending",
		borderColor: "border",
		sections:    []blockSection{{lines: body}},
		width:       width,
	})
}

// FormField describes one field in omp's interactive form (`omp.form`).
type FormField struct {
	Label    string
	Value    string
	Error    string
	Focused  bool
	Required bool
}

// RenderFormView renders omp's interactive form fields (`omp.form`).
// upstream: packages/coding-agent/src/ui/forms/field.tsx
func RenderFormView(theme sdk.UITheme, title string, fields []FormField, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	var body []string
	for _, f := range fields {
		lbl := sanitizeDisplayText(f.Label)
		if f.Required {
			lbl += " *"
		}
		if f.Focused {
			body = append(body, p.bold(p.fg("accent", "❯ "+lbl)))
			body = append(body, "  "+p.fg("text", sanitizeDisplayText(f.Value))+"\x1b[7m \x1b[27m")
		} else {
			body = append(body, "  "+p.fg("muted", lbl))
			val := sanitizeDisplayText(f.Value)
			if val == "" {
				val = p.fg("dim", "(empty)")
			} else {
				val = p.fg("text", val)
			}
			body = append(body, "  "+val)
		}
		if f.Error != "" {
			body = append(body, "  "+p.fg("error", unicodeSymbols.statusError+" "+sanitizeDisplayText(f.Error)))
		}
	}
	body = append(body, "", p.fg("dim", "Tab next · Enter submit · Esc cancel"))
	return p.renderOutputBlock(blockOpts{
		header:      " " + p.bold(p.fg("accent", sanitizeDisplayText(title))),
		state:       "pending",
		borderColor: "border",
		sections:    []blockSection{{lines: body}},
		width:       width,
	})
}
