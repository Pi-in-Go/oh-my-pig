package ansi

import (
	"fmt"
	"math"
	"strings"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// ═══════════════════════════════════════════════════════════════════════════
// Working row shimmer, retry countdown variant, retry hint row, and all 8
// composer shapes (`band`, `box`, `claude`, `pi`, `borderless`, `rule`,
// `field`, `rail`).
//
// upstream:
//   packages/coding-agent/src/ui/styles/dock/working.ts
//   packages/coding-agent/src/ui/dock/working.tsx
//   packages/coding-agent/src/ui/styles/composer/shapes.ts
//   packages/coding-agent/src/ui/styles/composer/frame.ts
// ═══════════════════════════════════════════════════════════════════════════

// shimmerText applies omp's 3-stop travelling shimmer sweep across text
// (low: dim, mid: muted/accent, high: bold accent) based on elapsed ms.
// upstream: packages/coding-agent/src/ui/styles/dock/working.ts `nO` / `qe`
func (p palette) shimmerText(text string, nowMs int64, sessionName string) string {
	runes := []rune(text)
	if len(runes) == 0 || noColorActive() {
		return p.fg("muted", text)
	}
	period := len(runes) + 12
	pos := int((nowMs / 80) % int64(period))
	accentRGB, hasAccent := p.sessionAccentRGB(sessionName)
	var sb strings.Builder
	for i, r := range runes {
		ch := string(r)
		dist := i - (pos - 6)
		if dist < 0 {
			dist = -dist
		}
		switch {
		case dist <= 1:
			if hasAccent {
				sb.WriteString(p.bold(wrapForeground(rgbFgAnsi(accentRGB, p.mode), ch)))
			} else {
				sb.WriteString(p.bold(p.fg("accent", ch)))
			}
		case dist <= 3:
			if hasAccent {
				sb.WriteString(wrapForeground(rgbFgAnsi(accentRGB, p.mode), ch))
			} else {
				sb.WriteString(p.fg("muted", ch))
			}
		default:
			sb.WriteString(p.fg("dim", ch))
		}
	}
	return sb.String()
}

// RenderWorkingRowShimmer draws omp's working indicator row with animated
// shimmer and optional session accent / maintenance spinner mode.
// upstream: packages/coding-agent/src/ui/styles/dock/working.ts:64-86
func RenderWorkingRowShimmer(theme sdk.UITheme, message string, now time.Time, sessionName string, reduceMotion bool, width int) string {
	if width <= 0 {
		return ""
	}
	p := paletteFromTheme(theme)
	msg := flattenLine(message)
	if msg == "" {
		msg = defaultWorkingMessage
	}
	var lead string
	if accentRGB, ok := p.sessionAccentRGB(sessionName); ok && !noColorActive() {
		dimRGB := adjustHsvRGB(accentRGB, 0.7, 0.75)
		lead = wrapForeground(rgbFgAnsi(dimRGB, p.mode), " ⎋")
	} else {
		lead = p.fg("muted", " ⎋")
	}
	var body string
	if reduceMotion || now.IsZero() {
		body = p.fg("muted", msg)
	} else {
		body = p.shimmerText(msg, now.UnixMilli(), sessionName)
	}
	return clampRow(" "+lead+" "+body, width)
}

// RenderRetryWorkingRow draws omp's retry countdown working row
// (`variant.kind === 'retry'`): ring/progress countdown, `Retrying · attempt N of M · reason`, `Cancel`.
// upstream: packages/coding-agent/src/ui/dock/working.tsx:13-65
func RenderRetryWorkingRow(theme sdk.UITheme, attempt, maxAttempts int, reason string, remaining, total time.Duration, width int) string {
	if width <= 0 {
		return ""
	}
	p := paletteFromTheme(theme)
	if remaining < 0 {
		remaining = 0
	}
	remSec := int(math.Ceil(remaining.Seconds()))
	ringGlyphs := []string{"○", "◔", "◑", "◕", "●"}
	ringIdx := 0
	if total > 0 {
		frac := 1.0 - float64(remaining)/float64(total)
		if frac < 0 {
			frac = 0
		}
		if frac > 1 {
			frac = 1
		}
		ringIdx = min(len(ringGlyphs)-1, int(math.Round(frac*float64(len(ringGlyphs)-1))))
	}
	lead := "  " + p.fg("warning", ringGlyphs[ringIdx])
	parts := []string{p.fg("warning", "Retrying")}
	if attempt > 0 && maxAttempts > 0 {
		parts = append(parts, p.fg("muted", fmt.Sprintf("attempt %d of %d", attempt, maxAttempts)))
	}
	if remSec > 0 {
		parts = append(parts, p.fg("dim", fmt.Sprintf("%ds", remSec)))
	}
	if r := flattenLine(reason); r != "" {
		parts = append(parts, p.fg("dim", previewLine(r, 48)))
	}
	parts = append(parts, p.fg("muted", "⎋ Cancel"))
	sep := p.fg("dim", unicodeSymbols.sepDot)
	return clampRow(lead+" "+strings.Join(parts, sep), width)
}

// RenderRetryHintRow draws omp's idle retry hint row (`omp.hint.retry`):
// `<key> to retry` (upstream: packages/coding-agent/src/ui/styles/dock/working.ts:87-94).
func RenderRetryHintRow(theme sdk.UITheme, key string, width int) string {
	if width <= 0 {
		return ""
	}
	p := paletteFromTheme(theme)
	if strings.TrimSpace(key) == "" {
		key = "F5"
	}
	return clampRow("  "+p.fg("dim", key)+p.fg("muted", " to retry"), width)
}

// ── Composer Shapes (8 built-in shapes) ─────────────────────────────────────
// upstream: packages/coding-agent/src/ui/styles/composer/shapes.ts

// ComposerShapeSpec describes the terminal geometry for one of omp's 8 composer shapes.
type ComposerShapeSpec struct {
	ID               string
	Label            string
	StatusAttachment string // "top-band" | "top-border" | "top-rule-chip" | ""
	BottomBar        string // "none" | "left" | "full"
	BottomBarGap     bool
	Filled           bool
	SideBorders      bool
	Gutter           string
	PaddingX         int
}

var composerShapes = map[string]ComposerShapeSpec{
	"band": {
		ID:               "band",
		Label:            "Status Band (Default)",
		StatusAttachment: "top-band",
		BottomBar:        "none",
		Gutter:           "╰─ ",
		PaddingX:         0,
	},
	"box": {
		ID:               "box",
		Label:            "Rounded Box",
		StatusAttachment: "top-border",
		BottomBar:        "none",
		SideBorders:      true,
		PaddingX:         2,
	},
	"claude": {
		ID:               "claude",
		Label:            "Claude Code",
		StatusAttachment: "top-rule-chip",
		BottomBar:        "left",
		Gutter:           "❯ ",
		PaddingX:         0,
	},
	"pi": {
		ID:        "pi",
		Label:     "Pi",
		BottomBar: "full",
		PaddingX:  1,
	},
	"borderless": {
		ID:        "borderless",
		Label:     "Borderless",
		BottomBar: "full",
		Gutter:    "❯ ",
		PaddingX:  0,
	},
	"rule": {
		ID:               "rule",
		Label:            "Top Rule Dock",
		StatusAttachment: "top-rule-chip",
		BottomBar:        "left",
		BottomBarGap:     true,
		Gutter:           "❯ ",
		PaddingX:         0,
	},
	"field": {
		ID:           "field",
		Label:        "Compact Field",
		BottomBar:    "full",
		BottomBarGap: true,
		Filled:       true,
		SideBorders:  true,
		PaddingX:     1,
	},
	"rail": {
		ID:           "rail",
		Label:        "Accent Rail",
		BottomBar:    "full",
		BottomBarGap: true,
		Filled:       true,
		SideBorders:  true,
		PaddingX:     1,
	},
}

// ComposerShapeSpecFor returns the shape spec for id (defaulting to "band").
func ComposerShapeSpecFor(id string) ComposerShapeSpec {
	if s, ok := composerShapes[strings.ToLower(strings.TrimSpace(id))]; ok {
		return s
	}
	return composerShapes["band"]
}

// ComposerShapeIDs returns all 8 built-in composer shape IDs.
func ComposerShapeIDs() []string {
	return []string{"band", "box", "claude", "pi", "borderless", "rule", "field", "rail"}
}

// RenderComposerShape formats editor content rows according to any of omp's 8
// composer shapes (`band`, `box`, `claude`, `pi`, `borderless`, `rule`, `field`, `rail`).
// upstream: packages/coding-agent/src/ui/styles/composer/shapes.ts & frame.ts
func RenderComposerShape(theme sdk.UITheme, shapeID string, content, popup []string, statusData StatusLineData, width int) []string {
	if width <= 0 {
		return nil
	}
	spec := ComposerShapeSpecFor(shapeID)
	if spec.ID == "band" {
		return formatOmpBandRows(theme, content, popup, width, statusData.ThinkingLevel, statusData.SessionName)
	}
	p := paletteFromTheme(theme)
	syms := activeSymbolsFor(statusData.SymbolPreset)
	tok := ompGutterColorToken(content, statusData.ThinkingLevel)
	borderFn := func(s string) string {
		if noColorActive() {
			return s
		}
		if tok != "bashMode" && tok != "pythonMode" && statusData.SessionName != "" {
			return p.sessionAccentFg(statusData.SessionName, tok, s)
		}
		return p.fg(tok, s)
	}
	accentFn := func(s string) string {
		if noColorActive() {
			return s
		}
		if statusData.SessionName != "" {
			return p.sessionAccentFg(statusData.SessionName, "accent", s)
		}
		return p.fg("accent", s)
	}
	surfaceFn := func(s string) string {
		if noColorActive() {
			return s
		}
		bg := p.bgAnsi("userMessageBg")
		fg := rgbFgAnsi(ompResolvedDarkTextRGB, p.mode)
		if bg == "" {
			return fg + s + "\x1b[39m"
		}
		body := strings.ReplaceAll(s, "\x1b[0m", "\x1b[0m"+bg+fg)
		return bg + fg + body + "\x1b[39m\x1b[49m"
	}

	if len(content) == 0 {
		content = []string{""}
	}
	var out []string

	// Top border / rule
	switch spec.ID {
	case "box":
		leftCap := borderFn(syms.boxTopLeft + strings.Repeat(syms.boxHoriz, spec.PaddingX))
		rightCap := borderFn(strings.Repeat(syms.boxHoriz, spec.PaddingX) + syms.boxTopRight)
		midW := max(0, width-(spec.PaddingX+1)*2)
		statusRow := RenderStatusTop(theme, statusData, "top-border", midW)
		if statusRow == "" {
			out = append(out, clampRow(leftCap+borderFn(strings.Repeat(syms.boxHoriz, midW))+rightCap, width))
		} else {
			sw := tui.VisibleWidth(statusRow)
			if sw > midW {
				statusRow = truncateWidth(statusRow, midW)
				sw = tui.VisibleWidth(statusRow)
			}
			out = append(out, clampRow(leftCap+statusRow+borderFn(strings.Repeat(syms.boxHoriz, max(0, midW-sw)))+rightCap, width))
		}
	case "claude", "rule":
		chip := RenderStatusTop(theme, statusData, "top-rule-chip", max(0, width-2))
		if chip != "" && width > 2 {
			cw := tui.VisibleWidth(chip)
			if cw > width-2 {
				chip = truncateWidth(chip, width-2)
				cw = tui.VisibleWidth(chip)
			}
			out = append(out, clampRow(borderFn(strings.Repeat(syms.boxHoriz, max(0, width-cw-1)))+chip+borderFn(syms.boxHoriz), width))
		} else {
			out = append(out, clampRow(borderFn(strings.Repeat(syms.boxHoriz, width)), width))
		}
	case "pi":
		out = append(out, clampRow(borderFn(strings.Repeat(syms.boxHoriz, width)), width))
	}

	// Body rows
	for i, raw := range content {
		row := styleOmpEditorRow(p, strings.ReplaceAll(raw, "\r", ""))
		isLast := i == len(content)-1
		gutter := ""
		if spec.Gutter != "" {
			if i == 0 {
				gutter = borderFn(spec.Gutter)
			} else {
				gutter = strings.Repeat(" ", tui.VisibleWidth(spec.Gutter))
			}
		}
		switch spec.ID {
		case "box":
			innerW := max(0, width-(spec.PaddingX+1)*2)
			padLen := max(0, innerW-tui.VisibleWidth(row))
			pad := strings.Repeat(" ", padLen)
			if isLast {
				l := borderFn(syms.boxBottomLeft + syms.boxHoriz + strings.Repeat(" ", max(0, spec.PaddingX-1)))
				r := borderFn(strings.Repeat(" ", max(0, spec.PaddingX-1)) + syms.boxHoriz + syms.boxBottomRight)
				out = append(out, clampRow(l+row+pad+r, width))
			} else {
				l := borderFn(syms.boxVert + strings.Repeat(" ", spec.PaddingX))
				r := borderFn(strings.Repeat(" ", spec.PaddingX) + syms.boxVert)
				out = append(out, clampRow(l+row+pad+r, width))
			}
		case "field":
			innerW := max(0, width-2-spec.PaddingX*2)
			padLen := max(0, innerW-tui.VisibleWidth(row))
			inner := strings.Repeat(" ", spec.PaddingX) + row + strings.Repeat(" ", padLen+spec.PaddingX)
			out = append(out, clampRow(accentFn("▐")+surfaceFn(inner)+accentFn("▌"), width))
		case "rail":
			innerW := max(0, width-1-spec.PaddingX*2)
			padLen := max(0, innerW-tui.VisibleWidth(row))
			inner := strings.Repeat(" ", spec.PaddingX) + row + strings.Repeat(" ", padLen+spec.PaddingX)
			out = append(out, clampRow(accentFn("▎")+surfaceFn(inner), width))
		case "pi":
			out = append(out, clampRow(strings.Repeat(" ", spec.PaddingX)+row, width))
		default: // claude, borderless, rule
			out = append(out, clampRow(gutter+row, width))
		}
	}

	// Bottom rule
	if spec.ID == "claude" || spec.ID == "pi" {
		out = append(out, clampRow(borderFn(strings.Repeat(syms.boxHoriz, width)), width))
	}

	// Optional bottom status bar
	if spec.BottomBar == "full" || spec.BottomBar == "left" {
		if spec.BottomBarGap {
			out = append(out, "")
		}
		if barRows := RenderStatusLine(theme, statusData, width); len(barRows) > 0 {
			out = append(out, barRows...)
		}
	}

	// Autocomplete popup rows flush-left
	for _, line := range popup {
		out = append(out, clampRow(strings.ReplaceAll(line, "\r", ""), width))
	}
	return out
}
