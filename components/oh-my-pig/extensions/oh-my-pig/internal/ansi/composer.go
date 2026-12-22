package ansi

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/kit"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// Above-editor status-band widget (`omp-status-band`) rendered via PiG SDK's
// Context.SetWidgetRenderer over PiG's own stock editor:
//   - Optional pinned provider-error banner (`RenderErrorBanner`).
//   - Optional `  ⎋ Working…` working row (`RenderWorkingRow`) paired with
//     `ctx.SetWorkingVisible(false)` so PiG's own working border/loader is
//     suppressed and never duplicated.
//   - omp's filled powerline status band with embedded context gauge
//     (`▶─0.4%───╎───┃───128K─`).
//
// PiG's stock editor draws the prompt itself (no Context.SetEditorComponent
// delegation): slash (`/`) and `@` file completion, history, bracketed paste,
// and clean `/quit` / Ctrl+C / Ctrl+D exit remain PiG's native paths.
//
// upstream:
//   packages/tui/src/components/composer/band.ts:10-46
//   packages/tui/src/status-line/component.ts:3201-3636
//   packages/tui/src/status-line/segments.ts:218-232,365-381
//   packages/tui/src/overlays/error-banner.ts:26-53
//   packages/coding-agent/src/modes/interactive-mode.ts:9246-9259

const (
	statusBandWidgetKey        = "omp-status-band"
	nativeErrorBannerWidgetKey = "omp-error-banner"
)

// BuildNativeErrorBannerView builds the structured kit.View for Tern's dock
// error banner (`omp.errorBanner`), using omp's formatted provider error text
// and omitting the terminal-only "Dismissed when you send your next message."
// hint (Tern's frontend adds Details/Dismiss buttons per overlays/error-banner.ts:60-82).
// Returns (zero, false) when message is empty.
func BuildNativeErrorBannerView(message string) (kit.View, bool) {
	formatted := strings.TrimSpace(sanitizeDisplayText(formatProviderErrorMessage(message)))
	if formatted == "" {
		return kit.View{}, false
	}
	msgNode := kit.NewText(formatted, 0, 0)
	msgNode.ID = "omp.errorBanner.message"
	root := kit.NewContainer(msgNode)
	root.ID = "omp.errorBanner"
	return kit.View{Root: root}, true
}

// httpStatusJSONErrorRe matches PiG's OpenAI/HTTP provider error string format:
// `400: {"message":...}` or `400 {"error":{"message":...}}` (optionally prefixed
// with `Error:` or `HTTP`).
var httpStatusJSONErrorRe = regexp.MustCompile(`^(?:Error:\s*)?(?:HTTP\s+)?(\d{3})\s*:?\s*(\{[\s\S]*\})\s*$`)

// formatProviderErrorMessage unpacks raw HTTP JSON error payloads into omp's
// human-readable format: `<status> <message> (type=<type> param=<param> code=<code>)`.
// Non-JSON or already-formatted messages pass through unchanged.
// upstream: packages/ai/src/utils/http-inspector.ts:317-346
func formatProviderErrorMessage(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	statusPrefix := ""
	bodyText := trimmed
	if m := httpStatusJSONErrorRe.FindStringSubmatch(trimmed); m != nil {
		statusPrefix = m[1] + " "
		bodyText = strings.TrimSpace(m[2])
	} else if !strings.HasPrefix(trimmed, "{") {
		return trimmed
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(bodyText), &payload); err != nil || payload == nil {
		return trimmed
	}
	errObj := asMap(payload["error"])
	if errObj == nil {
		errObj = payload
	}
	strProp := func(m map[string]any, key string) string {
		if m == nil {
			return ""
		}
		if s, ok := m[key].(string); ok {
			return strings.TrimSpace(s)
		}
		return ""
	}
	core := strProp(errObj, "message")
	if core == "" {
		core = strProp(payload, "message")
	}
	if core == "" && asMap(payload["error"]) == nil {
		core = strProp(payload, "error")
	}
	if core == "" {
		return trimmed
	}
	var extras []string
	if v := strProp(errObj, "type"); v != "" {
		extras = append(extras, "type="+v)
	} else if v := strProp(payload, "type"); v != "" {
		extras = append(extras, "type="+v)
	}
	if v := strProp(errObj, "param"); v != "" {
		extras = append(extras, "param="+v)
	} else if v := strProp(payload, "param"); v != "" {
		extras = append(extras, "param="+v)
	}
	if v := strProp(errObj, "code"); v != "" {
		extras = append(extras, "code="+v)
	} else if v := strProp(payload, "code"); v != "" {
		extras = append(extras, "code="+v)
	}
	if len(extras) == 0 {
		return statusPrefix + core
	}
	return statusPrefix + core + " (" + strings.Join(extras, " ") + ")"
}

