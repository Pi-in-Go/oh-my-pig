package ansi

import (
	"encoding/json"
	"fmt"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/kit"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// ═══════════════════════════════════════════════════════════════════════════
// MCP tool renderer (`mcp__<server>__<tool>`) + fallback default renderer
//
// upstream:
//   packages/coding-agent/src/ui/tools/mcp.tsx
//   packages/coding-agent/src/ui/styles/tools/mcp.ts
//   packages/coding-agent/src/ui/styles/tools/agent-common.ts (`rnn` padded bg card)
// ═══════════════════════════════════════════════════════════════════════════

const (
	mcpCollapsedLines = 4
	mcpExpandedLines  = 12
)

// isMCPToolName reports whether toolName uses omp's `mcp__<server>__<tool>` convention.
func isMCPToolName(toolName string) bool {
	return strings.HasPrefix(toolName, "mcp__")
}

// formatMCPToolTitle formats `mcp__<server>__<tool>` -> `<server>/<tool>`
// (or details.serverName / details.mcpToolName when present).
// upstream: packages/coding-agent/src/ui/tools/mcp.tsx:67
func formatMCPToolTitle(toolName string, details map[string]any) string {
	if details != nil {
		srv := strField(details, "serverName")
		tn := strField(details, "mcpToolName")
		if srv != "" && tn != "" {
			return srv + "/" + tn
		}
	}
	if strings.HasPrefix(toolName, "mcp__") {
		rest := strings.TrimPrefix(toolName, "mcp__")
		if idx := strings.Index(rest, "__"); idx > 0 && idx+2 < len(rest) {
			return rest[:idx] + "/" + rest[idx+2:]
		}
		if rest != "" {
			return rest
		}
	}
	return "MCP"
}

// wrapPaddedBgCard wraps rows in omp's 1-col-padded full-width bg-filled
// borderless card (`rnn` in packages/coding-agent/src/ui/styles/tools/agent-common.ts:25).
func (p palette) wrapPaddedBgCard(rows []string, state string, width int) []string {
	if width <= 0 || len(rows) == 0 {
		return rows
	}
	bgTok := ""
	switch state {
	case "pending":
		bgTok = "toolPendingBg"
	case "error":
		bgTok = "toolErrorBg"
	case "success":
		bgTok = "toolSuccessBg"
	}
	bgAnsi := ""
	if bgTok != "" {
		bgAnsi = p.bgAnsi(bgTok)
	}
	if bgAnsi == "" {
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, clampRow(" "+r, width))
		}
		return out
	}
	blank := bgAnsi + strings.Repeat(" ", width) + "\x1b[49m"
	out := make([]string, 0, len(rows)+2)
	out = append(out, blank)
	for _, r := range rows {
		padded := " " + r
		vis := tui.VisibleWidth(padded)
		if vis > width {
			padded = truncateWidth(padded, width)
			vis = tui.VisibleWidth(padded)
		}
		trail := max(0, width-vis)
		// Re-inject bgAnsi after any inner reset so background tint stays contiguous.
		body := strings.ReplaceAll(padded, "\x1b[0m", "\x1b[0m"+bgAnsi)
		body = strings.ReplaceAll(body, "\x1b[49m", bgAnsi)
		out = append(out, bgAnsi+body+strings.Repeat(" ", trail)+"\x1b[49m")
	}
	out = append(out, blank)
	return out
}

func termMCPBuilder(toolName string) Builder {
	return Builder{
		Call: func(ctx sdk.Context, args map[string]any, _ sdk.ToolRenderContext, width int) (kit.Node, error) {
			return newPalette(ctx).renderMCPCard(toolName, args, nil, false, false, false, width), nil
		},
		Result: func(ctx sdk.Context, res sdk.ToolRenderResult, opts sdk.ToolRenderResultOptions, rc sdk.ToolRenderContext, width int) (kit.Node, error) {
			return newPalette(ctx).renderMCPCard(toolName, rc.Args, &res, rc.IsError, opts.Expanded, opts.IsPartial, width), nil
		},
	}
}

