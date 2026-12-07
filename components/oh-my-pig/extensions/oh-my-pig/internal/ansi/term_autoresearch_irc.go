package ansi

import (
	"fmt"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/kit"
)

// ═══════════════════════════════════════════════════════════════════════════
// Autoresearch tool cards (`init_experiment`, `run_experiment`,
// `log_experiment`, `update_notes`), IRC message card (`irc:incoming` /
// `omp.irc`), and terminal padding helper.
//
// upstream:
//   packages/coding-agent/src/ui/tools/autoresearch.tsx
//   packages/coding-agent/src/ui/styles/tools/autoresearch.ts
//   packages/coding-agent/src/ui/tools/irc.tsx
//   packages/coding-agent/src/ui/styles/tools/irc.ts
//   packages/coding-agent/src/ui/styles/terminal-padding.ts
// ═══════════════════════════════════════════════════════════════════════════

func init() {
	registerTerminal("init_experiment", Builder{Call: termInitExperimentCall, Result: termInitExperimentResult})
	registerTerminal("update_notes", Builder{Call: termUpdateNotesCall, Result: termUpdateNotesResult})
	registerTerminal("log_experiment", Builder{Call: termLogExperimentCall, Result: termLogExperimentResult})
	registerTerminal("run_experiment", Builder{Call: termRunExperimentCall, Result: termRunExperimentResult})
}

func termInitExperimentCall(ctx sdk.Context, args map[string]any, _ sdk.ToolRenderContext, width int) (kit.Node, error) {
	p := newPalette(ctx)
	name := previewLine(strField(args, "name", "goal"), 100)
	head := p.fg("toolTitle", "init_experiment")
	if name != "" {
		head += " " + p.fg("accent", name)
	}
	return termLinesNode(clampRows([]string{" " + head}, width), width), nil
}

func termInitExperimentResult(ctx sdk.Context, res sdk.ToolRenderResult, _ sdk.ToolRenderResultOptions, rc sdk.ToolRenderContext, width int) (kit.Node, error) {
	p := newPalette(ctx)
	name := previewLine(strField(rc.Args, "name", "goal"), 100)
	tone := "success"
	icon := unicodeSymbols.statusSuccess
	if rc.IsError {
		tone = "error"
		icon = unicodeSymbols.statusError
	}
	head := " " + p.fg(tone, icon) + " " + p.fg("toolTitle", "init_experiment")
	if name != "" {
		head += " " + p.fg("accent", name)
	}
	rows := []string{head}
	for _, l := range sanitizeDisplayLines(resultText(res)) {
		if strings.TrimSpace(l) != "" {
			rows = append(rows, "   "+p.fg("muted", l))
		}
	}
	return termLinesNode(clampRows(rows, width), width), nil
}

func termUpdateNotesCall(ctx sdk.Context, args map[string]any, _ sdk.ToolRenderContext, width int) (kit.Node, error) {
	p := newPalette(ctx)
	subj := previewLine(strField(args, "append_idea", "body"), 100)
	head := " " + p.fg("toolTitle", "update_notes")
	if subj != "" {
		head += " " + p.fg("muted", subj)
	}
	return termLinesNode(clampRows([]string{head}, width), width), nil
}

func termUpdateNotesResult(ctx sdk.Context, res sdk.ToolRenderResult, _ sdk.ToolRenderResultOptions, rc sdk.ToolRenderContext, width int) (kit.Node, error) {
	p := newPalette(ctx)
	subj := previewLine(strField(rc.Args, "append_idea", "body"), 100)
	tone := "success"
	icon := unicodeSymbols.statusSuccess
	if rc.IsError {
		tone = "error"
		icon = unicodeSymbols.statusError
	}
	head := " " + p.fg(tone, icon) + " " + p.fg("toolTitle", "update_notes")
	if subj != "" {
		head += " " + p.fg("muted", subj)
	}
	rows := []string{head}
	for _, l := range sanitizeDisplayLines(resultText(res)) {
		if strings.TrimSpace(l) != "" {
			rows = append(rows, "   "+p.fg("muted", l))
		}
	}
	return termLinesNode(clampRows(rows, width), width), nil
}