// RenderErrorBanner renders omp's pinned provider-error banner above the status
// band (between two red horizontal rules with "Dismissed when you send your
// next message.").
// upstream: packages/tui/src/overlays/error-banner.ts:37-53,
//
//	packages/tui/src/chrome/error-block.ts:34-63
func RenderErrorBanner(theme sdk.UITheme, message string, width int) []string {
	msg := strings.TrimSpace(sanitizeDisplayText(formatProviderErrorMessage(message)))
	if msg == "" || width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	rule := p.fg("error", strings.Repeat(unicodeSymbols.boxHoriz, width))
	const maxBannerRows = 4
	const contIndent = "  "
	contentWidth := max(1, width-2) // Text(..., 1, 0) horizontal padding
	wrapWidth := max(1, contentWidth-len(contIndent))
	rawLines := strings.Split(replaceTabs(msg), "\n")
	var logical []string
	for _, l := range rawLines {
		if t := strings.TrimSpace(l); t != "" {
			logical = append(logical, t)
		}
	}
	if len(logical) == 0 {
		logical = []string{"Unknown error"}
	}
	var wrapped []string
	for idx, l := range logical {
		var styled string
		if idx == 0 {
			styled = p.bold(p.fg("error", unicodeSymbols.statusError+" "+l))
		} else {
			styled = p.fg("error", l)
		}
		for _, row := range wrapAnsi(styled, wrapWidth) {
			if len(wrapped) == 0 {
				wrapped = append(wrapped, " "+row)
			} else {
				wrapped = append(wrapped, " "+contIndent+row)
			}
		}
	}
	if len(wrapped) > maxBannerRows {
		hidden := len(wrapped) - maxBannerRows
		wrapped = wrapped[:maxBannerRows]
		wrapped = append(wrapped, " "+p.fg("dim", fmt.Sprintf("%s… +%d more %s (%s to expand)", contIndent, hidden, pluralize("line", hidden), expandKeyHint())))
	}

	out := make([]string, 0, len(wrapped)+4)
	out = append(out, "")
	out = append(out, rule)
	out = append(out, wrapped...)
	out = append(out, " "+p.fg("dim", "Dismissed when you send your next message."))
	out = append(out, rule)
	return clampRows(out, width)
}

// RenderStatusBandWidget builds the above-editor widget rows directly above
// PiG's editor:
//   - Optional pinned provider-error banner (cleared on next user turn)
//   - Optional `  ⎋ Working…` row while working (with right-docked session
//     title trailer when room allows), or an idle right-aligned session title
//     row when a session name is set (matching omp 19.4.7 top-band composer,
//     where `session_name` moves out of the band onto the row above it).
//   - The 1-row omp status band with embedded context gauge
func RenderStatusBandWidget(theme sdk.UITheme, d StatusLineData, width int) []string {
	if width <= 0 {
		return nil
	}
	var rows []string
	if d.PinnedError != "" {
		rows = append(rows, RenderErrorBanner(theme, d.PinnedError, width)...)
		rows = append(rows, "")
	}
	trailer := formatSessionTitleTrailer(d.SessionName)
	if d.RetryAttempt > 0 && d.RetryMaxAttempts > 0 {
		now := d.Now
		if now.IsZero() {
			now = time.Now()
		}
		rem := d.RetryDeadline.Sub(now)
		tot := time.Duration(d.RetryTotalSeconds) * time.Second
		rows = append(rows, dockWorkingRowTrailer(RenderRetryWorkingRow(theme, d.RetryAttempt, d.RetryMaxAttempts, d.RetryReason, rem, tot, width), trailer, width))
	} else if d.Working {
		msg := d.WorkingMessage
		if msg == "" {
			msg = defaultWorkingMessage
		}
		now := d.Now
		var wrow string
		if !now.IsZero() && !d.ReduceMotion {
			wrow = RenderWorkingRowShimmer(theme, msg, now, d.SessionName, false, width)
		} else {
			wrow = RenderWorkingRow(theme, msg, width)
		}
		rows = append(rows, dockWorkingRowTrailer(wrow, trailer, width))
	} else if d.ShowRetryHint {
		rows = append(rows, dockWorkingRowTrailer(RenderRetryHintRow(theme, "F5", width), trailer, width))
	} else if trailer != "" {
		// Idle band-mode title row right-aligned directly above the band.
		// upstream: packages/coding-agent/src/ui/styles/dock/status.ts:43-47
		shown := truncateWidth(trailer, width)
		pad := max(0, width-tui.VisibleWidth(shown))
		rows = append(rows, strings.Repeat(" ", pad)+shown)
	}
	if !d.OmitTopBand {
		if band := RenderStatusBand(theme, d, width); band != "" {
			rows = append(rows, band)
		}
	}
	return clampRows(rows, width)
}

// formatSessionTitleTrailer formats the band composer's right-docked session
// title trailer (`\x1b[2;3m<title>\x1b[23;22m`, matching omp 19.4.7
// interactive-mode.ts:927-939). Returns "" when name is empty.
func formatSessionTitleTrailer(name string) string {
	clean := flattenLine(name)
	if clean == "" {
		return ""
	}
	return "\x1b[2;3m" + clean + "\x1b[23;22m"
}

