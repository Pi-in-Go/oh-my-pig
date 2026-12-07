package ansi

import (
	"fmt"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// ═══════════════════════════════════════════════════════════════════════════
// Transcript cards & notices (terminal ANSI renderers):
//   - Advisor review card (`omp.advisor`)
//   - Skill invocation card (`omp.skill`)
//   - Handoff summary card (`omp.handoff`)
//   - TTSR rule-injection notice (`omp.notice.ttsr`)
//   - Incomplete todo reminder notice (`omp.notice.todo`)
//   - Away recap notice (`omp.recap`)
//   - Elided tool-calls marker (`omp.tool.elided`)
//   - Tangent dispatched/finished/failed notices
//   - Cache-miss & served-model markers (`omp.marker.cache-miss`, `omp.marker.served-model`)
//   - Late LSP diagnostics block (`omp.diagnostics.late`)
//   - MCP OAuth authorization link card (`omp.mcp.auth-link`)
//
// upstream:
//   packages/coding-agent/src/ui/transcript/messages/advisor-message.tsx
//   packages/coding-agent/src/ui/transcript/messages/skill-message.tsx
//   packages/coding-agent/src/ui/transcript/messages/summaries.tsx
//   packages/coding-agent/src/ui/transcript/messages/notices.tsx
//   packages/coding-agent/src/ui/transcript/messages/markers.tsx
//   packages/coding-agent/src/ui/transcript/messages/late-diagnostics.tsx
//   packages/coding-agent/src/ui/transcript/messages/mcp-auth.tsx
// ═══════════════════════════════════════════════════════════════════════════

// AdvisorNote represents one severity-coded note in an `omp.advisor` card.
type AdvisorNote struct {
	Severity string // "blocker" | "concern" | "nit" | "note"
	Advisor  string // optional source advisor name
	Note     string
}

// RenderAdvisorCard draws omp's passive advisor review card (`omp.advisor`).
// Collapses to 3 notes when !expanded and len(notes) > 3.
func RenderAdvisorCard(theme sdk.UITheme, notes []AdvisorNote, expanded bool, width int) []string {
	if width <= 0 || len(notes) == 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	sevOrder := []string{"blocker", "concern", "nit", "note"}
	sevMeta := map[string]struct {
		label string
		tone  string
		icon  string
	}{
		"blocker": {"Blocker", "error", unicodeSymbols.statusError},
		"concern": {"Concern", "warning", unicodeSymbols.statusWarning},
		"nit":     {"Nit", "text", unicodeSymbols.statusInfo},
		"note":    {"Note", "text", unicodeSymbols.statusInfo},
	}
	normSev := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		if _, ok := sevMeta[s]; ok {
			return s
		}
		return "note"
	}
	counts := map[string]int{}
	advisors := map[string]bool{}
	var singleAdvisor string
	for _, n := range notes {
		counts[normSev(n.Severity)]++
		if a := strings.TrimSpace(n.Advisor); a != "" && a != "default" {
			advisors[a] = true
			singleAdvisor = a
		}
	}
	worst := "note"
	for _, s := range sevOrder {
		if counts[s] > 0 {
			worst = s
			break
		}
	}
	wm := sevMeta[worst]
	multiAdvisor := len(advisors) > 1
	source := "Advisor"
	if len(advisors) == 1 && singleAdvisor != "" {
		source = singleAdvisor
	}

	var headParts []string
	if len(notes) == 1 {
		m := sevMeta[normSev(notes[0].Severity)]
		headParts = append(headParts, p.bold(p.fg(m.tone, m.label)))
	} else {
		for _, s := range sevOrder {
			c := counts[s]
			if c == 0 {
				continue
			}
			m := sevMeta[s]
			word := s
			if c != 1 {
				word += "s"
			}
			headParts = append(headParts, p.bold(p.fg(m.tone, fmt.Sprintf("%d %s", c, word))))
		}
	}
	rail := p.fg(wm.tone, unicodeSymbolSet.advisorRail)
	head := rail + " " + p.fg(wm.tone, wm.icon) + " " + strings.Join(headParts, p.fg("dim", " · ")) + "  " + p.fg("dim", source)
	rows := []string{head}

	limit := len(notes)
	if !expanded && limit > 3 {
		limit = 3
	}
	innerW := max(1, width-4)
	for i := range limit {
		n := notes[i]
		m := sevMeta[normSev(n.Severity)]
		prefix := ""
		if len(notes) > 1 {
			prefix = p.fg(m.tone, m.icon) + " "
		}
		if multiAdvisor {
			if a := strings.TrimSpace(n.Advisor); a != "" && a != "default" {
				prefix += p.fg("dim", a+" · ")
			}
		}
		body := strings.ReplaceAll(sanitizeDisplayText(n.Note), "\t", "   ")
		for j, wl := range wrapAnsi(prefix+p.fg("text", body), innerW) {
			if j == 0 {
				rows = append(rows, rail+" "+wl)
			} else {
				rows = append(rows, rail+"   "+wl)
			}
		}
	}
	if !expanded && len(notes) > 3 {
		rows = append(rows, rail+" "+p.fg("dim", formatMoreItems(len(notes)-3, "note")+" "+p.formatExpandHint(false, true)))
	}
	return clampRows(rows, width)
}