func autoresearchStatusTone(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "keep", "pass", "passed":
		return "success"
	case "discard", "timeout":
		return "warning"
	case "crash", "fail", "failed", "checks_failed":
		return "error"
	default:
		return "muted"
	}
}

func termLogExperimentCall(ctx sdk.Context, args map[string]any, _ sdk.ToolRenderContext, width int) (kit.Node, error) {
	p := newPalette(ctx)
	status := strings.ToLower(strField(args, "status"))
	desc := previewLine(strField(args, "description", "summary"), 100)
	head := " " + p.fg("toolTitle", "log_experiment")
	if status != "" {
		head += " " + p.fg(autoresearchStatusTone(status), strings.ToUpper(status))
	}
	if desc != "" {
		head += " " + p.fg("muted", desc)
	}
	return termLinesNode(clampRows([]string{head}, width), width), nil
}

func termLogExperimentResult(ctx sdk.Context, res sdk.ToolRenderResult, _ sdk.ToolRenderResultOptions, rc sdk.ToolRenderContext, width int) (kit.Node, error) {
	p := newPalette(ctx)
	details := asMap(res.Details)
	status := strField(details, "status")
	if status == "" {
		status = strField(rc.Args, "status")
	}
	if status == "" {
		status = "logged"
	}
	tone := autoresearchStatusTone(status)
	desc := previewLine(strField(details, "description"), 100)
	if desc == "" {
		desc = previewLine(strField(rc.Args, "description", "summary"), 100)
	}
	head := " " + p.bold(p.fg(tone, strings.ToUpper(status)))
	if desc != "" {
		head += " " + p.fg("muted", desc)
	}
	rows := []string{head}
	var facts []string
	if metric := strField(details, "metric"); metric != "" {
		facts = append(facts, p.fg("accent", metric))
	} else if mv, ok := floatField(rc.Args, "metric"); ok {
		facts = append(facts, p.fg("accent", fmt.Sprintf("metric=%.4g", mv)))
	}
	if base := strField(details, "baseline"); base != "" {
		facts = append(facts, p.fg("dim", "baseline "+base))
	}
	if conf := strField(details, "confidence"); conf != "" {
		facts = append(facts, p.fg("dim", "conf "+conf))
	}
	if len(facts) > 0 {
		rows = append(rows, "   "+strings.Join(facts, p.fg("dim", " · ")))
	}
	if devs := stringSliceField(details, "deviations"); len(devs) > 0 {
		rows = append(rows, "   "+p.fg("warning", "deviations: "+strings.Join(devs, ", ")))
	}
	if len(rows) == 1 {
		for _, l := range sanitizeDisplayLines(resultText(res)) {
			if strings.TrimSpace(l) != "" {
				rows = append(rows, "   "+p.fg("muted", l))
				if len(rows) >= 4 {
					break
				}
			}
		}
	}
	return termLinesNode(clampRows(rows, width), width), nil
}

func termRunExperimentCall(ctx sdk.Context, args map[string]any, _ sdk.ToolRenderContext, width int) (kit.Node, error) {
	p := newPalette(ctx)
	cmd := previewLine(strField(args, "command", "cmd"), 100)
	head := " " + p.fg("toolTitle", "run_experiment")
	if cmd != "" {
		head += " " + p.fg("muted", cmd)
	}
	return termLinesNode(clampRows([]string{head}, width), width), nil
}