// dockWorkingRowTrailer docks trailer against the right edge of body when at
// least 2 cells remain between them (matching styles/dock/working.ts:124-128).
func dockWorkingRowTrailer(body, trailer string, width int) string {
	if trailer == "" {
		return body
	}
	gap := width - tui.VisibleWidth(body) - tui.VisibleWidth(trailer)
	if gap < 2 {
		return body
	}
	return body + strings.Repeat(" ", gap) + trailer
}

// RenderWorkingRow draws omp's terminal working row placed above the band:
// `  ⎋ Working…` (or the current intent label), muted foreground, clamped to width.
// upstream: packages/coding-agent/src/ui/styles/dock/working.ts:130-154
func RenderWorkingRow(theme sdk.UITheme, message string, width int) string {
	if width <= 0 {
		return ""
	}
	p := paletteFromTheme(theme)
	msg := flattenLine(message)
	if msg == "" {
		msg = defaultWorkingMessage
	}
	// Loader pads 1 space on the left; interactive-mode.ts passes
	// ` ${appKey("app.interrupt")}` (" ⎋"), producing two leading spaces before ⎋.
	line := " " + p.fg("muted", " ⎋") + " " + p.fg("muted", msg)
	return clampRow(line, width)
}

// formatBrandTimer mirrors packages/tui/src/status-line/segments.ts:257-262:
// whole seconds → minutes → hours (capped at 99h).
func formatBrandTimer(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d / time.Second)
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	if secs < 3600 {
		return fmt.Sprintf("%dm", secs/60)
	}
	hours := secs / 3600
	if hours > 99 {
		hours = 99
	}
	return fmt.Sprintf("%dh", hours)
}

// formatEmbeddedContextPercent mirrors packages/tui/src/status-line/component.ts:643-645:
// one decimal when 0 < pct < 1 (e.g. `0.4%`), otherwise rounded integer (`3%`).
func formatEmbeddedContextPercent(percent float64) string {
	if percent > 0 && percent < 1 {
		return fmt.Sprintf("%.1f%%", percent)
	}
	return fmt.Sprintf("%d%%", int(math.Round(percent)))
}

// embeddedContextGaugeMinWidth mirrors packages/tui/src/status-line/component.ts:648-651.
func embeddedContextGaugeMinWidth(percent *float64, contextWindow int) int {
	pctW := 0
	if percent != nil {
		pctW = len(formatEmbeddedContextPercent(*percent)) + 2
	}
	return pctW + len(formatNumber(contextWindow)) + 2
}

// defaultCompactionBoundaries mirrors omp 19.4.7's default compaction boundary
// positions (compaction.ts:369-467, context-usage-runtime.ts:21-38,
// compaction-methods.ts:119-136, speculation-lead.ts:13-24):
//   - effectiveReserveTokens = max(floor(window * 0.15), 16384)
//   - resolveBudgetReserveTokens falls back to proportionalReserveTokens when
//     defaulted reserve >= window - proportionalReserveTokens
//   - thresholdTokens = min(window - reserveTokens, DEFAULT_THRESHOLD_CEILING_TOKENS=690_000)
//   - speculation is only active when resolveSpeculationMethod returns a
//     non-local method (e.g. handoff/soft/remote); when snapcompact is available
//     (vision models under default methodOrder), speculation is omitted (speculationPct = 0).
func defaultCompactionBoundaries(contextWindow int, hasVision bool) (speculationPct float64, thresholdPct float64, ok bool) {
	if contextWindow <= 0 {
		return 0, 0, false
	}
	const (
		defaultReserve          = 16384
		defaultThresholdCeiling = 690_000
	)
	propReserve := max(1, int(math.Floor(float64(contextWindow)*0.15)))
	reserve := max(propReserve, defaultReserve)
	if reserve >= contextWindow-propReserve || reserve >= contextWindow {
		reserve = propReserve
	}
	budget := max(0, min(contextWindow-1, contextWindow-reserve))
	threshold := min(budget, defaultThresholdCeiling)
	if threshold <= 0 || threshold > contextWindow {
		return 0, 0, false
	}
	thresholdPct = (float64(threshold) / float64(contextWindow)) * 100.0
	if !hasVision {
		lead := int(math.Floor(float64(threshold) * 0.125))
		if lead < 8192 {
			lead = 8192
		}
		if lead > 32000 {
			lead = 32000
		}
		specTokens := max(0, threshold-lead)
		speculationPct = (float64(specTokens) / float64(contextWindow)) * 100.0
	}
	return speculationPct, thresholdPct, true
}

