package ansi

import (
	"fmt"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// ═══════════════════════════════════════════════════════════════════════════
// Additional UI styles & panel/picker painters:
//   - Mention picker (`omp.mention-picker`)
//   - Attachment chips (`omp.composer.chips`)
//   - Inline exec-run card (`omp.bash`, `omp.eval`)
//   - Fork-graph lane painter (`fork-graph.ts`)
//   - Link browser Vimium jump-tag overlay (`omp.overlay.linkBrowser`)
//   - Move directory overlay (`card[omp.dialog.move]`)
//   - Cleanse live progress & overlay (`col[omp.cleanse.live]`, `col[omp.overlay.cleanse]`)
//   - MCP add wizard (`col[omp.mcpAddWizard]`)
//   - Extensions Control Center (`picker[omp.extensions]`)
//
// upstream:
//   packages/coding-agent/src/ui/styles/composer/{popup,chips}.ts
//   packages/coding-agent/src/ui/styles/transcript/exec-run.ts
//   packages/coding-agent/src/ui/styles/pickers/{fork-graph,link-browser}.ts
//   packages/coding-agent/src/ui/styles/panels/{move-overlay,cleanse-panel,mcp-add-wizard,extensions}.ts
// ═══════════════════════════════════════════════════════════════════════════

// MentionPickerRow is one item in omp's `@`/`^` mention picker (`omp.mention-picker`).
type MentionPickerRow struct {
	Label  string
	Detail string
	Badge  string
	Fact   string
}

// RenderMentionPicker renders omp's rich `@`/`^` mention picker (`omp.mention-picker`).
// upstream: packages/coding-agent/src/ui/styles/composer/popup.ts:179
func RenderMentionPicker(theme sdk.UITheme, tabs []string, activeTab int, groupHeader string, rows []MentionPickerRow, selectedIdx int, effortLevels []string, activeEffort int, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	w := min(width, 108)
	var out []string
	if len(tabs) > 0 {
		var tabParts []string
		for i, tab := range tabs {
			t := sanitizeDisplayText(tab)
			if i == activeTab {
				tabParts = append(tabParts, p.bold(p.fg("accent", "["+t+"]")))
			} else {
				tabParts = append(tabParts, p.fg("dim", t))
			}
		}
		out = append(out, " "+strings.Join(tabParts, "  "))
	}
	if groupHeader != "" {
		out = append(out, " "+p.fg("muted", fmt.Sprintf("%s (%d)", sanitizeDisplayText(groupHeader), len(rows))))
	}
	labelCap := min(30, max(12, w*55/100))
	for i, r := range rows {
		marker := "  "
		lbl := truncateWidth(flattenLine(r.Label), labelCap)
		if i == selectedIdx {
			marker = p.fg("accent", "❯ ")
			lbl = p.bold(p.fg("accent", lbl))
		} else {
			lbl = p.fg("text", lbl)
		}
		line := marker + lbl
		if r.Detail != "" {
			line += "  " + p.fg("muted", truncateWidth(flattenLine(r.Detail), 48))
		}
		if r.Badge != "" {
			line += " " + p.fg("dim", truncateWidth(flattenLine(r.Badge), 18))
		}
		if r.Fact != "" {
			line += "  " + p.fg("dim", truncateWidth(flattenLine(r.Fact), 14))
		}
		out = append(out, line)
	}
	if len(effortLevels) > 0 {
		var ef []string
		for i, lv := range effortLevels {
			if i == activeEffort {
				ef = append(ef, p.fg("accent", "["+sanitizeDisplayText(lv)+"]"))
			} else {
				ef = append(ef, p.fg("dim", sanitizeDisplayText(lv)))
			}
		}
		out = append(out, " "+strings.Join(ef, " ")+"  "+p.fg("dim", "⇧←/→"))
	}
	return clampRows(out, width)
}

// AttachmentChip represents one composer attachment chip card (`omp.composer.chip`).
type AttachmentChip struct {
	Title   string
	Meta    string
	Preview []string
	Loading float64 // >0 renders 10-cell progress bar
}

// RenderAttachmentChips renders omp's horizontal strip of 14x6 rounded attachment chip cards.
// upstream: packages/coding-agent/src/ui/styles/composer/chips.ts:24
func RenderAttachmentChips(theme sdk.UITheme, chips []AttachmentChip, width int) []string {
	if width <= 0 || len(chips) == 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	const innerW = 12
	var cards [][]string
	for _, ch := range chips {
		title := truncateWidth(flattenLine(ch.Title), innerW-2)
		padTop := max(0, innerW-len([]rune(title)))
		top := p.fg("accent", "╭"+strings.Repeat("─", padTop/2)) + p.bold(p.fg("text", title)) + p.fg("accent", strings.Repeat("─", padTop-padTop/2)+"╮")
		card := []string{top}
		for row := range 4 {
			var cell string
			if row == 0 && ch.Loading > 0 && ch.Loading < 1 {
				filled := int(ch.Loading * 10)
				cell = p.fg("accent", strings.Repeat("━", filled)) + p.fg("dim", strings.Repeat("─", 10-filled)) + "  "
			} else if row < len(ch.Preview) {
				txt := truncateWidth(flattenLine(ch.Preview[row]), innerW)
				cell = p.fg("muted", txt) + strings.Repeat(" ", max(0, innerW-len([]rune(txt))))
			} else {
				cell = strings.Repeat(" ", innerW)
			}
			card = append(card, p.fg("accent", "│")+cell+p.fg("accent", "│"))
		}
		meta := truncateWidth(flattenLine(ch.Meta), innerW-2)
		padBot := max(0, innerW-len([]rune(meta)))
		bot := p.fg("accent", "╰"+strings.Repeat("─", padBot/2)) + p.fg("dim", meta) + p.fg("accent", strings.Repeat("─", padBot-padBot/2)+"╯")
		card = append(card, bot)
		cards = append(cards, card)
	}
	var out []string
	for r := range 6 {
		var parts []string
		for _, c := range cards {
			parts = append(parts, c[r])
		}
		out = append(out, strings.Join(parts, "  "))
	}
	return clampRows(out, width)
}

// RenderExecRunCard renders omp's inline `!`/`$` execution card (`omp.bash`, `omp.eval`).
// upstream: packages/coding-agent/src/ui/styles/transcript/exec-run.ts:12
func RenderExecRunCard(theme sdk.UITheme, mode, cmd, output, status string, exitCode int, expanded bool, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	modeCol := "bashMode"
	prompt := "$ "
	if mode == "python" || mode == "eval" {
		modeCol = "pythonMode"
		prompt = ">>> "
	}
	rule := p.fg(modeCol, strings.Repeat(unicodeSymbols.boxHoriz, width))
	rows := []string{rule, " " + p.bold(p.fg("text", prompt+flattenLine(cmd)))}
	outLines := sanitizeDisplayLines(output)
	limit := 20
	if expanded {
		limit = len(outLines)
	}
	if len(outLines) > limit {
		rows = append(rows, " "+p.fg("dim", fmt.Sprintf("… %d more lines ", len(outLines)-limit)+p.formatExpandHint(false, true)))
		outLines = outLines[len(outLines)-limit:]
	}
	for _, l := range outLines {
		rows = append(rows, " "+p.fg("muted", l))
	}
	var foot string
	switch status {
	case "running":
		foot = p.fg("warning", ompActivitySpinnerFrames[0]+" Running… (Esc to cancel)")
	case "cancelled":
		foot = p.fg("warning", "cancelled")
	case "error":
		foot = p.fg("error", fmt.Sprintf("exit %d", exitCode))
	default:
		foot = p.fg("dim", "done")
	}
	rows = append(rows, " "+foot, rule)
	return clampRows(rows, width)
}

// RenderMoveOverlay renders omp's `/move` directory picker overlay (`card[omp.dialog.move]`).
// upstream: packages/coding-agent/src/ui/styles/panels/move-overlay.ts:2
func RenderMoveOverlay(theme sdk.UITheme, pathInput string, dirs []string, selectedIdx int, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	body := []string{
		p.fg("dim", "Path: ") + p.fg("text", sanitizeDisplayText(pathInput)) + "\x1b[7m \x1b[27m",
		"",
	}
	if len(dirs) == 0 {
		body = append(body, p.fg("muted", "No matching directories"))
	} else {
		for i, d := range dirs {
			if i == selectedIdx {
				body = append(body, p.fg("accent", "▶ "+sanitizeDisplayText(d)))
			} else {
				body = append(body, "  "+p.fg("text", sanitizeDisplayText(d)))
			}
		}
	}
	body = append(body, "", p.fg("dim", "Type to filter · ↑/↓ navigate · Tab accept · Enter confirm · Esc cancel"))
	return p.renderOutputBlock(blockOpts{
		header:      " " + p.bold(p.fg("accent", "Move Directory")),
		state:       "pending",
		borderColor: "border",
		sections:    []blockSection{{lines: body}},
		width:       width,
	})
}

// RenderCleanseLive renders omp's cleanse live progress overlay (`col[omp.cleanse.live]`).
// upstream: packages/coding-agent/src/ui/styles/panels/cleanse-panel.ts:26
func RenderCleanseLive(theme sdk.UITheme, label string, done, total int, lanes []string, elapsed string, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	filled := 0
	if total > 0 {
		filled = min(16, (done*16)/total)
	}
	bar := "[" + p.fg("accent", strings.Repeat("█", filled)) + p.fg("dim", strings.Repeat("░", 16-filled)) + "]"
	head := p.fg("accent", ompActivitySpinnerFrames[0]) + " " + p.bold(p.fg("text", sanitizeDisplayText(label))) + " " + bar + " " + p.fg("dim", fmt.Sprintf("%d/%d · %s", done, total, elapsed))
	body := []string{head}
	for _, lane := range lanes {
		body = append(body, "  "+p.fg("warning", ompActivitySpinnerFrames[0])+" "+p.bold(p.fg("text", sanitizeDisplayText(lane))))
	}
	return p.renderOutputBlock(blockOpts{
		header:      " " + p.bold(p.fg("accent", "Cleanse")),
		state:       "pending",
		borderColor: "border",
		sections:    []blockSection{{lines: body}},
		width:       width,
	})
}

// RenderForkGraphLane renders one fork-graph row with 3-token lane colour cycle.
// upstream: packages/coding-agent/src/ui/styles/pickers/fork-graph.ts
func RenderForkGraphLane(theme sdk.UITheme, laneCount, activeLane int, isSplit bool) string {
	p := paletteFromTheme(theme)
	tokens := []string{"accent", "success", "warning"}
	var sb strings.Builder
	for i := range laneCount {
		tok := tokens[i%len(tokens)]
		if i == activeLane {
			glyph := unicodeSymbols.formatBullet
			if isSplit {
				glyph = "◇"
			}
			sb.WriteString(p.bold(p.fg(tok, glyph)))
		} else {
			sb.WriteString(p.fg(tok, "│"))
		}
		if i+1 < laneCount {
			sb.WriteByte(' ')
		}
	}
	return sb.String()
}

// RenderLinkBrowserOverlay renders omp's Vimium-style jump-tag link overlay (`omp.overlay.linkBrowser`).
// upstream: packages/coding-agent/src/ui/styles/pickers/link-browser.ts
func RenderLinkBrowserOverlay(theme sdk.UITheme, links []struct{ Tag, Label, URL string }, typed string, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	var rows []string
	for _, l := range links {
		if typed != "" && !strings.HasPrefix(strings.ToLower(l.Tag), strings.ToLower(typed)) {
			continue
		}
		tag := "\x1b[1;7m" + p.fg("accent", l.Tag) + "\x1b[27;22m"
		rows = append(rows, "   "+tag+" "+p.fg("text", sanitizeDisplayText(l.Label))+"  "+p.fg("dim", sanitizeDisplayText(l.URL)))
	}
	if len(rows) == 0 {
		rows = append(rows, "   "+p.fg("muted", "No matching links"))
	}
	rows = append(rows, " "+p.fg("dim", "Type jump tag to open · Esc cancel"))
	return clampRows(rows, width)
}
