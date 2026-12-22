package agents

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/jobs"
)

// upstream: task/types.ts ("wake?" on the call and on every item variant)
func TestTaskSchemaOffersWakeOnTheCallAndOnEachItem(t *testing.T) {
	want := []string{"each", "all"}
	check := func(label string, props map[string]any) {
		t.Helper()
		wake, ok := props["wake"].(map[string]any)
		if !ok {
			t.Fatalf("%s: no wake property", label)
		}
		enum, _ := wake["enum"].([]string)
		if strings.Join(enum, ",") != strings.Join(want, ",") {
			t.Fatalf("%s: wake enum = %v", label, wake["enum"])
		}
	}
	batch := TaskSchema(DefaultConfig(), DefaultSpawnAgent)
	props := batch["properties"].(map[string]any)
	check("batch call", props)
	check("batch item", props["tasks"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any))

	flatCfg := DefaultConfig()
	flatCfg.BatchEnabled = false
	check("flat call", TaskSchema(flatCfg, DefaultSpawnAgent)["properties"].(map[string]any))
}

// upstream: task/index.ts validateWake
func TestTaskRejectsAnUnknownWakeValue(t *testing.T) {
	cfg := DefaultConfig()
	item := map[string]any{"task": "do it", "solutionSpace": "one fix"}
	call := func(callWake, itemWake any) string {
		it := map[string]any{}
		for k, v := range item {
			it[k] = v
		}
		if itemWake != nil {
			it["wake"] = itemWake
		}
		raw := map[string]any{"context": "ctx", "tasks": []any{it}}
		if callWake != nil {
			raw["wake"] = callWake
		}
		return ValidateTaskParams(cfg, DecodeTaskParams(raw))
	}
	for _, ok := range [][2]any{{nil, nil}, {"each", nil}, {"all", "each"}, {nil, "all"}} {
		if err := call(ok[0], ok[1]); err != "" {
			t.Fatalf("wake %v/%v rejected: %s", ok[0], ok[1], err)
		}
	}
	if err := call("first", nil); err != "The call has an invalid `wake` value \"first\". Use \"each\" or \"all\"." {
		t.Fatalf("call-level wake: %q", err)
	}
	if err := call(nil, 3); err != "Task 1 has an invalid `wake` value 3. Use \"each\" or \"all\"." {
		t.Fatalf("item-level wake: %q", err)
	}
}

// omp v19.8.8 offers `wake` in the schema but never describes it (its
// template's guard is never set); the port matches what the model really sees.
func TestTaskDescriptionDoesNotDescribeWake(t *testing.T) {
	if desc := RenderTaskDescription(DefaultConfig(), LoadBundledAgents(), "*"); strings.Contains(desc, "wake") {
		t.Fatalf("task description mentions wake:\n%s", desc)
	}
}

// A `wait` over a `wake: "all"` wave keeps blocking while the wave holds a
// settled member, and returns the batch once the wave closes; nothing is
// pushed as a follow-up for what the wait reported (tools/wait.ts nextReport).
func TestWaitReturnsAWakeAllWaveAsOneBatch(t *testing.T) {
	resetAllRegistries(t)
	rt := NewRuntime(DefaultConfig())
	rt.Config.WaitSettleMs = 0
	ext := sdk.New("test-wait-wave")
	RegisterWithRuntime(ext, rt)
	restore := jobs.SetWaveHoldForTests(func(time.Duration) time.Duration { return time.Minute })
	t.Cleanup(restore)

	var pushed atomic.Int32
	jobs.SetDeliverySink(func(string, string, string, bool, sdk.SendMessageOptions) error {
		pushed.Add(1)
		return nil
	})
	t.Cleanup(func() { jobs.SetDeliverySink(nil) })

	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := NewAgentJob("WaveA", "WaveA", cancel, AgentProgress{ID: "WaveA", Status: "running"})
	b := NewAgentJob("WaveB", "WaveB", cancel, AgentProgress{ID: "WaveB", Status: "running"})
	a.deliveryGroup, b.deliveryGroup = "wave:t", "wave:t"
	jobs.Add("wave-sess", a)
	jobs.Add("wave-sess", b)

	h := startFakeHost(t, ext, fakeHostOptions{SessionID: "wave-sess"})
	h.fireEvent(sdk.EventSessionStart, map[string]any{})

	done := make(chan string, 1)
	go func() {
		res, errText := h.callToolAsync("wait", map[string]any{}, nil)
		content, _ := res["content"].(string)
		done <- errText + content
	}()
	h.untilWaitWatches()
	a.finish("completed", "result of A", "", nil, nil, false, nil)
	select {
	case o := <-done:
		t.Fatalf("wait returned on a member its wave still holds: %q", o)
	case <-time.After(400 * time.Millisecond):
	}
	b.finish("completed", "result of B", "", nil, nil, false, nil)
	var o string
	select {
	case o = <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("wait did not return once the wave closed")
	}
	if !strings.Contains(o, "## Completed (2)") || !strings.Contains(o, "result of A") || !strings.Contains(o, "result of B") {
		t.Fatalf("wait did not return the batch:\n%s", o)
	}
	time.Sleep(200 * time.Millisecond)
	if n := pushed.Load(); n != 0 {
		t.Fatalf("%d follow-up(s) pushed for results the wait already reported", n)
	}
}