// buildContextGaugeFill ports packages/tui/src/status-line/component.ts:3488-3636
// (`#buildContextGaugeFill`) for embedded mode (the omp v19.1.1 default).
func (p palette) buildContextGaugeFill(gapWidth int, d StatusLineData, embedContext bool) string {
	if gapWidth <= 0 {
		return ""
	}
	accentRGB, hasSessionAccent := p.sessionAccentRGB(d.SessionName)
	usedColor := p.fgAnsi("borderAccent")
	if hasSessionAccent {
		usedColor = rgbFgAnsi(accentRGB, p.mode)
	}
	syms := activeSymbolsFor(d.SymbolPreset)
	horizontal := syms.boxHoriz
	if d.ContextLineMode == "off" || (d.ContextPercent == nil && d.ContextWindow <= 0) {
		return "\x1b[49m" + usedColor + strings.Repeat(horizontal, gapWidth) + "\x1b[39m"
	}
	clampedPct := 0.0
	if d.ContextPercent != nil {
		clampedPct = math.Min(100, math.Max(0, *d.ContextPercent))
	}
	percentOverflow := d.ContextPercent != nil && *d.ContextPercent > 100

	percentLabel := ""
	windowLabel := ""
	percentStart := -1
	windowStart := -1
	scaleWidth := gapWidth
	if embedContext && d.ContextWindow > 0 {
		candidatePct := ""
		if d.ContextPercent != nil {
			if percentOverflow {
				candidatePct = formatEmbeddedContextPercent(*d.ContextPercent)
			} else {
				candidatePct = formatEmbeddedContextPercent(clampedPct)
			}
		}
		candidateWin := formatNumber(d.ContextWindow)
		if d.Compactions > 0 {
			candidateWin += fmt.Sprintf(" ×%d", d.Compactions)
		}
		minW := len(candidateWin) + 2
		if candidatePct != "" {
			minW += len(candidatePct) + 2
		}
		if gapWidth >= minW {
			percentLabel = candidatePct
			windowLabel = candidateWin
			if percentOverflow {
				percentStart = gapWidth - len(percentLabel)
				windowStart = percentStart - 1 - len(windowLabel)
			} else {
				windowStart = gapWidth - len(windowLabel) - 1
			}
			scaleWidth = windowStart
		}
	}

	usedCount := min(scaleWidth, max(1, int(math.Round((clampedPct/100.0)*float64(scaleWidth)))))
	unusedColor := p.fgAnsi("border")

	speculationIdx := -1
	thresholdIdx := -1
	mode := d.ContextLineMode
	if mode == "" {
		mode = "embedded"
	}
	if (mode == "annotated" || mode == "embedded") && !d.AutoCompactDisabled && gapWidth >= 8 && scaleWidth > 0 {
		if specPct, threshPct, ok := defaultCompactionBoundaries(d.ContextWindow, d.ModelHasVision); ok {
			cellFor := func(pct float64) int {
				return min(scaleWidth-1, max(0, int(math.Round((pct/100.0)*float64(scaleWidth)))))
			}
			thresholdIdx = cellFor(threshPct)
			if specPct > 0 {
				speculationIdx = cellFor(specPct)
				if speculationIdx == thresholdIdx {
					speculationIdx = -1
				}
			}
		}
	}

	if percentLabel != "" && percentStart < 0 {
		maxStart := scaleWidth - len(percentLabel) - 1
		preferredStart := min(maxStart, max(1, usedCount))
		overlapsBoundary := func(start int) bool {
			end := start + len(percentLabel)
			return (speculationIdx >= start && speculationIdx < end) || (thresholdIdx >= start && thresholdIdx < end)
		}
		for dist := 0; dist <= maxStart; dist++ {
			left := preferredStart - dist
			if left >= 1 && !overlapsBoundary(left) {
				percentStart = left
				break
			}
			if dist == 0 {
				continue
			}
			right := preferredStart + dist
			if right <= maxStart && !overlapsBoundary(right) {
				percentStart = right
				break
			}
		}
	}

	speculationGlyph := syms.contextSpeculation
	thresholdGlyph := syms.contextCompaction
	speculationColor := p.fgAnsi("muted")
	overflowColor := p.fgAnsi("error")
	thresholdColor := usedColor
	if hasSessionAccent {
		thresholdColor = rgbFgAnsi(adjustHsvRGB(accentRGB, 0.7, 0.75), p.mode)
	} else if accent, ok := themeTokenRGB(p.theme, "borderAccent"); ok {
		thresholdColor = rgbFgAnsi(adjustHsvRGB(accent, 0.7, 0.75), p.mode)
	} else if p.titanium {
		if accent, ok := titaniumFgColors["borderAccent"]; ok {
			thresholdColor = rgbFgAnsi(adjustHsvRGB(accent, 0.7, 0.75), p.mode)
		}
	}
	percentEnd := -1
	if percentStart >= 0 {
		percentEnd = percentStart + len(percentLabel)
	}
	windowEnd := -1
	if windowStart >= 0 {
		windowEnd = windowStart + len(windowLabel)
	}

	var out strings.Builder
	out.WriteString("\x1b[49m")
	activeColor := ""
	i := 0
	for i < gapWidth {
		var color, text string
		switch {
		case i >= percentStart && i < percentEnd:
			end := min(percentEnd, gapWidth)
			if percentOverflow {
				color = overflowColor
			} else {
				color = usedColor
			}
			text = percentLabel[i-percentStart : end-percentStart]
			i = end
		case i == thresholdIdx:
			color = thresholdColor
			text = thresholdGlyph
			i++
		case i == speculationIdx:
			color = speculationColor
			text = speculationGlyph
			i++
		default:
			inWindow := i >= windowStart && i < windowEnd
			var end int
			if inWindow {
				end = min(windowEnd, gapWidth)
			} else if i < usedCount {
				end = min(usedCount, gapWidth)
			} else {
				end = gapWidth
			}
			if percentStart > i && percentStart < end {
				end = percentStart
			}
			if thresholdIdx > i && thresholdIdx < end {
				end = thresholdIdx
			}
			if speculationIdx > i && speculationIdx < end {
				end = speculationIdx
			}
			if !inWindow && windowStart > i && windowStart < end {
				end = windowStart
			}
			if inWindow {
				color = thresholdColor
				text = windowLabel[i-windowStart : end-windowStart]
			} else {
				if i < usedCount {
					color = usedColor
				} else {
					color = unusedColor
				}
				text = strings.Repeat(horizontal, end-i)
			}
			i = end
		}
		if color != activeColor {
			out.WriteString(color)
			activeColor = color
		}
		out.WriteString(text)
	}
	out.WriteString("\x1b[39m")
	return out.String()
}