// renderMCPCard ports packages/coding-agent/src/ui/styles/tools/mcp.ts `os`.
func (p palette) renderMCPCard(toolName string, args map[string]any, res *sdk.ToolRenderResult, isErr, expanded, isPartial bool, width int) kit.Node {
	if width <= 0 {
		return termLinesNode(nil, width)
	}
	innerW := max(1, width-2)
	var details map[string]any
	if res != nil {
		details = asMap(res.Details)
	}
	title := formatMCPToolTitle(toolName, details)
	styledTitle := p.fg("accent", sanitizeDisplayText(title))

	// Call-only state
	if res == nil {
		rows := []string{p.fg("muted", unicodeSymbols.statusPending) + " " + styledTitle}
		if len(args) > 0 {
			inlineBudget := max(20, innerW-4)
			if preview := formatArgsInline(args, inlineBudget); preview != "" {
				rows = append(rows, " "+p.fg("dim", unicodeSymbols.treeLast)+" "+p.fg("dim", preview))
			}
		}
		return termLinesNode(p.wrapPaddedBgCard(rows, "pending", width), width)
	}

	// Result state
	var glyph string
	bgState := "success"
	switch {
	case isPartial:
		glyph = p.fg("accent", ompActivitySpinnerFrames[0])
		bgState = "pending"
	case isBenignSkip(details, isPartial):
		glyph = p.fg("muted", unicodeSymbols.statusPending)
		bgState = "info"
	case isErr:
		glyph = p.fg("error", unicodeSymbols.statusError)
		bgState = "error"
	default:
		glyph = p.fg("accent", unicodeSymbols.toolMcp)
	}

	rows := []string{glyph + " " + styledTitle}
	if !expanded && len(args) > 0 {
		inlineBudget := max(20, innerW-4)
		if preview := formatArgsInline(args, inlineBudget); preview != "" {
			rows = append(rows, " "+p.fg("dim", unicodeSymbols.treeLast)+" "+p.fg("dim", preview))
		}
	}
	if expanded && len(args) > 0 {
		rows = append(rows, p.fg("dim", "Args"))
		treeLines, trunc := p.renderJSONTree(args, true, map[string]bool{"i": true, "__partialJson": true})
		for _, tl := range treeLines {
			rows = append(rows, truncateWidth(tl, innerW))
		}
		if trunc {
			rows = append(rows, p.fg("dim", "…"))
		}
		rows = append(rows, "")
	}

	outText := strings.TrimRight(resultText(*res), " \t\r\n")
	var hint string
	switch {
	case isErr:
		errMsg := outText
		if errMsg == "" {
			errMsg = "Unknown error"
		}
		lines := sanitizeDisplayLines(errMsg)
		limit := mcpCollapsedLines
		if expanded {
			limit = mcpExpandedLines
		}
		more := max(0, len(lines)-limit)
		for _, l := range lines[:len(lines)-more] {
			rows = append(rows, p.fg("error", l))
		}
		if more > 0 {
			if expanded {
				hint = p.fg("dim", fmt.Sprintf("… %d more lines", more))
			} else {
				hint = p.formatExpandHint(true, true)
			}
		} else if !expanded {
			hint = p.formatExpandHint(false, true)
		}
	case strings.TrimSpace(outText) == "":
		rows = append(rows, p.fg("dim", "(no output)"))
	default:
		renderedJSON := false
		if parsed, ok := tryParseTreeSafeJSON(outText); ok {
			treeLines, _ := p.renderJSONTree(parsed, expanded, nil)
			if len(treeLines) > 0 {
				for _, tl := range treeLines {
					rows = append(rows, truncateWidth(tl, innerW))
				}
				if !expanded {
					hint = p.formatExpandHint(false, true)
				}
				renderedJSON = true
			}
		}
		if !renderedJSON {
			lines := sanitizeDisplayLines(outText)
			limit := mcpCollapsedLines
			if expanded {
				limit = mcpExpandedLines
			}
			more := max(0, len(lines)-limit)
			for _, l := range lines[:len(lines)-more] {
				rows = append(rows, p.fg("muted", l))
			}
			if more > 0 {
				if expanded {
					hint = p.fg("dim", fmt.Sprintf("… %d more lines", more))
				} else {
					hint = p.formatExpandHint(true, true)
				}
			} else if !expanded {
				hint = p.formatExpandHint(false, true)
			}
		}
	}
	if hint != "" {
		rows = append(rows, hint)
	}

	var wrapped []string
	for _, r := range rows {
		if r == "" {
			wrapped = append(wrapped, "")
			continue
		}
		wrapped = append(wrapped, wrapAnsi(r, innerW)...)
	}
	return termLinesNode(p.wrapPaddedBgCard(wrapped, bgState, width), width)
}

func nativeMCPBuilder(toolName string) Builder {
	return Builder{
		Call: func(_ sdk.Context, args map[string]any, _ sdk.ToolRenderContext, _ int) (kit.Node, error) {
			sc := newNVScope()
			title := formatMCPToolTitle(toolName, nil)
			children := []kit.Node{sc.text(sc.claim("omp.head.title"), title)}
			if summary := nvFormatArgsInline(args, 160); summary != "" {
				children = append(children, sc.text(sc.claim("omp.tool.args"), summary))
			}
			return sc.container(sc.claim("omp.tool.mcp.call"), children...), nil
		},
		Result: func(_ sdk.Context, res sdk.ToolRenderResult, _ sdk.ToolRenderResultOptions, rc sdk.ToolRenderContext, _ int) (kit.Node, error) {
			sc := newNVScope()
			details := nvToMap(res.Details)
			title := formatMCPToolTitle(toolName, details)
			children := []kit.Node{sc.text(sc.claim("omp.head.title"), title)}
			output := strings.TrimRight(nvResultText(res), " \t\n")
			switch {
			case rc.IsError:
				msg := output
				if msg == "" {
					msg = "Unknown error"
				}
				children = append(children,
					sc.text(sc.claim("omp.head.tone"), "error"),
					nvErrorNode(sc, sc.claim("omp.tool.error"), msg),
				)
			case strings.TrimSpace(output) == "":
				children = append(children, sc.text(sc.claim("omp.tool.notice"), "(no output)"))
			default:
				trimmed := strings.TrimSpace(output)
				var parsed any
				if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Unmarshal([]byte(trimmed), &parsed) == nil {
					children = append(children, sc.lines(sc.claim("omp.tool.output"), nvPrettyJSON(parsed)))
				} else {
					children = append(children, sc.lines(sc.claim("omp.tool.output"), nvSanitizeLines(output)))
				}
			}
			return sc.container(sc.claim("omp.tool.mcp"), children...), nil
		},
	}
}