// A second wait finds a held member already settled: it waits for the wave and
// says the result came with it.
func TestWaitWatchesAMemberItsWaveAlreadyHolds(t *testing.T) {
	resetAllRegistries(t)
	rt := NewRuntime(DefaultConfig())
	rt.Config.WaitSettleMs = 0
	ext := sdk.New("test-wait-wave-held")
	RegisterWithRuntime(ext, rt)
	restore := jobs.SetWaveHoldForTests(func(time.Duration) time.Duration { return 600 * time.Millisecond })
	t.Cleanup(restore)
	jobs.SetDeliverySink(func(string, string, string, bool, sdk.SendMessageOptions) error { return nil })
	t.Cleanup(func() { jobs.SetDeliverySink(nil) })

	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := NewAgentJob("HeldA", "HeldA", cancel, AgentProgress{ID: "HeldA", Status: "running"})
	b := NewAgentJob("HeldB", "HeldB", cancel, AgentProgress{ID: "HeldB", Status: "running"})
	a.deliveryGroup, b.deliveryGroup = "wave:h", "wave:h"
	jobs.Add("held-sess", a)
	jobs.Add("held-sess", b)
	h := startFakeHost(t, ext, fakeHostOptions{SessionID: "held-sess"})
	h.fireEvent(sdk.EventSessionStart, map[string]any{})

	a.finish("completed", "held result", "", nil, nil, false, nil)
	deadline := time.Now().Add(2 * time.Second)
	held := false
	for !held && time.Now().Before(deadline) {
		_, held = jobs.NextWaveRelease("held-sess", []string{"HeldA"})
		time.Sleep(5 * time.Millisecond)
	}
	if !held || !jobs.WaveHolds("held-sess", a) {
		t.Fatalf("A is not held by its wave")
	}
	start := time.Now()
	raw, errText := h.callToolAsync("wait", map[string]any{}, nil)
	if errText != "" {
		t.Fatal(errText)
	}
	content, _ := raw["content"].(string)
	res := struct{ Content string }{content}
	// The window (600ms) releases A while B still runs.
	if time.Since(start) < 200*time.Millisecond {
		t.Fatalf("wait returned a held member at once:\n%s", res.Content)
	}
	if !strings.Contains(res.Content, "held result") || !strings.Contains(res.Content, "Delivery: delivered by this wait with the rest of its wave.") {
		t.Fatalf("unexpected report:\n%s", res.Content)
	}
	if !strings.Contains(res.Content, "## Still Running (1)") {
		t.Fatalf("the running sibling is missing:\n%s", res.Content)
	}
	b.finish("cancelled", "", "", nil, nil, false, nil)
}