// RenderStatusBand renders omp's band-composer top row:
//
//	π > ◑ Proof 1 > 🗑 path ▶─0.4%───────────╎───────┃─────────128K─
//
// With `statusLine.contextLine` == "embedded" (the default) and contextWindow > 0,
// the standalone `◫ 0.4%/128K` segment is omitted and drawn into the gauge fill.
// upstream: packages/tui/src/status-line/component.ts:3201-3476
func RenderStatusBand(theme sdk.UITheme, d StatusLineData, width int) string {
	return RenderStatusTop(theme, d, "top-band", width)
}

// RenderStatusTop renders omp's top status chrome for any of the three
// attachments (`top-band`, `top-border`, `top-rule-chip`), supporting all 7
// separator presets, left+right powerline caps, transparent mode, faint
// subagent-focus SGR, right-side segments, and embedded context gauge.
// upstream: packages/coding-agent/src/ui/styles/status/top.ts:143-195
func RenderStatusTop(theme sdk.UITheme, d StatusLineData, attachment string, width int) string {
	p := paletteFromTheme(theme)
	if width <= 0 {
		return ""
	}
	if attachment == "" {
		attachment = "top-band"
	}
	isRuleChip := attachment == "top-rule-chip"
	isBand := attachment == "top-band"

	spec := resolveStatusPreset(d)
	syms := activeSymbolsFor(d.SymbolPreset)
	contextMode := d.ContextLineMode
	if contextMode == "" {
		contextMode = "embedded"
	}
	embedContext := !isRuleChip && contextMode == "embedded" && d.ContextWindow > 0

	segs := p.buildStatusSegmentsWithPriority(d, spec, syms, isBand, embedContext)
	if len(segs) == 0 {
		return ""
	}

	bgAnsi := "\x1b[49m"
	if !d.Transparent {
		if bg := p.bgAnsi("statusLineBg"); bg != "" {
			bgAnsi = bg
		}
	}
	transparentBg := d.Transparent || bgAnsi == "" || bgAnsi == "\x1b[49m"
	fgAnsi := p.fgAnsi("text")
	sepAnsi := p.fgAnsi("statusLineSep")
	if sepAnsi == "" {
		sepAnsi = p.fgAnsi("dim")
	}

	var seps statusSepPair
	if isRuleChip {
		l, r := resolvePlainSeparators(spec.Separator, syms)
		seps = statusSepPair{left: l, right: r}
	} else {
		seps = resolveTopBandSeparators(spec.Separator, syms)
	}
	useCaps := seps.hasCaps && !transparentBg
	capLeftOuter := ""
	if isBand && useCaps {
		capLeftOuter = syms.sepPowerlineCapL
	}
	extraLeft := 0
	extraRight := 0
	if useCaps {
		extraLeft = tui.VisibleWidth(seps.capRight) + tui.VisibleWidth(capLeftOuter)
		extraRight = tui.VisibleWidth(seps.capLeft)
	}

	minGaugeW := 0
	if embedContext {
		minGaugeW = embeddedContextGaugeMinWidth(d.ContextPercent, d.ContextWindow)
		if d.Compactions > 0 {
			minGaugeW += len(fmt.Sprintf(" ×%d", d.Compactions))
		}
	}
	groups := "both"
	if isRuleChip {
		groups = "right"
	}
	sepW := tui.VisibleWidth(seps.left)
	leftSegs, rightSegs, leftW, rightW := layoutStatusSegments(
		segs, width, sepW, groups, extraLeft, extraRight,
		func(totalSegs, lw, rw int) int {
			if minGaugeW == 0 {
				if lw > 0 && rw > 0 {
					return 1
				}
				return 0
			}
			if totalSegs == 1 && lw+rw+minGaugeW > width {
				return 1
			}
			return minGaugeW
		},
	)
	if len(leftSegs) == 0 && len(rightSegs) == 0 {
		return ""
	}

	capFg := strings.Replace(bgAnsi, "\x1b[48;", "\x1b[38;", 1)
	faintCapOff := ""
	if d.Faint {
		faintCapOff = "\x1b[22m"
	}
	paintGroup := func(list []renderedSegment, sepGlyph string) string {
		if len(list) == 0 {
			return ""
		}
		texts := make([]string, len(list))
		for i, s := range list {
			texts[i] = s.text
		}
		sepJoin := " " + sepAnsi + sepGlyph + fgAnsi + " "
		return bgAnsi + fgAnsi + " " + strings.Join(texts, sepJoin) + " \x1b[0m"
	}

	leftInner := paintGroup(leftSegs, seps.left)
	rightInner := paintGroup(rightSegs, seps.right)
	leftRendered := ""
	if leftInner != "" {
		if capLeftOuter != "" {
			leftRendered += capFg + faintCapOff + capLeftOuter + "\x1b[0m"
		}
		leftRendered += leftInner
		if useCaps && seps.capRight != "" {
			leftRendered += capFg + faintCapOff + seps.capRight + "\x1b[0m"
		}
	}
	rightRendered := ""
	if rightInner != "" {
		if useCaps && seps.capLeft != "" {
			rightRendered += capFg + faintCapOff + seps.capLeft + "\x1b[0m"
		}
		rightRendered += rightInner
	}

	var row string
	if isRuleChip && (leftRendered == "" || rightRendered == "") {
		if leftRendered != "" && rightRendered != "" {
			row = leftRendered + " " + rightRendered
		} else {
			row = leftRendered + rightRendered
		}
	} else {
		gapWidth := max(0, width-leftW-rightW)
		if gapWidth == 0 {
			row = leftRendered + rightRendered
		} else {
			gauge := p.buildContextGaugeFill(gapWidth, d, embedContext)
			row = leftRendered + gauge + rightRendered
		}
	}
	if d.Faint || d.FocusedAgentID != "" {
		row = "\x1b[2m" + strings.ReplaceAll(row, "\x1b[0m", "\x1b[0m\x1b[2m") + "\x1b[22m"
	}
	return clampRow(row, width)
}

