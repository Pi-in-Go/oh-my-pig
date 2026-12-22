package agents

import (
	"context"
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

func TestTaskDescriptionExplainsWakeOnlyForBackgroundBatches(t *testing.T) {
	cfg := DefaultConfig()
	if desc := RenderTaskDescription(cfg, LoadBundledAgents(), "*"); !strings.Contains(desc, "- `wake`: `\"each\"` (default) delivers results as they land") {
		t.Fatalf("no wake guidance:\n%s", desc)
	}
	cfg.BatchEnabled = false
	if desc := RenderTaskDescription(cfg, LoadBundledAgents(), "*"); strings.Contains(desc, "`wake`") {
		t.Fatalf("wake guidance without a batch:\n%s", desc)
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