func termRunExperimentResult(ctx sdk.Context, res sdk.ToolRenderResult, opts sdk.ToolRenderResultOptions, rc sdk.ToolRenderContext, width int) (kit.Node, error) {
	p := newPalette(ctx)
	details := asMap(res.Details)
	cmd := previewLine(strField(rc.Args, "command", "cmd"), 100)
	if opts.IsPartial {
		elapsed := strField(details, "elapsed")
		if elapsed == "" {
			elapsed = "…"
		}
		rows := []string{" " + p.fg("warning", ompActivitySpinnerFrames[0]+" Running "+elapsed+"…")}
		outLines := sanitizeDisplayLines(resultText(res))
		if len(outLines) > 6 {
			outLines = outLines[len(outLines)-6:]
		}
		for _, l := range outLines {
			rows = append(rows, "   "+p.fg("dim", l))
		}
		return termLinesNode(clampRows(rows, width), width), nil
	}
	status := strField(details, "status")
	if status == "" {
		if rc.IsError {
			status = "FAIL"
		} else {
			status = "PASS"
		}
	}
	tone := autoresearchStatusTone(status)
	var facts []string
	if code, ok := intField(details, "exitCode"); ok {
		facts = append(facts, fmt.Sprintf("exit %d", code))
	}
	if dur, ok := floatField(details, "durationSec"); ok && dur > 0 {
		facts = append(facts, fmt.Sprintf("%.1fs", dur))
	}
	if metric := strField(details, "primaryMetric"); metric != "" {
		facts = append(facts, p.fg("accent", metric))
	}
	head := " " + p.bold(p.fg(tone, strings.ToUpper(status)))
	if cmd != "" {
		head += " " + p.fg("muted", cmd)
	}
	if len(facts) > 0 {
		head += " " + p.fg("dim", strings.Join(facts, " · "))
	}
	rows := []string{head}
	tail := sanitizeDisplayLines(strField(details, "tailOutput"))
	if len(tail) == 0 {
		tail = sanitizeDisplayLines(resultText(res))
	}
	limit := 5
	if opts.Expanded {
		limit = 20
	}
	if len(tail) > limit {
		tail = tail[len(tail)-limit:]
	}
	for _, l := range tail {
		rows = append(rows, "   "+p.fg("dim", l))
	}
	if opts.Expanded {
		if fullPath := strField(details, "fullOutputPath", "outputPath"); fullPath != "" {
			rows = append(rows, "   "+p.fg("warning", "Full output: "+shortenPath(fullPath)))
		}
	}
	return termLinesNode(clampRows(rows, width), width), nil
}

// RenderIRCCard draws omp's IRC / workpool message card (`omp.irc` / `irc:incoming`).
// upstream: packages/coding-agent/src/ui/tools/irc.tsx & styles/tools/irc.ts:53
func RenderIRCCard(theme sdk.UITheme, kind, sender, target, body, age string, meta []string, expanded bool, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	dir := "→"
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "incoming":
		dir = "←"
	case "autoreply":
		dir = "↩"
	case "relay":
		dir = "⇄"
	}
	header := p.fg("accent", unicodeSymbols.iconAgents) + " " + p.fg("accent", sanitizeDisplayText(sender))
	if target != "" {
		header += " " + p.fg("dim", dir) + " " + p.fg("accent", sanitizeDisplayText(target))
	}
	var tailMeta []string
	for _, m := range meta {
		if trimmed := flattenLine(m); trimmed != "" {
			tailMeta = append(tailMeta, trimmed)
		}
	}
	if a := flattenLine(age); a != "" {
		tailMeta = append(tailMeta, a)
	}
	if len(tailMeta) > 0 {
		header += "  " + p.fg("dim", strings.Join(tailMeta, " · "))
	}
	rows := []string{" " + header}
	bodyLines := sanitizeDisplayLines(body)
	if len(bodyLines) == 0 {
		return clampRows(rows, width)
	}
	rail := "  " + p.fg("dim", "│ ")
	const collapsedCap = 3
	if !expanded {
		shown := bodyLines
		hidden := 0
		if len(shown) > collapsedCap {
			hidden = len(shown) - collapsedCap
			shown = shown[:collapsedCap]
		}
		for _, l := range shown {
			rows = append(rows, rail+p.fg("toolOutput", truncateWidth(l, min(100, max(1, width-5)))))
		}
		if hidden > 0 {
			rows = append(rows, rail+p.fg("dim", fmt.Sprintf("… +%d more lines ", hidden)+p.formatExpandHint(false, true)))
		}
	} else {
		innerW := max(1, width-5)
		for _, l := range bodyLines {
			for _, wl := range wrapAnsi(p.fg("toolOutput", l), innerW) {
				rows = append(rows, rail+wl)
			}
		}
	}
	return clampRows(rows, width)
}