// ompBandEditor wraps PiG's default editor to match omp's band composer style
// (`packages/tui/src/components/composer/band.ts`):
//   - Strips the stock editor's top and bottom horizontal `────` border rules
//     (the filled powerline `omp-status-band` directly above serves as the top
//     chrome row, and there is no bottom bar).
//   - Anchors the first prompt line with omp's curved `╰─ ` cue (and aligns
//     continuation lines beneath it with 3 spaces).
//   - Preserves all native input, `/` & `@` autocomplete popups, history,
//     bracketed paste, and `/quit` / Ctrl+C / Ctrl+D handling by delegating
//     everything except border chrome to the embedded `*sdk.Editor`.
type ompBandEditor struct {
	*sdk.Editor
	ctx        sdk.Context
	maxVisRows int
}

func newOmpBandEditor(base *sdk.Editor, ctx sdk.Context) *ompBandEditor {
	return &ompBandEditor{Editor: base, ctx: ctx, maxVisRows: 10}
}

// HandleInput switches the host editor's autocomplete row limit to 9 before `@`
// mention suggestions are built (so the 1-row category tab header + 9 list rows
// = 10 rows total with an exact 9-row scrollbar thumb) and restores 10 for `/`
// and other triggers.
func (e *ompBandEditor) HandleInput(data string) error {
	switch data {
	case "\x1b":
		ClearInlineReportWidget(e.ctx)
	case "@":
		if e.maxVisRows != 9 {
			if err := e.Editor.SetAutocompleteMaxVisible(9); err == nil {
				e.maxVisRows = 9
			}
		}
	case "/":
		if e.maxVisRows != 10 {
			if err := e.Editor.SetAutocompleteMaxVisible(10); err == nil {
				e.maxVisRows = 10
			}
		}
	}
	return e.Editor.HandleInput(data)
}

// EmbedWorkingStatus lets ompBandEditor receive live working and auto-retry
// status snapshots from the PiG host via SetWorkingStatusIndicator.
func (e *ompBandEditor) EmbedWorkingStatus() bool { return true }

// SetWorkingStatusIndicator forwards host retry countdown status to chromeState
// so RenderRetryWorkingRow renders live during auto-retry.
func (e *ompBandEditor) SetWorkingStatusIndicator(status *sdk.EditorStatus) error {
	if st := chromeSession(e.ctx); st != nil {
		st.onEditorWorkingStatus(status)
	}
	return nil
}

