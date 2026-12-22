package modes

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// upstream:
//   - packages/ai/src/utils/tool-call-loop-guard.ts:1-253
//   - packages/coding-agent/src/session/settings-tool-call-loop-guard.ts:1-62
//   - packages/coding-agent/src/session/tool-call-loop-redirect.ts:1-43

const (
	toolCallLoopRedirectType    = "tool-call-loop-redirect"
	toolCallLoopDefaultThresh   = 3
	toolCallLoopResultSummary   = 200
	toolCallLoopArgumentSummary = 400
)

var (
	loopGuardPathArgKeyRe     = regexp.MustCompile(`(?i)(?:^|[_-])(?:paths?|files?|filepaths?|filenames?|dirs?|directories?|cwd|urls?|uris?)(?:[_-]|$)`)
	loopGuardProgressArgKeyRe = regexp.MustCompile(`(?i)(?:^|[_-])(?:skip|offset|limit|page(?:num|index|size)?|cursor|since|before|after|start|from|first|take)(?:[_-]|$)`)
	loopGuardPathLikeTokenRe  = regexp.MustCompile(`[/\\]|\.[A-Za-z0-9_-]{1,8}$`)
	loopGuardDigitsRe         = regexp.MustCompile(`\d+`)
	loopGuardCamelSplitRe     = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	loopGuardWhitespaceRe     = regexp.MustCompile(`\s+`)
)

// RepeatedToolCallDetection describes a cross-turn tool-call loop detection.
type RepeatedToolCallDetection struct {
	Kind             string // "repeated_tool_call" | "unresolved_tool_call"
	ToolName         string
	Count            int
	ResultSummary    string
	ArgumentsSummary string
}

// ToolCallLoopGuard detects consecutive identical tool calls across turns while
// honoring `model.toolCallLoopGuard.enabled`, `model.toolCallLoopGuard.threshold`,
// and `model.toolCallLoopGuard.exemptTools`.
type ToolCallLoopGuard struct {
	threshold          int
	exemptTools        map[string]bool
	settingsKey        string
	lastHash           string
	count              int
	lastNormalizedHash string
	lastAssistantText  string
	// noopPollCount counts consecutive turns made only of exempt polls their tool
	// flagged `noop` (a wait with nothing to wait for).
	noopPollCount int
}

// NewToolCallLoopGuard creates a loop guard with threshold and exempt tool names.
func NewToolCallLoopGuard(threshold int, exemptTools []string) *ToolCallLoopGuard {
	if threshold < 1 {
		threshold = 1
	}
	exempt := make(map[string]bool, len(exemptTools))
	for _, t := range exemptTools {
		if trimmed := strings.TrimSpace(t); trimmed != "" {
			exempt[trimmed] = true
		}
	}
	return &ToolCallLoopGuard{
		threshold:   threshold,
		exemptTools: exempt,
	}
}

// Reset clears consecutive repetition state.
func (g *ToolCallLoopGuard) Reset() {
	if g == nil {
		return
	}
	g.lastHash = ""
	g.count = 0
	g.lastNormalizedHash = ""
	g.lastAssistantText = ""
	g.noopPollCount = 0
}

type loopGuardToolCall struct {
	ID        string
	Name      string
	Arguments any
}