// RenderSkillCard draws omp's `/skill:<name>` transcript card (`omp.skill`).
func RenderSkillCard(theme sdk.UITheme, name, argsText, promptBody string, lineCount int, expanded bool, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	if strings.TrimSpace(name) == "" {
		name = "unknown"
	}
	rail := p.fg("customMessageLabel", unicodeSymbolSet.skillRail)
	head := rail + " " + p.bold(p.fg("customMessageLabel", "/skill:"+sanitizeDisplayText(name)))
	if lineCount > 0 {
		head += "  " + p.fg("muted", formatCount("line", lineCount))
	}
	rows := []string{head}
	innerW := max(1, width-3)
	if d := strings.TrimSpace(argsText); d != "" {
		for _, wl := range wrapAnsi(p.fg("text", sanitizeDisplayText(d)), innerW) {
			rows = append(rows, rail+" "+wl)
		}
	}
	if expanded && strings.TrimSpace(promptBody) != "" {
		rows = append(rows, rail+" "+p.fg("dim", "Prompt"))
		for _, l := range sanitizeDisplayLines(promptBody) {
			for _, wl := range wrapAnsi(p.fg("muted", l), innerW) {
				rows = append(rows, rail+" "+wl)
			}
		}
	} else if strings.TrimSpace(promptBody) != "" {
		rows = append(rows, rail+" "+p.fg("dim", p.formatExpandHint(false, true)))
	}
	return clampRows(rows, width)
}

// extractHandoffContext extracts the body inside `<handoff-context>...</handoff-context>`
// (upstream: packages/coding-agent/src/ui/transcript/messages/summaries.tsx:87-95).
func extractHandoffContext(raw string) string {
	const openTag = "<handoff-context>"
	const closeTag = "</handoff-context>"
	idx := strings.Index(raw, openTag)
	if idx < 0 {
		return strings.TrimSpace(raw)
	}
	start := idx + len(openTag)
	end := strings.Index(raw[start:], closeTag)
	if end < 0 {
		return strings.TrimSpace(raw[start:])
	}
	return strings.TrimSpace(raw[start : start+end])
}

// RenderHandoffSummary draws omp's collapsible handoff context summary (`omp.handoff`).
func RenderHandoffSummary(theme sdk.UITheme, rawContent string, expanded bool, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	head := " " + p.fg("muted", unicodeSymbols.iconContext+" Handed off")
	if !expanded {
		return clampRows([]string{head + " " + p.fg("dim", p.formatExpandHint(false, true))}, width)
	}
	body := extractHandoffContext(rawContent)
	if body == "" {
		body = "No handoff content."
	}
	var lines []string
	lines = append(lines, p.bold(p.fg("text", "Handoff context")), "")
	for _, l := range sanitizeDisplayLines(body) {
		lines = append(lines, p.styleMarkdownLine(l))
	}
	return p.renderOutputBlock(blockOpts{
		header:      head,
		state:       "success",
		borderColor: "borderMuted",
		sections:    []blockSection{{lines: lines}},
		width:       width,
	})
}