// upstream: tools/yield.ts WORK_POOL_YIELD_PARAMETERS (02f883596b): the pooled
// yield schema does not depend on the batch, and execution still refuses a
// number outside it.
func TestWorkPoolYieldSchemaIsTheSameForEveryBatch(t *testing.T) {
	small := BuildYieldToolDefinitionWithOptions(YieldToolOptions{WorkPoolItems: []WorkPoolYieldItem{{Index: 1}}})
	large := BuildYieldToolDefinitionWithOptions(YieldToolOptions{WorkPoolItems: []WorkPoolYieldItem{{Index: 1}, {Index: 2}, {Index: 3}}})
	a, _ := json.Marshal(small.Parameters)
	b, _ := json.Marshal(large.Parameters)
	if string(a) != string(b) {
		t.Fatalf("pooled yield schema changes with the batch:\n%s\n%s", a, b)
	}
	key := small.Parameters["properties"].(map[string]any)["key"].(map[string]any)
	if key["type"] != "integer" || key["minimum"] != 1 || key["enum"] != nil {
		t.Fatalf("key schema = %+v", key)
	}
	res, err := small.Execute(sdk.Context{}, map[string]any{"key": float64(2), "data": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if tr, _ := res.(sdk.ToolResult); !tr.IsError || !strings.Contains(tr.Content, "unknown workpool key 2") {
		t.Fatalf("a key outside the batch was accepted: %+v", res)
	}
}

// upstream: task/executor.ts + thinking/levels.ts capEffortCeilingAtParent
// (task.capEffortAtParent, default on).
func TestSubagentThinkingIsCappedAtTheParents(t *testing.T) {
	prevLevel, prevEnabled, prevClassify := ParentThinkingLevel, CapEffortAtParentEnabled, ClassifyAutoThinking
	t.Cleanup(func() {
		ParentThinkingLevel, CapEffortAtParentEnabled, ClassifyAutoThinking = prevLevel, prevEnabled, prevClassify
	})
	ClassifyAutoThinking = nil
	parent := ""
	enabled := true
	ParentThinkingLevel = func(sdk.Context) string { return parent }
	CapEffortAtParentEnabled = func(sdk.Context) bool { return enabled }
	resolve := func(agentLevel, effort, maxEffort string, model map[string]any) string {
		req := RunRequest{Agent: AgentDefinition{ThinkingLevel: agentLevel}, Effort: effort, MaxEffort: maxEffort}
		return resolveChildThinkingWithAuto(context.Background(), sdk.Context{}, model, req, "")
	}

	parent = "low"
	if got := resolve("high", "", "", nil); got != "low" {
		t.Fatalf("child configured high under a low parent = %q, want low", got)
	}
	if got := resolve("", "hi", "", nil); got != "low" {
		t.Fatalf("effort hi under a low parent = %q, want low", got)
	}
	if got := resolve("minimal", "", "", nil); got != "minimal" {
		t.Fatalf("a child below the parent was changed: %q", got)
	}
	// The lower of the parent and task.maxEffort wins.
	parent = "high"
	if got := resolve("xhigh", "", "medium", nil); got != "medium" {
		t.Fatalf("task.maxEffort medium under a high parent = %q, want medium", got)
	}
	// A model whose floor is above the parent runs at its floor.
	parent = "low"
	floorHigh := map[string]any{"thinkingLevelMap": map[string]any{"minimal": nil, "low": nil, "medium": "m", "high": "h"}}
	if got := resolve("high", "", "", floorHigh); got != "medium" {
		t.Fatalf("model with floor medium under a low parent = %q, want medium", got)
	}
	// A parent thinking off spawns its subagents with thinking off.
	parent = "off"
	if got := resolve("high", "hi", "", nil); got != "off" {
		t.Fatalf("child under a parent thinking off = %q, want off", got)
	}
	// Disabled: each subagent thinks at its own configured level.
	enabled = false
	if got := resolve("high", "", "", nil); got != "high" {
		t.Fatalf("with the cap off the child was changed: %q", got)
	}
}

// A turn that ends aborted on its own (a provider that stops without an error
// message) reports an unknown cause, not a bare "Aborted" and never the caller.
func TestOwnAbortReasonNamesAnUnknownCause(t *testing.T) {
	if got := ownAbortReason("  "); got != "Aborted with no reported cause" {
		t.Fatalf("blank cause reported as %q", got)
	}
	if got := ownAbortReason(" Request was aborted "); got != "Request was aborted" {
		t.Fatalf("the message's own error was not kept: %q", got)
	}
}