// RecordTurn records one completed assistant turn + its toolResults and returns
// a detection once consecutive identical non-exempt calls reach threshold.
func (g *ToolCallLoopGuard) RecordTurn(msg map[string]any, rawResults []any) *RepeatedToolCallDetection {
	if g == nil || msg == nil {
		return nil
	}
	if role, _ := msg["role"].(string); role != "" && role != "assistant" {
		return nil
	}
	calls := extractLoopGuardToolCalls(msg)
	if len(calls) == 0 {
		g.Reset()
		return nil
	}

	resultByID := indexLoopGuardToolResults(rawResults)

	// An exempt poll its tool flagged `noop` is transparent to the repetition
	// streak below (alternating one with a repeated call hides neither loop), but
	// a run of them is its own loop, reported once the streak reaches the
	// threshold.
	// upstream: packages/ai/src/utils/tool-call-loop-guard.ts (v19.8.8) recordTurn
	emptyPoll := true
	for _, tc := range calls {
		res := resultByID[tc.ID]
		noop := false
		if res != nil {
			noop = loopGuardResultFlag(res, "noop")
		}
		if !g.exemptTools[tc.Name] || !noop {
			emptyPoll = false
			break
		}
	}
	if emptyPoll {
		g.noopPollCount++
		if g.noopPollCount < g.threshold {
			return nil
		}
		report := calls[0]
		argsBytes, _ := json.Marshal(canonicalizeLoopGuardValue(report.Arguments))
		return &RepeatedToolCallDetection{
			Kind:             "repeated_tool_call",
			ToolName:         report.Name,
			Count:            g.noopPollCount,
			ResultSummary:    summarizeLoopGuardToolResult(resultByID[report.ID]),
			ArgumentsSummary: summarizeLoopGuardText(string(argsBytes), toolCallLoopArgumentSummary),
		}
	}
	g.noopPollCount = 0

	allExempt := true
	for _, tc := range calls {
		if !g.isExemptCall(tc, resultByID[tc.ID]) {
			allExempt = false
			break
		}
	}
	if allExempt {
		allUseless := true
		for _, tc := range calls {
			res := resultByID[tc.ID]
			if res == nil {
				allUseless = false
				break
			}
			if !loopGuardResultFlag(res, "useless") {
				allUseless = false
				break
			}
		}
		if !allUseless {
			g.Reset()
		}
		return nil
	}

	canonicalCalls := make([]string, 0, len(calls))
	normalizedCalls := make([]string, 0, len(calls))
	for _, tc := range calls {
		cb, _ := json.Marshal([]any{tc.Name, canonicalizeLoopGuardValue(tc.Arguments)})
		canonicalCalls = append(canonicalCalls, string(cb))
		nb, _ := json.Marshal([]any{tc.Name, normalizeLoopGuardValue(tc.Arguments, "")})
		normalizedCalls = append(normalizedCalls, string(nb))
	}
	sort.Strings(canonicalCalls)
	sort.Strings(normalizedCalls)
	turnHashBytes, _ := json.Marshal(canonicalCalls)
	normHashBytes, _ := json.Marshal(normalizedCalls)
	turnHash := string(turnHashBytes)
	normHash := string(normHashBytes)
	asstText := normalizeLoopGuardAssistantText(msg)

	normalizedRepeat := asstText != "" && normHash == g.lastNormalizedHash && asstText == g.lastAssistantText
	if turnHash == g.lastHash || normalizedRepeat {
		g.count++
	} else {
		g.count = 1
	}
	g.lastHash = turnHash
	if asstText != "" {
		g.lastNormalizedHash = normHash
		g.lastAssistantText = asstText
	} else {
		g.lastNormalizedHash = ""
		g.lastAssistantText = ""
	}

	if g.count < g.threshold {
		return nil
	}
	report := calls[0]
	for _, tc := range calls {
		if !g.isExemptCall(tc, resultByID[tc.ID]) {
			report = tc
			break
		}
	}
	argsBytes, _ := json.Marshal(canonicalizeLoopGuardValue(report.Arguments))
	return &RepeatedToolCallDetection{
		Kind:             "repeated_tool_call",
		ToolName:         report.Name,
		Count:            g.count,
		ResultSummary:    summarizeLoopGuardToolResult(resultByID[report.ID]),
		ArgumentsSummary: summarizeLoopGuardText(string(argsBytes), toolCallLoopArgumentSummary),
	}
}

func (g *ToolCallLoopGuard) isExemptCall(tc loopGuardToolCall, res map[string]any) bool {
	if !g.exemptTools[tc.Name] {
		return false
	}
	if res != nil {
		if loopGuardResultFlag(res, "noop") {
			return false
		}
	}
	return true
}

