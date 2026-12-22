package agents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/clihook"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/activeset"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/intent"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/jobs"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/lifecycle"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/schemaorder"
)

// upstream: packages/coding-agent/src/cli/output-schema.ts (#22397)
// upstream: packages/coding-agent/src/modes/print-mode.ts (#22397, #22456, #22458, #22554)

const (
	// OutputSchemaNoResultExitCode is the exit status of an --output-schema run
	// that ended without a valid yield result.
	OutputSchemaNoResultExitCode = 4
)

// SetForcedToolChoice and ClearForcedToolChoice are wired by wiring.go to
// internal/providerwire so the final yield reminder can pin tool_choice to `yield`.
var (
	SetForcedToolChoice   func(sessionID, toolName string)
	ClearForcedToolChoice func(sessionID string)
)

// HeadlessOutputSchemaConfig configures `--output-schema` for a headless print run.
type HeadlessOutputSchemaConfig struct {
	Enabled   bool
	Schema    any
	Mode      string // "strict" (default) or "permissive"
	PrintMode string // "text" or "json"
	WaitAsync bool
}

var (
	headlessSchemaMu  sync.RWMutex
	headlessSchemaCfg *HeadlessOutputSchemaConfig
)

// SetHeadlessOutputSchema sets (or clears when nil) the process-wide headless
// `--output-schema` configuration parsed by cli_hook.go.
func SetHeadlessOutputSchema(cfg *HeadlessOutputSchemaConfig) {
	headlessSchemaMu.Lock()
	if cfg == nil {
		headlessSchemaCfg = nil
	} else {
		cp := *cfg
		if cp.Mode == "" {
			cp.Mode = "strict"
		}
		if cp.PrintMode == "" {
			cp.PrintMode = "text"
		}
		headlessSchemaCfg = &cp
	}
	headlessSchemaMu.Unlock()
}

func getHeadlessOutputSchema() *HeadlessOutputSchemaConfig {
	headlessSchemaMu.RLock()
	cfg := headlessSchemaCfg
	headlessSchemaMu.RUnlock()
	if cfg == nil || !cfg.Enabled {
		return nil
	}
	cp := *cfg
	return &cp
}

type headlessOutputRunState struct {
	mu                     sync.Mutex
	yieldItems             []YieldItem
	yielded                bool
	yieldOutdated          bool
	yieldedForced          bool
	forcedFinalYield       bool
	reminderCount          int
	consecutiveYieldErrors int
	invalidYieldLoop       string
	promptInjected         bool
	lastStopReason         string
	lastErrorMessage       string
	finalized              bool
	onYieldRecorded        int
	resetYieldTool         func()
}

type headlessOutputDriver struct {
	mu        sync.Mutex
	sessions  map[string]*headlessOutputRunState
	finalized map[string]bool
	stdout    func() io.Writer
	stderr    func() io.Writer
	exitCode  func(int)
}

func newHeadlessOutputDriver() *headlessOutputDriver {
	return &headlessOutputDriver{
		sessions: map[string]*headlessOutputRunState{},
		stdout:   clihook.Stdout,
		stderr:   func() io.Writer { return os.Stderr },
		exitCode: clihook.SetExitCode,
	}
}

func (d *headlessOutputDriver) stateFor(sid string) *headlessOutputRunState {
	d.mu.Lock()
	defer d.mu.Unlock()
	st, ok := d.sessions[sid]
	if !ok {
		st = &headlessOutputRunState{}
		d.sessions[sid] = st
	}
	return st
}

func (d *headlessOutputDriver) reset(sid string) *headlessOutputRunState {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.finalized != nil {
		delete(d.finalized, sid)
	}
	st := &headlessOutputRunState{}
	d.sessions[sid] = st
	return st
}

func (d *headlessOutputDriver) claimFinalize(sid string) (*headlessOutputRunState, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.finalized != nil && d.finalized[sid] {
		return nil, false
	}
	st, ok := d.sessions[sid]
	if !ok || st == nil {
		return nil, false
	}
	if d.finalized == nil {
		d.finalized = map[string]bool{}
	}
	d.finalized[sid] = true
	return st, true
}

