package modes

import (
	"strings"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestToolCallLoopGuardThresholdAndExemptTools(t *testing.T) {
	g := NewToolCallLoopGuard(3, []string{"wait", "vibe_wait"})

	makeMsg := func(id, name string, args map[string]any) map[string]any {
		return map[string]any{
			"role": "assistant",
			"content": []any{
				map[string]any{
					"type":      "toolCall",
					"id":        id,
					"name":      name,
					"arguments": args,
				},
			},
		}
	}
	makeRes := func(id, text string, extra map[string]any) []any {
		m := map[string]any{
			"toolCallId": id,
			"content":    []any{map[string]any{"type": "text", "text": text}},
		}
		for k, v := range extra {
			m[k] = v
		}
		return []any{m}
	}

	// Exempt tools (`wait`) do not trip the guard on normal polls.
	for i := 0; i < 4; i++ {
		if det := g.RecordTurn(makeMsg("w", "wait", map[string]any{"ms": 1000}), makeRes("w", "ready", nil)); det != nil {
			t.Fatalf("exempt tool wait tripped loop guard: %+v", det)
		}
	}

	// Non-exempt identical calls (ignoring intent field `i`) trip at threshold 3.
	if det := g.RecordTurn(makeMsg("c1", "grep", map[string]any{"i": "first", "pattern": "foo"}), makeRes("c1", "no match", nil)); det != nil {
		t.Fatalf("unexpected detection on turn 1: %+v", det)
	}
	if det := g.RecordTurn(makeMsg("c2", "grep", map[string]any{"i": "second", "pattern": "foo"}), makeRes("c2", "no match", nil)); det != nil {
		t.Fatalf("unexpected detection on turn 2: %+v", det)
	}
	det := g.RecordTurn(makeMsg("c3", "grep", map[string]any{"i": "third", "pattern": "foo"}), makeRes("c3", "no match", nil))
	if det == nil {
		t.Fatal("expected detection on turn 3")
	}
	if det.ToolName != "grep" || det.Count != 3 || det.Kind != "repeated_tool_call" {
		t.Fatalf("unexpected detection: %+v", det)
	}
	redirect := RenderToolCallLoopRedirect(*det)
	if !strings.Contains(redirect, `<system-interrupt reason="tool_call_loop_detected">`) ||
		!strings.Contains(redirect, "NEVER repeat the `grep` call pattern this turn.") {
		t.Fatalf("unexpected redirect:\n%s", redirect)
	}

	// Progress argument changes (offset/path) reset repetition counter.
	if det := g.RecordTurn(makeMsg("c4", "read", map[string]any{"path": "a.go", "offset": 1}), makeRes("c4", "line1", nil)); det != nil {
		t.Fatalf("unexpected detection on distinct path: %+v", det)
	}
	if det := g.RecordTurn(makeMsg("c5", "read", map[string]any{"path": "a.go", "offset": 51}), makeRes("c5", "line51", nil)); det != nil {
		t.Fatalf("unexpected detection on distinct offset: %+v", det)
	}
	if det := g.RecordTurn(makeMsg("c6", "read", map[string]any{"path": "a.go", "offset": 101}), makeRes("c6", "line101", nil)); det != nil {
		t.Fatalf("unexpected detection on pagination: %+v", det)
	}
}

func TestReadToolCallLoopGuardSettings(t *testing.T) {
	origSetting := Setting
	t.Cleanup(func() { Setting = origSetting })

	cfg := map[string]any{
		"model.toolCallLoopGuard.enabled":     true,
		"model.toolCallLoopGuard.threshold":   5,
		"model.toolCallLoopGuard.exemptTools": []any{"wait", "mcp__peers_wait"},
	}
	Setting = func(_ sdk.Context, key string) any { return cfg[key] }

	var ctx sdk.Context
	enabled, threshold, exempt := readToolCallLoopGuardSettings(ctx)
	if !enabled || threshold != 5 || len(exempt) != 2 || exempt[1] != "mcp__peers_wait" {
		t.Fatalf("got (%v, %d, %#v)", enabled, threshold, exempt)
	}
}

func TestParseScheduleDelay(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)

	d, err := parseScheduleDelay("2h30m", now)
	if err != nil || d != 2*time.Hour+30*time.Minute {
		t.Fatalf("2h30m -> (%v, %v)", d, err)
	}
	d, err = parseScheduleDelay("14:05", now)
	if err != nil || d != 5*time.Minute {
		t.Fatalf("14:05 -> (%v, %v)", d, err)
	}
	d, err = parseScheduleDelay("13:55", now)
	if err != nil || d != 23*time.Hour+55*time.Minute {
		t.Fatalf("13:55 (next day) -> (%v, %v)", d, err)
	}
	if _, err := parseScheduleDelay("reset", now); err == nil || !strings.Contains(err.Error(), "rate-limit reset") {
		t.Fatalf("reset -> err=%v", err)
	}
}

func TestCopyCandidatesQuotesOutputsAndUniqueLinks(t *testing.T) {
	branch := []sdk.BranchEntry{
		{
			ID:      "t1",
			Type:    "message",
			Role:    "toolResult",
			Content: "PASS ok pkg 0.12s",
		},
		{
			ID:      "a1",
			Type:    "message",
			Role:    "assistant",
			Content: "> Important note\n> second line\n\nLinks: https://example.com/a and https://example.com/b and https://example.com/a",
		},
	}
	cands := ExtractCopyCandidates(branch)
	var hasQuote, hasOutput bool
	linkCount := 0
	for _, c := range cands {
		if strings.HasPrefix(c.Label, "quote · ") && c.Content == "Important note\nsecond line" {
			hasQuote = true
		}
		if strings.HasPrefix(c.Label, "output · ") && c.Content == "PASS ok pkg 0.12s" {
			hasOutput = true
		}
		if strings.HasPrefix(c.Label, "link · ") {
			linkCount++
		}
	}
	if !hasQuote || !hasOutput || linkCount != 2 {
		t.Fatalf("quote=%v output=%v links=%d cands=%#v", hasQuote, hasOutput, linkCount, cands)
	}
}