// RenderTTSRNotice draws omp's TTSR rule-injection notice (`omp.notice.ttsr`).
func RenderTTSRNotice(theme sdk.UITheme, ruleNames []string, expanded bool, width int) []string {
	if width <= 0 || len(ruleNames) == 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	label := fmt.Sprintf("TTSR rule injected: %s", sanitizeDisplayText(ruleNames[0]))
	if len(ruleNames) > 1 {
		label = fmt.Sprintf("%d TTSR rules injected", len(ruleNames))
	}
	rows := []string{" " + p.fg("warning", unicodeSymbols.iconRewind+" "+label)}
	if expanded && len(ruleNames) > 1 {
		for _, r := range ruleNames {
			rows = append(rows, "   "+p.fg("dim", unicodeSymbols.formatBullet+" "+sanitizeDisplayText(r)))
		}
	}
	return clampRows(rows, width)
}

// RenderTodoReminderNotice draws omp's stop-time incomplete todo reminder (`omp.notice.todo`).
func RenderTodoReminderNotice(theme sdk.UITheme, attempt, maxAttempts int, items []string, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	head := fmt.Sprintf(" %s %s %s",
		p.fg("warning", unicodeSymbols.statusWarning),
		p.bold(p.fg("warning", "Incomplete todos")),
		p.fg("dim", fmt.Sprintf("reminder %d/%d", attempt, maxAttempts)),
	)
	rows := []string{head}
	for _, it := range items {
		rows = append(rows, "   "+p.fg("dim", unicodeSymbols.checkboxUnchecked+" "+flattenLine(it)))
	}
	return clampRows(rows, width)
}

// RenderRecapNotice draws omp's away-recap notice (`omp.recap`).
func RenderRecapNotice(theme sdk.UITheme, recap string, width int) []string {
	if width <= 0 || strings.TrimSpace(recap) == "" {
		return nil
	}
	p := paletteFromTheme(theme)
	return clampRows(wrapAnsi(" "+p.fg("muted", "🕘 "+sanitizeDisplayText(recap)), width), width)
}

// RenderElidedToolsMarker draws omp's elided tool-calls marker (`omp.tool.elided`).
func RenderElidedToolsMarker(theme sdk.UITheme, count int, width int) string {
	if width <= 0 || count <= 0 {
		return ""
	}
	p := paletteFromTheme(theme)
	msg := fmt.Sprintf("%s elided — no result on this branch", formatCount("tool call", count))
	return clampRow(" \x1b[3m"+p.fg("dim", msg)+"\x1b[23m", width)
}

// RenderTangentNotice draws omp's tangent dispatched / finished / failed notice.
func RenderTangentNotice(theme sdk.UITheme, state, jobID, work string, durationMs int64, width int) string {
	if width <= 0 {
		return ""
	}
	p := paletteFromTheme(theme)
	if jobID == "" {
		jobID = "unknown"
	}
	var icon, label, col string
	switch state {
	case "failed":
		icon, label, col = unicodeSymbols.statusError, "Tangent failed", "error"
	case "finished":
		icon, label, col = unicodeSymbols.statusSuccess, "Tangent finished", "success"
	default:
		icon, label, col = unicodeSymbols.iconOutput, "Tangent dispatched", "muted"
	}
	parts := []string{
		p.fg(col, icon+" "+label),
		p.fg("dim", "[task]"),
		p.fg("accent", sanitizeDisplayText(jobID)),
	}
	if w := previewLine(work, 56); w != "" {
		parts = append(parts, p.fg("dim", unicodeSymbols.formatDash+" "+w))
	}
	if durationMs > 0 {
		parts = append(parts, p.fg("dim", formatDuration(durationMs)))
	}
	return clampRow(" "+strings.Join(parts, " "), width)
}

// RenderCacheMissMarker draws omp's `omp.marker.cache-miss` horizontal marker.
func RenderCacheMissMarker(theme sdk.UITheme, reprocessedTokens int, width int) string {
	if width <= 0 {
		return ""
	}
	p := paletteFromTheme(theme)
	label := fmt.Sprintf(" %s cache miss · %s tokens reprocessed ", unicodeSymbolSet.iconCacheMiss, formatNumber(reprocessedTokens))
	return clampRow(p.renderCenteredRule(label, "warning", width), width)
}

// RenderServedModelMarker draws omp's `omp.marker.served-model` mismatch warning marker.
func RenderServedModelMarker(theme sdk.UITheme, requested, served string, width int) string {
	if width <= 0 {
		return ""
	}
	p := paletteFromTheme(theme)
	label := fmt.Sprintf(" %s requested %s · served %s ", unicodeSymbols.statusWarning, sanitizeDisplayText(requested), sanitizeDisplayText(served))
	return clampRow(p.renderCenteredRule(label, "warning", width), width)
}