// RenderToolCallLoopRedirect renders omp's `<system-interrupt reason="tool_call_loop_detected">`
// steering message (upstream: session/tool-call-loop-redirect.ts:24-33).
func RenderToolCallLoopRedirect(d RepeatedToolCallDetection) string {
	resSummary := d.ResultSummary
	if resSummary == "" {
		resSummary = "(no text result)"
	}
	if d.Kind == "unresolved_tool_call" {
		return fmt.Sprintf(
			"<system-interrupt reason=\"tool_call_loop_detected\">\nYour last %d turns called only tools that do not exist. Latest: `%s` with\n`%s`\n\nLast result (truncated): `%s`\n\nNEVER call a tool name that is not in your tool definitions. Call one of your defined tools by its exact name, or summarize findings and yield if complete.\n</system-interrupt>",
			d.Count, d.ToolName, d.ArgumentsSummary, resSummary,
		)
	}
	return fmt.Sprintf(
		"<system-interrupt reason=\"tool_call_loop_detected\">\nThe `%s` call pattern repeated for %d consecutive turns:\n`%s`\n\nLast result (truncated): `%s`\n\nNEVER repeat the `%s` call pattern this turn. Change the operation or choose a different tool. Summarize findings and yield if complete.\n</system-interrupt>",
		d.ToolName, d.Count, d.ArgumentsSummary, resSummary, d.ToolName,
	)
}

func readToolCallLoopGuardSettings(ctx sdk.Context) (enabled bool, threshold int, exempt []string) {
	enabled = readModeSettingBool(ctx, "model.toolCallLoopGuard.enabled", true)
	threshold = toolCallLoopDefaultThresh
	if Setting != nil {
		switch v := Setting(ctx, "model.toolCallLoopGuard.threshold").(type) {
		case int:
			if v >= 1 {
				threshold = v
			}
		case int64:
			if v >= 1 {
				threshold = int(v)
			}
		case float64:
			if int(v) >= 1 {
				threshold = int(v)
			}
		}
	}
	exempt = []string{"wait", "vibe_wait"}
	if Setting != nil {
		if raw := Setting(ctx, "model.toolCallLoopGuard.exemptTools"); raw != nil {
			var parsed []string
			switch list := raw.(type) {
			case []string:
				for _, s := range list {
					if trimmed := strings.TrimSpace(s); trimmed != "" {
						parsed = append(parsed, trimmed)
					}
				}
			case []any:
				for _, item := range list {
					if s, ok := item.(string); ok {
						if trimmed := strings.TrimSpace(s); trimmed != "" {
							parsed = append(parsed, trimmed)
						}
					}
				}
			}
			exempt = parsed
		}
	}
	return enabled, threshold, exempt
}

func (m *manager) checkToolCallLoopGuard(ctx sdk.Context, sid string, data map[string]any) {
	enabled, threshold, exempt := readToolCallLoopGuardSettings(ctx)
	m.mu.Lock()
	st := m.stateLocked(sid)
	if !enabled {
		if st.toolCallLoopGuard != nil {
			st.toolCallLoopGuard.Reset()
		}
		m.mu.Unlock()
		return
	}
	exBytes, _ := json.Marshal(exempt)
	key := fmt.Sprintf("%d:%s", threshold, string(exBytes))
	if st.toolCallLoopGuard == nil || st.toolCallLoopGuard.settingsKey != key {
		g := NewToolCallLoopGuard(threshold, exempt)
		g.settingsKey = key
		st.toolCallLoopGuard = g
	}
	g := st.toolCallLoopGuard
	rawMsg, _ := data["message"].(map[string]any)
	rawResults, _ := data["toolResults"].([]any)
	det := g.RecordTurn(rawMsg, rawResults)
	m.mu.Unlock()

	if det != nil {
		var zero sdk.Context
		if ctx != zero {
			_ = ctx.SendMessage(toolCallLoopRedirectType, RenderToolCallLoopRedirect(*det), false, sdk.SendMessageOptions{
				DeliverAs:   "steer",
				TriggerTurn: sdk.Bool(false),
			})
		}
	}
}