func TestHandleEscapeChainPriorityOrder(t *testing.T) {
	ext := sdk.New("oh-my-pig")
	m := newManager()
	registerWithManager(ext, m)

	var order []string
	var captured sdk.Context
	ext.RegisterCommand("probe-ctx", sdk.CommandOptions{
		Description: "capture ctx",
		Handler: func(ctx sdk.Context, _ string) error {
			captured = ctx
			return nil
		},
	})
	h := startHost(t, ext, hostOptions{SessionID: "sess-esc-prio"})
	defer h.stop()
	_, _ = h.callCommand("probe-ctx", "")

	m.mu.Lock()
	st := m.stateLocked("sess-esc-prio")
	st.btwActive = true
	st.btwCancel = func() {
		order = append(order, "btw")
		m.mu.Lock()
		st.btwActive = false
		st.btwCancel = nil
		m.mu.Unlock()
	}
	st.omfgActive = true
	st.omfgCancel = func() {
		order = append(order, "omfg")
		m.mu.Lock()
		st.omfgActive = false
		st.omfgCancel = nil
		m.mu.Unlock()
	}
	st.cleanseActive = true
	st.cleanseCancel = func() {
		order = append(order, "cleanse")
		m.mu.Lock()
		st.cleanseActive = false
		st.cleanseCancel = nil
		m.mu.Unlock()
	}
	st.loopEnabled = true
	st.loopPaused = false
	m.mu.Unlock()

	// 4 consecutive Escapes unwind BTW -> OMFG -> Cleanse -> Loop in exact priority order.
	for i := 0; i < 4; i++ {
		if !m.HandleEscapeChain(captured) {
			t.Fatalf("Escape #%d was not consumed", i+1)
		}
	}
	if m.HandleEscapeChain(captured) {
		t.Fatal("5th Escape should fall through to host")
	}
	if strings.Join(order, ",") != "btw,omfg,cleanse" {
		t.Fatalf("cancel order = %v, want [btw omfg cleanse]", order)
	}
	m.mu.Lock()
	paused := st.loopPaused
	m.mu.Unlock()
	if !paused {
		t.Fatal("expected loop to be paused on 4th Escape")
	}
}

// Ported from packages/ai/test/tool-call-loop-guard.test.ts (v19.8.8): empty
// wait polls have their own streak, transparent to the repetition counter.
func TestToolCallLoopGuardEmptyPollStreak(t *testing.T) {
	turn := func(name string, args map[string]any, text string, extra map[string]any) (map[string]any, []any) {
		msg := map[string]any{
			"role": "assistant",
			"content": []any{map[string]any{
				"type": "toolCall", "id": "c", "name": name, "arguments": args,
			}},
		}
		res := map[string]any{
			"toolCallId": "c",
			"content":    []any{map[string]any{"type": "text", "text": text}},
		}
		for k, v := range extra {
			res[k] = v
		}
		return msg, []any{res}
	}
	// Alternate the two places the flags can sit: on the result, as omp sets
	// them, and in its details, as the port's `wait` does.
	emptyWaits := 0
	emptyWait := func() (map[string]any, []any) {
		emptyWaits++
		if emptyWaits%2 == 0 {
			return turn("wait", map[string]any{}, "Nothing to wait for.", map[string]any{"details": map[string]any{"op": "wait", "useless": true, "noop": true}})
		}
		return turn("wait", map[string]any{}, "Nothing to wait for.", map[string]any{"useless": true, "noop": true})
	}
	bash := func() (map[string]any, []any) {
		return turn("bash", map[string]any{"command": "pytest -q"}, "1 failed", nil)
	}
	count := func(d *RepeatedToolCallDetection) int {
		if d == nil {
			return 0
		}
		return d.Count
	}
	run := func(g *ToolCallLoopGuard, turns ...func() (map[string]any, []any)) []int {
		var out []int
		for _, mk := range turns {
			out = append(out, count(g.RecordTurn(mk())))
		}
		return out
	}
	eq := func(got, want []int) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}

	// A run of empty wait polls is counted despite the wait exemption.
	if got, want := run(NewToolCallLoopGuard(2, []string{"wait"}), emptyWait, emptyWait, emptyWait), []int{0, 2, 3}; !eq(got, want) {
		t.Fatalf("empty wait run counts = %v, want %v", got, want)
	}
	g := NewToolCallLoopGuard(2, []string{"wait"})
	if d := func() *RepeatedToolCallDetection { g.RecordTurn(emptyWait()); return g.RecordTurn(emptyWait()) }(); d == nil || d.ToolName != "wait" || d.ResultSummary != "Nothing to wait for." {
		t.Fatalf("empty wait detection = %+v", d)
	}

	// Any other turn resets the streak.
	if got, want := run(NewToolCallLoopGuard(2, []string{"wait"}), emptyWait, emptyWait, bash, emptyWait, emptyWait), []int{0, 2, 0, 0, 2}; !eq(got, want) {
		t.Fatalf("streak reset counts = %v, want %v", got, want)
	}

	// An empty poll between two identical calls does not hide the repetition.
	if got, want := run(NewToolCallLoopGuard(2, []string{"wait"}), bash, emptyWait, bash), []int{0, 0, 2}; !eq(got, want) {
		t.Fatalf("interleaved counts = %v, want %v", got, want)
	}
}