func (p palette) renderCenteredRule(label, tone string, width int) string {
	lw := visibleWidth(label)
	if lw >= width {
		return p.fg(tone, truncateWidth(label, width))
	}
	rem := width - lw
	left := rem / 2
	right := rem - left
	return p.fg("border", strings.Repeat(unicodeSymbols.boxHoriz, left)) +
		p.fg(tone, label) +
		p.fg("border", strings.Repeat(unicodeSymbols.boxHoriz, right))
}

// RenderMCPAuthLinkCard draws omp's MCP OAuth authorization link card (`omp.mcp.auth-link`).
func RenderMCPAuthLinkCard(theme sdk.UITheme, serverName, authURL string, hyperlinks bool, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	head := p.renderStatusLine(statusLineOpts{
		iconOverride: p.fg("accent", unicodeSymbols.toolMcp),
		title:        "MCP Authorization Required",
		description:  sanitizeDisplayText(serverName),
	})
	urlStyled := p.fg("mdLinkUrl", sanitizeDisplayText(authURL))
	if hyperlinks && authURL != "" {
		urlStyled = osc8Link(urlStyled, authURL, true)
	}
	return p.renderOutputBlock(blockOpts{
		header:      head,
		state:       "pending",
		borderColor: "accent",
		sections:    []blockSection{{lines: []string{p.fg("muted", "Open to authorize: ") + urlStyled}}},
		width:       width,
	})
}

// ═══════════════════════════════════════════════════════════════════════════
// Extension.MessageRenderer registration for all 10 transcript cards & notices
// ═══════════════════════════════════════════════════════════════════════════