func extractLoopGuardToolCalls(msg map[string]any) []loopGuardToolCall {
	rawContent, ok := msg["content"].([]any)
	if !ok {
		return nil
	}
	var out []loopGuardToolCall
	for _, raw := range rawContent {
		blk, ok := raw.(map[string]any)
		if !ok || blk == nil {
			continue
		}
		bt, _ := blk["type"].(string)
		if bt != "toolCall" && bt != "tool_call" && bt != "tool_use" {
			continue
		}
		id, _ := blk["id"].(string)
		name, _ := blk["name"].(string)
		if name == "" {
			continue
		}
		args := blk["arguments"]
		if args == nil {
			args = blk["input"]
		}
		out = append(out, loopGuardToolCall{ID: id, Name: name, Arguments: args})
	}
	return out
}

// loopGuardResultFlag reads a boolean a tool set on its result. omp tools set
// `useless` and `noop` on the result itself; the PiG SDK gives a tool no such
// field, so the port's tools carry them in the result's details, and both
// places are read.
func loopGuardResultFlag(res map[string]any, name string) bool {
	if res == nil {
		return false
	}
	if v, _ := res[name].(bool); v {
		return true
	}
	if details, ok := res["details"].(map[string]any); ok {
		v, _ := details[name].(bool)
		return v
	}
	return false
}

func indexLoopGuardToolResults(rawResults []any) map[string]map[string]any {
	out := make(map[string]map[string]any, len(rawResults))
	for _, item := range rawResults {
		m, ok := item.(map[string]any)
		if !ok || m == nil {
			continue
		}
		id, _ := m["toolCallId"].(string)
		if id == "" {
			id, _ = m["tool_call_id"].(string)
		}
		if id != "" {
			out[id] = m
		}
	}
	return out
}

func canonicalizeLoopGuardValue(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = canonicalizeLoopGuardValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if k == "i" || k == "__intent" {
				continue
			}
			out[k] = canonicalizeLoopGuardValue(val)
		}
		return out
	default:
		return v
	}
}

func normalizeLoopGuardValue(v any, key string) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = normalizeLoopGuardValue(item, key)
		}
		return out
	case string:
		if isVerbatimLoopGuardKey(key) {
			return []any{"string", x}
		}
		return []any{"string", normalizeLoopGuardStringDigits(x)}
	case float64, int, int64:
		if isVerbatimLoopGuardKey(key) {
			return x
		}
		return []any{"number"}
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if k == "i" || k == "__intent" {
				continue
			}
			out[k] = normalizeLoopGuardValue(val, k)
		}
		return out
	default:
		return v
	}
}

func isVerbatimLoopGuardKey(key string) bool {
	if key == "" {
		return false
	}
	snake := loopGuardCamelSplitRe.ReplaceAllString(key, "${1}_${2}")
	return loopGuardPathArgKeyRe.MatchString(snake) || loopGuardProgressArgKeyRe.MatchString(snake)
}

func normalizeLoopGuardStringDigits(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return s
	}
	for i, part := range fields {
		if !loopGuardPathLikeTokenRe.MatchString(part) {
			fields[i] = loopGuardDigitsRe.ReplaceAllString(part, "<n>")
		}
	}
	return strings.Join(fields, " ")
}

func normalizeLoopGuardAssistantText(msg map[string]any) string {
	return strings.TrimSpace(loopGuardWhitespaceRe.ReplaceAllString(extractMessageText(msg), " "))
}

func summarizeLoopGuardText(text string, limit int) string {
	s := strings.TrimSpace(loopGuardWhitespaceRe.ReplaceAllString(text, " "))
	runes := []rune(s)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return s
}

func summarizeLoopGuardToolResult(res map[string]any) string {
	if res == nil {
		return ""
	}
	return summarizeLoopGuardText(extractMessageText(res), toolCallLoopResultSummary)
}
