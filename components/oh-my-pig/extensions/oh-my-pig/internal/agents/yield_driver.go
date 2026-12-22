package agents

import (
	"fmt"
	"strings"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/jobs"
)

// upstream: packages/coding-agent/src/task/yield-driver.ts (#22397, #22457, #22554)

const (
	// MaxYieldRetries matches MAX_YIELD_RETRIES (3) in task/yield-driver.ts.
	MaxYieldRetries = 3
	// MaxYieldToolErrors matches MAX_YIELD_TOOL_ERRORS (6) in task/yield-driver.ts.
	MaxYieldToolErrors = 6
)

// EndsRunOnYield reports whether an accepted or aborted yield ends the run.
// Once the final reminder pinned toolChoice to yield (forcedFinal=true), even
// an incremental section ends the run so the model cannot loop forever.
// upstream: packages/coding-agent/src/task/yield-sections.ts endsRunOnYield (#22554)
func EndsRunOnYield(item YieldItem, forcedFinal bool) bool {
	labels, incremental := isIncrementalYieldType(item.Type)
	if !incremental || len(labels) == 0 {
		return true
	}
	return forcedFinal || item.Complete || item.Status == "aborted"
}

// SupersedesYield reports whether msg is a session-injected async-result
// follow-up for at least one job that holds the run. A delivery of only
// passive (observe-only) jobs (`holdsRun: false`) leaves a prior yield alone.
// upstream: packages/coding-agent/src/task/executor.ts supersedesYield (#22457)
func SupersedesYield(msg map[string]any) bool {
	if msg == nil {
		return false
	}
	role, _ := msg["role"].(string)
	customType, _ := msg["customType"].(string)
	if role != "custom" || customType != jobs.AsyncResultMessageType {
		return false
	}
	details, _ := msg["details"].(map[string]any)
	if details == nil {
		return true
	}
	switch rawJobs := details["jobs"].(type) {
	case []any:
		if len(rawJobs) == 0 {
			return true
		}
		passiveOnly := true
		for _, raw := range rawJobs {
			job, ok := raw.(map[string]any)
			if !ok {
				passiveOnly = false
				break
			}
			hr, has := job["holdsRun"].(bool)
			if !has || hr {
				passiveOnly = false
				break
			}
		}
		return !passiveOnly
	case []map[string]any:
		if len(rawJobs) == 0 {
			return true
		}
		for _, job := range rawJobs {
			hr, has := job["holdsRun"].(bool)
			if !has || hr {
				return true
			}
		}
		return false
	default:
		return true
	}
}

// IsSyntheticToolResultDetails reports whether tool_execution_end details came
// from a loop-cancelled synthetic stub rather than the tool itself.
func IsSyntheticToolResultDetails(details any) bool {
	m, ok := details.(map[string]any)
	if !ok {
		return false
	}
	syn, _ := m["__synthetic"].(bool)
	return syn
}

// RenderYieldReminder renders prompts/system/subagent-yield-reminder.md.
// upstream: packages/coding-agent/src/prompts/system/subagent-yield-reminder.md (#22456)
func RenderYieldReminder(retryCount, maxRetries int, budgetStop, structured bool) string {
	if budgetStop {
		return RenderBudgetStopReminder(structured)
	}
	if maxRetries > 0 && retryCount >= maxRetries {
		return fmt.Sprintf(`<system-reminder>
Last turn had no tool call → session idle. Reminder %d of %d.

This is the last reminder. Call `+"`yield`"+` now; do not call any other tool. First applicable:
1. **Yield the result** — terminal `+"`yield`"+` with the whole result in `+"`data`"+`, `+"`type`"+` omitted. It replaces any sections already sent, so include their content. If the work is incomplete, yield what you have and say what is missing.
2. **Yield error** — only for a real, concrete, nameable blocker (missing file, unavailable API, contradictory spec): describe attempts and exact blocker. NEVER fabricate a "forced immediate-yield" or "system reminder required termination" reason; reminder not a blocker.

NEVER end this turn with text only.
</system-reminder>`, retryCount, maxRetries)
	}
	return fmt.Sprintf(`<system-reminder>
Last turn had no tool call → session idle. Reminder %d of %d.

Every turn MUST end with a tool call. First applicable:
1. **Resume work** — assignment incomplete and not recording an incremental section: call next intended tool (edit, write, bash, search, etc.). NEVER treat this reminder as forced stop.
2. **Yield incremental section** — only if useful: call `+"`yield`"+` with non-empty `+"`type: string[]`"+`; matching sections accumulate; task continues.
3. **Yield success** — only if genuinely complete: terminal `+"`yield`"+` carrying the report in `+"`data`"+`, `+"`type`"+` omitted.
4. **Yield error** — only for a real, concrete, nameable blocker (missing file, unavailable API, contradictory spec): describe attempts and exact blocker. NEVER fabricate a "forced immediate-yield" or "system reminder required termination" reason; reminder not a blocker.

Default option 1 unless work done, blocked, or ready for an incremental section.

NEVER end this turn with text only.
</system-reminder>`, retryCount, maxRetries)
}

// ExtractYieldItemFromDetails parses a YieldItem from a yield tool_execution_end
// result details map when isError is false.
func ExtractYieldItemFromDetails(details any, isError bool) (YieldItem, bool) {
	if isError {
		return YieldItem{}, false
	}
	m, ok := details.(map[string]any)
	if !ok || m == nil {
		return YieldItem{}, false
	}
	status, _ := m["status"].(string)
	if status != "success" && status != "aborted" {
		return YieldItem{}, false
	}
	data, hasData := m["data"]
	errStr, _ := m["error"].(string)
	complete, _ := m["complete"].(bool)
	overridden, _ := m["schemaOverridden"].(bool)
	return YieldItem{
		Data:             data,
		HasData:          hasData,
		Status:           status,
		Error:            errStr,
		Type:             m["type"],
		Complete:         complete,
		SchemaOverridden: overridden,
	}, true
}

// ToolResultText extracts joined text content from a tool_execution_end result.
func ToolResultText(result any) string {
	switch v := result.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		if s, ok := v["content"].(string); ok {
			return strings.TrimSpace(s)
		}
		if blocks, ok := v["content"].([]any); ok {
			var parts []string
			for _, b := range blocks {
				if bm, ok := b.(map[string]any); ok {
					if t, _ := bm["type"].(string); t == "text" {
						if txt, _ := bm["text"].(string); txt != "" {
							parts = append(parts, txt)
						}
					}
				}
			}
			return strings.TrimSpace(strings.Join(parts, "\n"))
		}
	}
	return ""
}