func (d *headlessOutputDriver) release(sid string) {
	d.mu.Lock()
	if st, ok := d.sessions[sid]; ok && st != nil {
		st.mu.Lock()
		done := st.finalized
		st.mu.Unlock()
		if done {
			delete(d.sessions, sid)
		}
	}
	d.mu.Unlock()
}

func (st *headlessOutputRunState) forgetYield() {
	st.yieldItems = nil
	st.yielded = false
	st.yieldOutdated = false
}

func (st *headlessOutputRunState) isForcedFinal() bool {
	st.mu.Lock()
	v := st.forcedFinalYield
	st.mu.Unlock()
	return v
}

func registerHeadlessOutputSchemaHooks(e *sdk.Extension, rt *Runtime, d *headlessOutputDriver) {
	if d == nil {
		d = newHeadlessOutputDriver()
	}
	lifecycle.OnEnd("output-schema", func(sid string) {
		d.release(sid)
	})

	isTopLevelSchemaRun := func(ctx sdk.Context) (string, *HeadlessOutputSchemaConfig, bool) {
		cfg := getHeadlessOutputSchema()
		if cfg == nil {
			return "", nil, false
		}
		sessKey := rt.sessionKey(ctx)
		if sessKey == "" {
			return "", nil, false
		}
		if _, isChild := rt.Registry.ChildMeta(sessKey); isChild {
			return "", nil, false
		}
		return sessKey, cfg, true
	}

	e.OnSessionStart(func(ctx sdk.Context, _ map[string]any) (any, error) {
		sessKey, cfg, ok := isTopLevelSchemaRun(ctx)
		if !ok {
			return nil, nil
		}
		st := d.reset(sessKey)
		yieldDef := schemaorder.Apply(BuildYieldToolDefinitionWithOptions(YieldToolOptions{
			OutputSchema:   cfg.Schema,
			SchemaMode:     cfg.Mode,
			ValidateInTool: true,
			GetForcedFinal: st.isForcedFinal,
			RegisterReset: func(reset func()) {
				st.mu.Lock()
				st.resetYieldTool = reset
				st.mu.Unlock()
			},
			OnYield: func(item YieldItem, _ bool) {
				st.mu.Lock()
				ends := EndsRunOnYield(item, st.forcedFinalYield)
				// The forced last reminder's yield ended the run: a section a later loop sends cannot replace it.
				if !ends && st.yielded && st.yieldedForced {
					st.mu.Unlock()
					return
				}
				st.yieldItems = append(st.yieldItems, item)
				st.onYieldRecorded++
				st.yieldOutdated = false
				st.yieldedForced = st.forcedFinalYield
				st.yielded = ends
				st.mu.Unlock()
			},
		}))
		ctx.RegisterTool(intent.ToolForContext(ctx, yieldDef))

		if active, err := activeset.Get(ctx); err == nil {
			if !slices.Contains(active, "yield") {
				next := append(slices.Clone(active), "yield")
				activeset.Set(ctx, next)
			}
		} else {
			activeset.Set(ctx, []string{"yield"})
		}
		return nil, nil
	})

	e.OnEvent(sdk.EventInput, func(ctx sdk.Context, data map[string]any) (any, error) {
		sessKey, _, ok := isTopLevelSchemaRun(ctx)
		if !ok {
			return nil, nil
		}
		if src, _ := data["source"].(string); src == "extension" {
			return nil, nil
		}
		st := d.stateFor(sessKey)
		st.mu.Lock()
		st.forgetYield()
		st.yieldedForced = false
		st.forcedFinalYield = false
		st.reminderCount = 0
		st.consecutiveYieldErrors = 0
		st.invalidYieldLoop = ""
		st.lastStopReason = ""
		st.lastErrorMessage = ""
		st.onYieldRecorded = 0
		resetTool := st.resetYieldTool
		st.mu.Unlock()
		if resetTool != nil {
			resetTool()
		}
		return nil, nil
	})

	e.OnEvent(sdk.EventBeforeAgentStart, func(ctx sdk.Context, _ map[string]any) (any, error) {
		sessKey, cfg, ok := isTopLevelSchemaRun(ctx)
		if !ok {
			return nil, nil
		}
		st := d.stateFor(sessKey)
		st.mu.Lock()
		already := st.promptInjected
		st.promptInjected = true
		st.mu.Unlock()
		if already {
			return nil, nil
		}
		return map[string]any{
			"message": map[string]any{
				"customType": "output-schema-contract",
				"content":    buildHeadlessOutputSchemaInstruction(cfg.Schema),
				"display":    false,
			},
		}, nil
	})

	e.OnEvent(sdk.EventAgentStart, func(ctx sdk.Context, _ map[string]any) (any, error) {
		sessKey, _, ok := isTopLevelSchemaRun(ctx)
		if !ok {
			return nil, nil
		}
		st := d.stateFor(sessKey)
		st.mu.Lock()
		if st.yielded && !st.yieldedForced {
			st.yielded = false
			st.yieldOutdated = true
			kept := make([]YieldItem, 0, len(st.yieldItems))
			for _, item := range st.yieldItems {
				if _, inc := isIncrementalYieldType(item.Type); inc || !item.HasData || item.Data == nil {
					kept = append(kept, item)
				}
			}
			st.yieldItems = kept
		}
		st.mu.Unlock()
		return nil, nil
	})

	handleAsyncMsg := func(ctx sdk.Context, data map[string]any) {
		sessKey, _, ok := isTopLevelSchemaRun(ctx)
		if !ok {
			return
		}
		msg, _ := data["message"].(map[string]any)
		if msg == nil {
			return
		}
		st := d.stateFor(sessKey)
		st.mu.Lock()
		var resetTool func()
		if (st.yielded || st.yieldOutdated) && SupersedesYield(msg) {
			st.forgetYield()
			resetTool = st.resetYieldTool
		}
		st.mu.Unlock()
		if resetTool != nil {
			resetTool()
		}
	}

	e.OnEvent(sdk.EventMessageStart, func(ctx sdk.Context, data map[string]any) (any, error) {
		handleAsyncMsg(ctx, data)
		return nil, nil
	})

	e.OnEvent(sdk.EventMessageEnd, func(ctx sdk.Context, data map[string]any) (any, error) {
		sessKey, _, ok := isTopLevelSchemaRun(ctx)
		if !ok {
			return nil, nil
		}
		msg, _ := data["message"].(map[string]any)
		if msg == nil {
			return nil, nil
		}
		if role, _ := msg["role"].(string); role != "assistant" {
			return nil, nil
		}
		st := d.stateFor(sessKey)
		st.mu.Lock()
		if sr, _ := msg["stopReason"].(string); sr != "" {
			st.lastStopReason = sr
		}
		if em, _ := msg["errorMessage"].(string); em != "" {
			st.lastErrorMessage = em
		}
		st.mu.Unlock()
		return nil, nil
	})

	e.OnEvent(sdk.EventToolExecutionEnd, func(ctx sdk.Context, data map[string]any) (any, error) {
		sessKey, _, ok := isTopLevelSchemaRun(ctx)
		if !ok {
			return nil, nil
		}
		toolName, _ := data["toolName"].(string)
		if toolName != "yield" {
			return nil, nil
		}
		isErr, _ := data["isError"].(bool)
		resultMap, _ := data["result"].(map[string]any)
		var details any
		if resultMap != nil {
			details = resultMap["details"]
		}
		cancelled := IsSyntheticToolResultDetails(details)

		st := d.stateFor(sessKey)
		var shouldAbort bool
		st.mu.Lock()
		if !isErr {
			st.consecutiveYieldErrors = 0
		} else if st.invalidYieldLoop == "" && !cancelled {
			st.consecutiveYieldErrors++
			if st.consecutiveYieldErrors >= MaxYieldToolErrors {
				lastErr := singleLineOutputText(ToolResultText(data["result"]))
				msg := fmt.Sprintf("the model submitted invalid yield results %d times; stopped to avoid an infinite submit loop.", st.consecutiveYieldErrors)
				if lastErr != "" {
					msg += " Last yield error: " + lastErr
				}
				st.invalidYieldLoop = msg
				shouldAbort = true
			}
		}
		if !isErr && st.onYieldRecorded > 0 {
			st.onYieldRecorded--
		} else if item, valid := ExtractYieldItemFromDetails(details, isErr); valid {
			ends := EndsRunOnYield(item, st.forcedFinalYield)
			if ends || !(st.yielded && st.yieldedForced) {
				st.yieldItems = append(st.yieldItems, item)
				st.yieldOutdated = false
				st.yieldedForced = st.forcedFinalYield
				st.yielded = ends
			}
		}
		st.mu.Unlock()

		if shouldAbort {
			ctx.Abort()
		}
		return nil, nil
	})

	e.OnEvent(sdk.EventAgentBeforeSettle, func(ctx sdk.Context, data map[string]any) (any, error) {
		sessKey, _, ok := isTopLevelSchemaRun(ctx)
		if !ok {
			return nil, nil
		}
		if outcome, _ := data["outcome"].(string); outcome != "" && outcome != "completed" {
			return nil, nil
		}
		if len(jobs.HoldingJobs(sessKey)) > 0 {
			return nil, nil
		}
		st := d.stateFor(sessKey)
		st.mu.Lock()
		defer st.mu.Unlock()
		if st.yielded || st.invalidYieldLoop != "" || st.lastStopReason == "error" || st.lastStopReason == "aborted" || st.reminderCount >= MaxYieldRetries {
			return nil, nil
		}
		st.reminderCount++
		final := st.reminderCount >= MaxYieldRetries
		st.forcedFinalYield = final
		if final && SetForcedToolChoice != nil {
			SetForcedToolChoice(sessKey, "yield")
		}
		reminder := RenderYieldReminder(st.reminderCount, MaxYieldRetries, false, true)
		entry := map[string]any{
			"type":       "custom_message",
			"customType": "output-schema-yield-reminder",
			"content":    reminder,
			"display":    false,
		}
		existing, _ := data["entries"].([]any)
		nextEntries := make([]any, 0, len(existing)+1)
		nextEntries = append(nextEntries, existing...)
		nextEntries = append(nextEntries, entry)
		return map[string]any{
			"entries":  nextEntries,
			"continue": true,
		}, nil
	})

	finalizeRun := func(ctx sdk.Context) {
		sessKey, cfg, ok := isTopLevelSchemaRun(ctx)
		if !ok {
			return
		}
		st, claimed := d.claimFinalize(sessKey)
		if !claimed {
			return
		}
		st.mu.Lock()
		st.forcedFinalYield = false
		st.finalized = true
		invalidLoop := st.invalidYieldLoop
		yielded := st.yielded
		stopReason := st.lastStopReason
		lastErrMsg := st.lastErrorMessage
		items := slices.Clone(st.yieldItems)
		st.mu.Unlock()

		if ClearForcedToolChoice != nil {
			ClearForcedToolChoice(sessKey)
		}

		if invalidLoop == "" && (stopReason == "error" || stopReason == "aborted") {
			// Deliberate stop or terminal turn failure keeps PiG's exit 1; write the
			// terminal failure line in text mode because OwnPrintOutput silences PiG's.
			if cfg.PrintMode != "json" {
				if errOut := d.stderr(); errOut != nil {
					if lastErrMsg == "" {
						lastErrMsg = "Request " + stopReason
					}
					_, _ = fmt.Fprintf(errOut, "%s\n", singleLineOutputText(lastErrMsg))
				}
			}
			return
		}

		errOut := d.stderr()
		writeErr := func(msg string) {
			if errOut != nil {
				_, _ = fmt.Fprintf(errOut, "Error: %s\n", singleLineOutputText(msg))
			}
		}

		if invalidLoop != "" {
			writeErr(invalidLoop)
			d.exitCode(OutputSchemaNoResultExitCode)
			return
		}

		var finalized *FinalizeSubprocessOutputResult
		if yielded {
			res := FinalizeSubprocessOutput("", 0, "", false, false, items, cfg.Schema, cfg.Mode, "session")
			finalized = &res
		}
		if finalized != nil && finalized.AbortedViaYield {
			writeErr(finalized.Stderr)
			d.exitCode(OutputSchemaNoResultExitCode)
			return
		}

		holding := jobs.HoldingJobs(sessKey)
		if !cfg.WaitAsync && len(holding) > 0 {
			writeErr("the run still has background work (jobs, subagents or pending results) and async.printWake is off; pass --wait-async to wait for it.")
			d.exitCode(OutputSchemaNoResultExitCode)
			return
		}

		if finalized == nil {
			writeErr("the run ended without a yield result.")
			d.exitCode(OutputSchemaNoResultExitCode)
			return
		}

		if finalized.ExitCode != 0 || finalized.StructuredOutput == nil || !finalized.StructuredOutput.HasData {
			errMsg := finalized.Stderr
			if errMsg == "" {
				errMsg = "the run ended without a valid yield result."
			}
			writeErr(errMsg)
			d.exitCode(OutputSchemaNoResultExitCode)
			return
		}

		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(finalized.StructuredOutput.Data); err != nil {
			writeErr(fmt.Sprintf("failed to serialize yield data: %v", err))
			d.exitCode(OutputSchemaNoResultExitCode)
			return
		}

		if cfg.PrintMode != "json" {
			if out := d.stdout(); out != nil {
				_, _ = out.Write(buf.Bytes())
			}
		}
		if finalized.StructuredOutput.Status == "invalid" && errOut != nil {
			_, _ = fmt.Fprintf(errOut, "Warning: the result does not match --output-schema: %s\n", singleLineOutputText(finalized.StructuredOutput.Error))
		}
		d.exitCode(0)
	}

	e.OnEvent(sdk.EventAgentEnd, func(ctx sdk.Context, data map[string]any) (any, error) {
		sessKey, _, ok := isTopLevelSchemaRun(ctx)
		if !ok {
			return nil, nil
		}
		st := d.stateFor(sessKey)
		st.mu.Lock()
		st.forcedFinalYield = false
		if sr, em := lastAssistantStatusFromEvent(data); sr != "" || em != "" {
			if sr != "" {
				st.lastStopReason = sr
			}
			if em != "" {
				st.lastErrorMessage = em
			}
		}
		st.mu.Unlock()
		if ClearForcedToolChoice != nil {
			ClearForcedToolChoice(sessKey)
		}
		return nil, nil
	})

	e.OnEvent(sdk.EventAgentSettled, func(ctx sdk.Context, _ map[string]any) (any, error) {
		finalizeRun(ctx)
		return nil, nil
	})

	e.OnSessionShutdown(func(ctx sdk.Context, _ map[string]any) (any, error) {
		finalizeRun(ctx)
		return nil, nil
	})
}

func buildHeadlessOutputSchemaInstruction(schema any) string {
	return fmt.Sprintf(`<system-notice>
This run requires a structured final output submitted via the `+"`yield`"+` tool.
Your terminal `+"`yield`"+` MUST provide `+"`data`"+` matching this schema:
%s

Call `+"`yield`"+` with `+"`{\"data\": ...}`"+` (or incremental `+"`type: [\"<field>\"]`"+` sections) before ending. Do not put the final JSON in plain assistant text instead of calling `+"`yield`"+`.
</system-notice>`, formatYieldSchema(schema))
}

func lastAssistantStatusFromEvent(data map[string]any) (stopReason string, errorMessage string) {
	rawMsgs, ok := data["messages"].([]any)
	if !ok {
		return "", ""
	}
	for i := len(rawMsgs) - 1; i >= 0; i-- {
		m, ok := rawMsgs[i].(map[string]any)
		if !ok {
			continue
		}
		if role, _ := m["role"].(string); role != "assistant" {
			continue
		}
		sr, _ := m["stopReason"].(string)
		em, _ := m["errorMessage"].(string)
		if sr != "" || em != "" {
			return sr, em
		}
	}
	return "", ""
}

func singleLineOutputText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}