// isHorizontalBorderRow reports whether plain is a full-width stock editor
// border line (`────...` or `─── ↑ N more ───` / `─── ↓ N more ───`).
func isHorizontalBorderRow(line string) bool {
	plain := strings.TrimSpace(StripANSI(line))
	if plain == "" {
		return false
	}
	hasDash := false
	for _, r := range plain {
		if r == '─' {
			hasDash = true
			continue
		}
		if r == ' ' || r == '↑' || r == '↓' || (r >= '0' && r <= '9') || strings.ContainsRune("more.", r) {
			continue
		}
		return false
	}
	return hasDash
}

// splitEditorFrame splits PiG's stock editor rows (`e.Editor.Render`) into:
//   - content: visible editor content rows between top and bottom borders
//   - popup:   optional slash/file autocomplete popup rows after bottom border
func splitEditorFrame(lines []string) (content, popup []string) {
	if len(lines) == 0 {
		return nil, nil
	}
	startIdx := 0
	if isHorizontalBorderRow(lines[0]) {
		startIdx = 1
	}
	botIdx := len(lines)
	for i := startIdx; i < len(lines); i++ {
		if isHorizontalBorderRow(lines[i]) {
			botIdx = i
			break
		}
	}
	content = lines[startIdx:botIdx]
	if botIdx+1 < len(lines) {
		popup = lines[botIdx+1:]
	}
	return content, popup
}

// renderOmpBandRows transforms PiG's stock editor rows (from `e.Editor.Render`)
// into omp's unboxed `╰─ ` prompt, preserving both the inverse fake cursor and
// `\x1b_pi:c\x07` hardware cursor marker strictly after the `╰─ ` gutter.
// Any autocomplete popup rows below the bottom border are rendered flush-left
// at full width (without the 3-space continuation indent) so a right-edge
// scrollbar sits flush against column `width`.
func renderOmpBandRows(theme sdk.UITheme, lines []string, width int) []string {
	content, popup := splitEditorFrame(lines)
	return formatOmpBandRows(theme, content, popup, width, "", "")
}

// ompGutterColorToken mirrors omp 19.4.7 composerBorderColor
// (packages/coding-agent/src/modes/interactive/border-color.ts:23-33):
// bash mode (`!` prefix) -> `bashMode` (#00ff88);
// python mode (`$` prefix) -> `pythonMode` (#f0c040);
// otherwise thinking-level color (or `accent` when thinking is unset/high).
func ompGutterColorToken(content []string, thinkingLevel string) string {
	if len(content) > 0 {
		plain := strings.TrimLeft(StripANSI(content[0]), " \t")
		if strings.HasPrefix(plain, "!") {
			return "bashMode"
		}
		if strings.HasPrefix(plain, "$") {
			return "pythonMode"
		}
	}
	switch strings.ToLower(strings.TrimSpace(thinkingLevel)) {
	case "off":
		return "thinkingOff"
	case "minimal":
		return "thinkingMinimal"
	case "low":
		return "thinkingLow"
	case "medium":
		return "thinkingMedium"
	case "high":
		return "thinkingHigh"
	case "xhigh":
		return "thinkingXhigh"
	case "max":
		return "thinkingMax"
	default:
		return "accent"
	}
}

// ompEditorTextFg wraps the editor row's default-foreground text in omp 19.4.7's
// resolved dark text foreground (`#e5e5e7` = `38;2;229;229;231` on truecolor,
// packages/tui/src/theme/color.ts:39 + term/painters/editor.ts:551) when
// titanium truecolor/256color is active and NO_COLOR is unset.
var ompResolvedDarkTextRGB = rgbTriplet{0xe5, 0xe5, 0xe7}

func styleOmpEditorRow(p palette, row string) string {
	if !p.titanium || noColorActive() {
		return row
	}
	// Only colorize when there is visible non-space content (empty prompt
	// carries only cursor markers and padding spaces, matching omp startup).
	if strings.TrimSpace(StripANSI(row)) == "" {
		return row
	}
	fg := rgbFgAnsi(ompResolvedDarkTextRGB, p.mode)
	if fg == "" {
		return row
	}
	// Trim trailing plain spaces before closing fg so we don't emit a dangling
	// foreground opener after the fake cursor reset on padded rows.
	trimmed := strings.TrimRight(row, " ")
	pad := row[len(trimmed):]
	return fg + strings.ReplaceAll(trimmed, "\x1b[39m", "\x1b[39m"+fg) + "\x1b[39m" + pad
}