func msgContentText(message map[string]any) string {
	if message == nil {
		return ""
	}
	if s, ok := message["content"].(string); ok {
		return s
	}
	if blocks, ok := message["content"].([]any); ok {
		var parts []string
		for _, b := range blocks {
			m := asMap(b)
			if m == nil {
				continue
			}
			if t, ok := m["text"].(string); ok && t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func msgStringSlice(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	raw, ok := m[key]
	if !ok || raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func msgInt(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

func msgInt64(m map[string]any, key string) int64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	}
	return 0
}

func parseAdvisorNotesFromMessage(message map[string]any) []AdvisorNote {
	details := asMap(message["details"])
	var notes []AdvisorNote
	if details != nil {
		if rawList, ok := details["notes"].([]any); ok {
			for _, item := range rawList {
				m := asMap(item)
				if m == nil {
					continue
				}
				noteText := strField(m, "note")
				if noteText == "" {
					noteText = strField(m, "text")
				}
				if strings.TrimSpace(noteText) == "" {
					continue
				}
				notes = append(notes, AdvisorNote{
					Severity: strField(m, "severity"),
					Advisor:  strField(m, "advisor"),
					Note:     noteText,
				})
			}
		}
	}
	if len(notes) > 0 {
		return notes
	}
	// Fallback: parse plain or XML-tagged text lines from content.
	raw := strings.TrimSpace(msgContentText(message))
	if raw == "" {
		return nil
	}
	for _, line := range strings.Split(raw, "\n") {
		l := strings.TrimSpace(line)
		if l == "" || strings.HasPrefix(l, "<") && strings.HasSuffix(l, ">") {
			continue
		}
		l = strings.TrimPrefix(l, "- ")
		l = strings.TrimPrefix(l, "* ")
		sev := "note"
		low := strings.ToLower(l)
		for _, cand := range []string{"blocker", "concern", "nit", "note"} {
			if strings.HasPrefix(low, "["+cand+"]") {
				sev = cand
				l = strings.TrimSpace(l[len(cand)+2:])
				break
			}
			if strings.HasPrefix(low, cand+":") {
				sev = cand
				l = strings.TrimSpace(l[len(cand)+1:])
				break
			}
		}
		if l != "" {
			notes = append(notes, AdvisorNote{Severity: sev, Note: l})
		}
	}
	return notes
}

// RegisterTranscriptCardRenderers wires all 10 omp transcript card and notice
// renderers onto Extension.MessageRenderer so live custom messages render with
// omp's exact terminal cards.
func RegisterTranscriptCardRenderers(e *sdk.Extension) {
	// 1. Advisor review card (`omp.advisor`, `advisor-notes`)
	advisorRenderer := func(ctx sdk.Context, message map[string]any, options sdk.MessageRenderOptions, width int) ([]string, error) {
		notes := parseAdvisorNotesFromMessage(message)
		if len(notes) == 0 {
			return nil, nil
		}
		return RenderAdvisorCard(ctx.UITheme(), notes, options.Expanded, width), nil
	}
	e.MessageRenderer("omp.advisor", advisorRenderer)
	e.MessageRenderer("advisor-notes", advisorRenderer)

	// 2. Skill invocation card (`omp.skill`, `skill-invocation`)
	skillRenderer := func(ctx sdk.Context, message map[string]any, options sdk.MessageRenderOptions, width int) ([]string, error) {
		details := asMap(message["details"])
		name := strField(details, "name")
		if name == "" {
			name = strField(details, "skill")
		}
		argsText := strField(details, "args")
		promptBody := strField(details, "prompt")
		if promptBody == "" {
			promptBody = msgContentText(message)
		}
		lineCount := msgInt(details, "lineCount")
		if lineCount <= 0 && promptBody != "" {
			lineCount = strings.Count(promptBody, "\n") + 1
		}
		return RenderSkillCard(ctx.UITheme(), name, argsText, promptBody, lineCount, options.Expanded, width), nil
	}
	e.MessageRenderer("omp.skill", skillRenderer)
	e.MessageRenderer("skill-invocation", skillRenderer)

	// 3. Handoff summary card (`omp.handoff`, `handoff-summary`)
	handoffRenderer := func(ctx sdk.Context, message map[string]any, options sdk.MessageRenderOptions, width int) ([]string, error) {
		raw := msgContentText(message)
		return RenderHandoffSummary(ctx.UITheme(), raw, options.Expanded, width), nil
	}
	e.MessageRenderer("omp.handoff", handoffRenderer)
	e.MessageRenderer("handoff-summary", handoffRenderer)

	// 4. TTSR rule-injection notice (`omp.notice.ttsr`, `ttsr-notice`)
	ttsrRenderer := func(ctx sdk.Context, message map[string]any, options sdk.MessageRenderOptions, width int) ([]string, error) {
		details := asMap(message["details"])
		rules := msgStringSlice(details, "rules")
		if len(rules) == 0 {
			rules = msgStringSlice(details, "injectedRules")
		}
		if len(rules) == 0 {
			if raw := strings.TrimSpace(msgContentText(message)); raw != "" {
				for _, line := range strings.Split(raw, "\n") {
					if l := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- ")); l != "" {
						rules = append(rules, l)
					}
				}
			}
		}
		return RenderTTSRNotice(ctx.UITheme(), rules, options.Expanded, width), nil
	}
	e.MessageRenderer("omp.notice.ttsr", ttsrRenderer)
	e.MessageRenderer("ttsr-notice", ttsrRenderer)

	// 5. Incomplete todo reminder notice (`omp.notice.todo`, `todo-reminder`)
	todoReminderRenderer := func(ctx sdk.Context, message map[string]any, _ sdk.MessageRenderOptions, width int) ([]string, error) {
		details := asMap(message["details"])
		attempt := msgInt(details, "attempt")
		maxAttempts := msgInt(details, "maxAttempts")
		items := msgStringSlice(details, "items")
		if attempt <= 0 {
			attempt = 1
		}
		if maxAttempts < attempt {
			maxAttempts = attempt
		}
		if len(items) == 0 {
			for _, line := range strings.Split(msgContentText(message), "\n") {
				l := strings.TrimSpace(line)
				if strings.HasPrefix(l, "- ") || strings.HasPrefix(l, "* ") || strings.HasPrefix(l, "☐ ") {
					items = append(items, strings.TrimSpace(l[2:]))
				}
			}
		}
		return RenderTodoReminderNotice(ctx.UITheme(), attempt, maxAttempts, items, width), nil
	}
	e.MessageRenderer("omp.notice.todo", todoReminderRenderer)
	e.MessageRenderer("todo-reminder", todoReminderRenderer)

	// 6. Away recap notice (`omp.recap`, `idle_recap`)
	recapRenderer := func(ctx sdk.Context, message map[string]any, _ sdk.MessageRenderOptions, width int) ([]string, error) {
		details := asMap(message["details"])
		recap := strField(details, "recap")
		if recap == "" {
			recap = msgContentText(message)
		}
		return RenderRecapNotice(ctx.UITheme(), recap, width), nil
	}
	e.MessageRenderer("omp.recap", recapRenderer)
	e.MessageRenderer("idle_recap", recapRenderer)

	// 7. Elided tool-calls marker (`omp.tool.elided`)
	e.MessageRenderer("omp.tool.elided", func(ctx sdk.Context, message map[string]any, _ sdk.MessageRenderOptions, width int) ([]string, error) {
		details := asMap(message["details"])
		count := msgInt(details, "count")
		if count <= 0 {
			count = 1
		}
		row := RenderElidedToolsMarker(ctx.UITheme(), count, width)
		if row == "" {
			return nil, nil
		}
		return []string{row}, nil
	})

	// 8. Tangent notices (`omp.tangent`, `background-tan-dispatch`)
	tangentRenderer := func(ctx sdk.Context, message map[string]any, _ sdk.MessageRenderOptions, width int) ([]string, error) {
		details := asMap(message["details"])
		state := strField(details, "state")
		if state == "" {
			state = "dispatched"
		}
		jobID := strField(details, "jobId")
		if jobID == "" {
			jobID = strField(details, "jobID")
		}
		work := strField(details, "work")
		if work == "" {
			work = previewLine(msgContentText(message), 120)
		}
		durMs := msgInt64(details, "durationMs")
		row := RenderTangentNotice(ctx.UITheme(), state, jobID, work, durMs, width)
		if row == "" {
			return nil, nil
		}
		return []string{row}, nil
	}
	e.MessageRenderer("omp.tangent", tangentRenderer)
	e.MessageRenderer("background-tan-dispatch", tangentRenderer)

	// 9. Cache-miss & served-model markers (`omp.marker.cache-miss`, `omp.marker.served-model`)
	e.MessageRenderer("omp.marker.cache-miss", func(ctx sdk.Context, message map[string]any, _ sdk.MessageRenderOptions, width int) ([]string, error) {
		details := asMap(message["details"])
		reprocessed := msgInt(details, "reprocessedTokens")
		row := RenderCacheMissMarker(ctx.UITheme(), reprocessed, width)
		if row == "" {
			return nil, nil
		}
		return []string{row}, nil
	})
	e.MessageRenderer("omp.marker.served-model", func(ctx sdk.Context, message map[string]any, _ sdk.MessageRenderOptions, width int) ([]string, error) {
		details := asMap(message["details"])
		requested := strField(details, "requested")
		served := strField(details, "served")
		row := RenderServedModelMarker(ctx.UITheme(), requested, served, width)
		if row == "" {
			return nil, nil
		}
		return []string{row}, nil
	})

	// 10. MCP OAuth authorization link card (`omp.mcp.auth-link`)
	e.MessageRenderer("omp.mcp.auth-link", func(ctx sdk.Context, message map[string]any, _ sdk.MessageRenderOptions, width int) ([]string, error) {
		details := asMap(message["details"])
		serverName := strField(details, "serverName")
		authURL := strField(details, "authUrl")
		if authURL == "" {
			authURL = strField(details, "authURL")
		}
		if authURL == "" {
			authURL = strings.TrimSpace(msgContentText(message))
		}
		return RenderMCPAuthLinkCard(ctx.UITheme(), serverName, authURL, true, width), nil
	})

	// 11. IRC / workpool incoming message card (`irc:incoming`, `omp.irc`)
	ircRenderer := func(ctx sdk.Context, message map[string]any, options sdk.MessageRenderOptions, width int) ([]string, error) {
		details := asMap(message["details"])
		kind := strField(details, "kind")
		if kind == "" {
			kind = "incoming"
		}
		sender := strField(details, "from", "sender")
		if sender == "" {
			sender = "agent"
		}
		target := strField(details, "to", "target")
		body := strField(details, "body")
		if body == "" {
			body = msgContentText(message)
		}
		age := strField(details, "age")
		meta := msgStringSlice(details, "tags")
		return RenderIRCCard(ctx.UITheme(), kind, sender, target, body, age, meta, options.Expanded, width), nil
	}
	e.MessageRenderer("irc:incoming", ircRenderer)
	e.MessageRenderer("omp.irc", ircRenderer)
}