func formatOmpBandRows(theme sdk.UITheme, content, popup []string, width int, thinkingLevel, sessionName string) []string {
	p := paletteFromTheme(theme)
	gutter := "╰─ "
	if !noColorActive() {
		tok := ompGutterColorToken(content, thinkingLevel)
		if tok != "bashMode" && tok != "pythonMode" && sessionName != "" {
			gutter = p.sessionAccentFg(sessionName, tok, "╰─ ")
		} else {
			gutter = p.fg(tok, "╰─ ")
		}
	}
	cont := "   "
	// Keep the hardware cursor marker (`\x1b_pi:c\x07`) and fake cursor strictly
	// after the gutter prefix; strip any stray carriage returns before joining so
	// the cursor can never jump back onto `╰` or `─`.
	out := make([]string, 0, len(content)+len(popup))
	for i, line := range content {
		prefix := cont
		if i == 0 {
			prefix = gutter
		}
		row := strings.ReplaceAll(line, "\r", "")
		row = styleOmpEditorRow(p, row)
		out = append(out, clampRow(prefix+row, width))
	}
	if len(out) == 0 {
		out = append(out, clampRow(gutter, width))
	}
	// Render autocomplete popup rows flush-left at full width (like omp) so
	// right-edge scrollbars align flush with column `width`.
	for _, line := range popup {
		row := strings.ReplaceAll(line, "\r", "")
		out = append(out, clampRow(row, width))
	}
	return out
}

// ompMentionPopupMaxWidth is upstream omp 19.4.7's `@` mention popup column cap.
const ompMentionPopupMaxWidth = 108

// isAtMentionContent reports whether the editor content's first line ends with
// an active `@...` mention token (preceded by start-of-line, whitespace, or an
// opening wrapper).
func isAtMentionContent(content []string) bool {
	if len(content) == 0 {
		return false
	}
	plain := strings.TrimRight(StripANSI(content[0]), " \t")
	if plain == "" {
		return false
	}
	idx := strings.LastIndexByte(plain, '@')
	if idx < 0 {
		return false
	}
	if idx > 0 {
		prev := plain[idx-1]
		if prev != ' ' && prev != '\t' && prev != '(' && prev != '[' && prev != '{' && prev != '<' && prev != '`' && prev != '"' && prev != '\'' {
			return false
		}
	}
	return !strings.ContainsAny(plain[idx:], " \t")
}

// renderMentionTabHeader renders omp 19.4.7's non-scrolling `@` mention
// category tab row outside the SelectList scroll region (no scrollbar).
func renderMentionTabHeader(theme sdk.UITheme, width int) string {
	p := paletteFromTheme(theme)
	const tabs = " · Files  ✦ Models  ≡ Chat  ⎇ Git  ⌁ MCP  ⇢ SSH  🔒 Secrets"
	if noColorActive() {
		return clampRow(" "+tabs, width)
	}
	return clampRow(" "+p.fg("dim", tabs), width)
}

// Render transforms PiG's stock editor rows into omp's unboxed `╰─ ` prompt.
func (e *ompBandEditor) Render(width int) ([]string, error) {
	const gutterWidth = 3 // "╰─ "
	innerW := width - gutterWidth
	if innerW < 4 {
		return e.Editor.Render(width)
	}
	lines, err := e.Editor.Render(innerW)
	if err != nil || len(lines) == 0 {
		return lines, err
	}
	content, popup := splitEditorFrame(lines)
	if len(popup) > 0 {
		mentionMode := isAtMentionContent(content)
		popupW := width
		if mentionMode && popupW > ompMentionPopupMaxWidth {
			popupW = ompMentionPopupMaxWidth
		}
		// Re-render at popupW so right-edge scrollbars sit at column `width`
		// for slash popups and capped at column 108 for `@` mention popups.
		if fullLines, fullErr := e.Editor.Render(popupW); fullErr == nil {
			if _, fullPopup := splitEditorFrame(fullLines); len(fullPopup) > 0 {
				popup = fullPopup
			}
		}
		if mentionMode {
			// Prepend the category tab bar outside the SelectList scroll region
			// (no scrollbar): 9 list rows (via SetAutocompleteMaxVisible(9)),
			// 10 rows total with the header, as in omp 19.4.7.
			header := renderMentionTabHeader(e.ctx.UITheme(), popupW)
			popup = append([]string{header}, popup...)
		}
	}
	var statusData StatusLineData
	if st := chromeSession(e.ctx); st != nil {
		st.noteDraft(draftModeOfContent(content))
		statusData = st.snapshot(e.ctx)
	}
	shape := settingString(e.ctx, "composer.shape", "band")
	if shape != "" && shape != "band" {
		return RenderComposerShape(e.ctx.UITheme(), shape, content, popup, statusData, width), nil
	}
	return formatOmpBandRows(e.ctx.UITheme(), content, popup, width, statusData.ThinkingLevel, statusData.SessionName), nil
}

// draftModeOfContent reads the draft's mode from the editor's content rows.
func draftModeOfContent(content []string) *StatusDraftMode {
	if len(content) == 0 {
		return nil
	}
	return DraftModeFromText(StripANSI(content[0]))
}

// noteDraft records the mode of the draft the editor just drew. The status
// line shows it in the brand's place, so a change repaints the status band.
func (s *chromeState) noteDraft(draft *StatusDraftMode) {
	s.mu.Lock()
	prev := s.data.Draft
	same := (prev == nil) == (draft == nil) && (prev == nil || *prev == *draft)
	if !same {
		s.data.Draft = draft
	}
	s.mu.Unlock()
	if !same {
		s.requestFooterRepaint()
	}
}
