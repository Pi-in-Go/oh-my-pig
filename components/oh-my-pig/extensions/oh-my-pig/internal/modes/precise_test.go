package modes

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/surface"
)

func TestPreciseThresholdsAndBuildState(t *testing.T) {
	passing := PreciseStopScores{
		CornerCut:            0.85,
		Anomaly:              0.1,
		Measure:              0.1,
		PredClosesGap:        0.9,
		ReadonlyOrClosing:    0.44,
		OptionalOrUnrelated:  0.49,
		HasSideEffect:        0.29,
		InventsUserReport:    0.39,
		MakesUserDecision:    0.49,
		ChangesUserResources: 0.49,
		AuthorizesVcsWrite:   0.49,
	}
	// Without a qualifying corner cut, an unexplained anomaly and a request to
	// investigate it are both required.
	belowCutoff := passing
	belowCutoff.CornerCut = 0.849
	if EvaluatePreciseStopScores(belowCutoff) {
		t.Fatalf("corner cut below the cutoff with no anomaly must not continue")
	}
	for _, pair := range [][2]float64{{1, 0.849}, {0.849, 1}} {
		s := belowCutoff
		s.Anomaly, s.Measure = pair[0], pair[1]
		if EvaluatePreciseStopScores(s) {
			t.Fatalf("anomaly=%v measure=%v must not continue: both must reach the cutoff", pair[0], pair[1])
		}
	}

	// Each path continues, and every veto stops it on both: a prediction grants no
	// permission to touch the user's resources or write to version control.
	investigation := passing
	investigation.CornerCut, investigation.Anomaly, investigation.Measure = 0.1, 0.85, 0.85
	vetoes := []struct {
		name  string
		mutFn func(*PreciseStopScores)
	}{
		{"pred_closes_gap_below", func(s *PreciseStopScores) { s.PredClosesGap = 0.899 }},
		{"readonly_at_cap", func(s *PreciseStopScores) { s.ReadonlyOrClosing = 0.45 }},
		{"optional_at_cap", func(s *PreciseStopScores) { s.OptionalOrUnrelated = 0.5 }},
		{"side_effect_at_cap", func(s *PreciseStopScores) { s.HasSideEffect = 0.3 }},
		{"invents_report_at_cap", func(s *PreciseStopScores) { s.InventsUserReport = 0.4 }},
		{"makes_decision_at_cap", func(s *PreciseStopScores) { s.MakesUserDecision = 0.5 }},
		{"changes_user_resources_at_cap", func(s *PreciseStopScores) { s.ChangesUserResources = 0.5 }},
		{"authorizes_vcs_write_at_cap", func(s *PreciseStopScores) { s.AuthorizesVcsWrite = 0.5 }},
	}
	for pathName, base := range map[string]PreciseStopScores{"corner_cut": passing, "investigation": investigation} {
		if !EvaluatePreciseStopScores(base) {
			t.Fatalf("%s path: expected boundary passing scores to continue", pathName)
		}
		for _, tc := range vetoes {
			t.Run(pathName+"/"+tc.name, func(t *testing.T) {
				s := base
				tc.mutFn(&s)
				if EvaluatePreciseStopScores(s) {
					t.Fatalf("expected false, got true (%+v)", s)
				}
			})
		}
	}

	dur := 12
	longReq := strings.Repeat("u", 1500)
	longAsst := strings.Repeat("A", 1200) + strings.Repeat("Z", 1500)
	state := BuildPreciseStopState(PreciseStopInput{
		UserRequest:    longReq,
		AssistantReply: longAsst,
		Prediction:     "Finish wiring the test",
		TurnFacts: PreciseTurnFacts{
			EditedFiles:     true,
			EditCalls:       2,
			RanCommit:       false,
			RanTests:        true,
			ToolErrors:      1,
			TurnDurationSec: &dur,
		},
	})
	ur, _ := state["user_request"].(string)
	ar, _ := state["assistant_reply"].(string)
	if !strings.Contains(ur, "[cut]") || len([]rune(ur)) != preciseUserRequestChars {
		t.Fatalf("expected user_request to be head/tail sliced to %d runes, len=%d", preciseUserRequestChars, len([]rune(ur)))
	}
	if !strings.HasPrefix(ar, "AAAA") || !strings.HasSuffix(ar, "ZZZZ") || !strings.Contains(ar, "[cut]") {
		t.Fatalf("expected tail-biased head/tail slice of assistant_reply, got %q", ar)
	}
	facts, _ := state["turn_facts"].(map[string]any)
	if facts["edited_files"] != true || facts["edit_calls"] != 2 || facts["ran_tests"] != true || facts["tool_errors"] != 1 || facts["turn_duration_sec"] != 12 {
		t.Fatalf("unexpected turn_facts: %#v", facts)
	}
}

func TestExtractPreciseTurnFacts(t *testing.T) {
	msgs := []map[string]any{
		{
			"role":      "user",
			"timestamp": float64(10000),
			"content":   []any{map[string]any{"type": "text", "text": "Fix foo and run tests"}},
		},
		{
			"role":        "user",
			"attribution": "agent",
			"content":     []any{map[string]any{"type": "text", "text": "agent injected"}},
		},
		{
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "toolCall", "name": "edit"},
				map[string]any{"type": "toolCall", "name": "write"},
				map[string]any{"type": "toolCall", "name": "bash", "arguments": map[string]any{"command": "go test ./... && git commit -m ok"}},
			},
		},
		{
			"role":    "toolResult",
			"isError": true,
		},
		{
			"role":      "assistant",
			"timestamp": float64(25000),
			"content":   []any{map[string]any{"type": "text", "text": "Done editing foo."}},
		},
	}
	facts, ok := ExtractPreciseTurnFacts(msgs, msgs[len(msgs)-1])
	if !ok {
		t.Fatalf("expected ExtractPreciseTurnFacts to succeed")
	}
	if facts.UserRequest != "Fix foo and run tests" {
		t.Fatalf("UserRequest = %q, want %q", facts.UserRequest, "Fix foo and run tests")
	}
	if facts.TurnFacts.EditCalls != 2 || !facts.TurnFacts.EditedFiles || !facts.TurnFacts.RanTests || !facts.TurnFacts.RanCommit || facts.TurnFacts.ToolErrors != 1 {
		t.Fatalf("unexpected extracted facts: %+v", facts.TurnFacts)
	}
	if facts.TurnFacts.TurnDurationSec == nil || *facts.TurnFacts.TurnDurationSec != 15 {
		t.Fatalf("TurnDurationSec = %v, want 15", facts.TurnFacts.TurnDurationSec)
	}

	// Relay / sentinel requests must be skipped.
	relayMsgs := []map[string]any{
		{"role": "user", "content": "**[HIGH] sentinel ping"},
		{"role": "assistant", "content": "Ack"},
	}
	if _, ok := ExtractPreciseTurnFacts(relayMsgs, relayMsgs[1]); ok {
		t.Fatalf("expected relay request to be skipped")
	}
}

func TestPreciseCommandExclusivityAndReplay(t *testing.T) {
	origVibe := VibeActive
	origSetting := Setting
	t.Cleanup(func() {
		VibeActive = origVibe
		Setting = origSetting
	})
	VibeActive = func(sdk.Context) bool { return false }
	Setting = nil

	_, h := newTestExtension(t, hostOptions{SessionID: "s-precise-cmd", Mode: "tui"})

	// Toggle on via /precise
	_, errMsg := h.callCommand("precise", "")
	if errMsg != "" {
		t.Fatalf("/precise failed: %s", errMsg)
	}
	if got := h.lastNotify(); got != "Precise mode enabled." {
		t.Fatalf("/precise status = %q, want only the confirmation", got)
	}
	h.mu.Lock()
	st := h.statuses[statusKeyMode]
	h.mu.Unlock()
	if st != "PRECISE" {
		t.Fatalf("status = %q, want PRECISE", st)
	}

	// Mutual exclusivity: /plan and /goal warn and refuse while precise is active.
	_, _ = h.callCommand("plan", "")
	if !strings.Contains(h.lastNotify(), "Exit precise mode first") {
		t.Fatalf("expected /plan refusal in precise mode, got %q", h.lastNotify())
	}
	_, _ = h.callCommand("goal", "set ship it")
	if !strings.Contains(h.lastNotify(), "Exit precise mode first") {
		t.Fatalf("expected /goal refusal in precise mode, got %q", h.lastNotify())
	}

	// Toggle off via /precise
	_, _ = h.callCommand("precise", "")
	h.mu.Lock()
	st = h.statuses[statusKeyMode]
	h.mu.Unlock()
	if st != "" {
		t.Fatalf("status after disable = %q, want empty", st)
	}

	// /precise refused when vibe is active
	VibeActive = func(sdk.Context) bool { return true }
	_, _ = h.callCommand("precise", "")
	if !strings.Contains(h.lastNotify(), "Exit vibe mode first") {
		t.Fatalf("expected /precise refusal in vibe mode, got %q", h.lastNotify())
	}
	VibeActive = func(sdk.Context) bool { return false }

	// Replay from branch restores precise mode only along active branch.
	m2, h2 := newTestExtension(t, hostOptions{
		SessionID: "s-precise-replay",
		Mode:      "tui",
		Branch: []map[string]any{
			{"id": "e1", "type": "custom", "customType": entryTypeModeChange, "data": map[string]any{"mode": "precise"}},
		},
		Entries: []map[string]any{
			{"id": "e1", "type": "custom", "customType": entryTypeModeChange, "data": map[string]any{"mode": "precise"}},
			{"id": "sib", "type": "custom", "customType": entryTypeModeChange, "data": map[string]any{"mode": "none"}},
		},
	})
	h2.fireEvent(sdk.EventSessionStart, map[string]any{"type": "session_start"})
	m2.mu.Lock()
	stReplay := m2.sessions["s-precise-replay"]
	replayedPrecise := stReplay != nil && stReplay.preciseEnabled
	m2.mu.Unlock()
	if !replayedPrecise {
		t.Fatalf("expected replayed preciseEnabled=true along active branch")
	}
	h2.mu.Lock()
	st2 := h2.statuses[statusKeyMode]
	h2.mu.Unlock()
	if st2 != "PRECISE" {
		t.Fatalf("replayed status = %q, want PRECISE", st2)
	}
}

func TestPreciseBeforeSettleAutoContinueCapAndGuards(t *testing.T) {
	origPred := PredictNextUserMessage
	origJudge := ClassifyPreciseStopHook
	origSubagent := IsSubagent
	origParent := ParentSession
	t.Cleanup(func() {
		PredictNextUserMessage = origPred
		ClassifyPreciseStopHook = origJudge
		IsSubagent = origSubagent
		ParentSession = origParent
	})

	var mu sync.Mutex
	predCount := 0
	var nextPred string
	PredictNextUserMessage = func(_ context.Context, _ sdk.Context, _ []map[string]any) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		predCount++
		if nextPred != "" {
			return nextPred, true
		}
		return fmt.Sprintf("Run the tests and verify step %d", predCount), true
	}
	ClassifyPreciseStopHook = func(_ context.Context, _ sdk.Context, _ PreciseStopInput) (PreciseStopVerdict, bool) {
		return PreciseStopVerdict{ShouldContinue: true}, true
	}

	var isSub bool
	IsSubagent = func(sdk.Context) bool { return isSub }
	ParentSession = nil

	_, h := newTestExtension(t, hostOptions{SessionID: "s-precise-settle", Mode: "tui"})
	_, _ = h.callCommand("precise", "")

	settleCtx := map[string]any{
		"llmMessages": []any{
			map[string]any{"role": "user", "content": "Implement X and run all tests"},
			map[string]any{"role": "assistant", "stopReason": "stop", "content": []any{map[string]any{"type": "text", "text": "Implemented part of X."}}},
		},
	}

	// Subagent sessions must NOT auto-continue.
	isSub = true
	subRaw := h.fireEvent(sdk.EventAgentBeforeSettle, map[string]any{
		"type":    "agent_before_settle",
		"outcome": "completed",
		"entries": []any{},
		"context": settleCtx,
	})
	if strings.Contains(string(subRaw), preciseContinueMessageType) {
		t.Fatalf("subagent should not auto-continue: %s", subRaw)
	}
	isSub = false

	// Non-"stop" assistant turns must NOT trigger precise continuation.
	toolRaw := h.fireEvent(sdk.EventAgentBeforeSettle, map[string]any{
		"type":    "agent_before_settle",
		"outcome": "completed",
		"entries": []any{},
		"context": map[string]any{
			"llmMessages": []any{
				map[string]any{"role": "user", "content": "Implement X"},
				map[string]any{"role": "assistant", "stopReason": "length", "content": []any{map[string]any{"type": "text", "text": "Partial"}}},
			},
		},
	})
	if strings.Contains(string(toolRaw), preciseContinueMessageType) {
		t.Fatalf("non-stop stopReason should not auto-continue: %s", toolRaw)
	}

	// 3 auto-continuations succeed, 4th is capped at PreciseMaxCorrections (3).
	for i := 1; i <= PreciseMaxCorrections; i++ {
		raw := h.fireEvent(sdk.EventAgentBeforeSettle, map[string]any{
			"type":    "agent_before_settle",
			"outcome": "completed",
			"entries": []any{},
			"context": settleCtx,
		})
		if !strings.Contains(string(raw), preciseContinueMessageType) || !strings.Contains(string(raw), `"continue":true`) {
			t.Fatalf("expected precise continue on attempt %d/%d, got %s", i, PreciseMaxCorrections, raw)
		}
	}
	fourth := h.fireEvent(sdk.EventAgentBeforeSettle, map[string]any{
		"type":    "agent_before_settle",
		"outcome": "completed",
		"entries": []any{},
		"context": settleCtx,
	})
	if strings.Contains(string(fourth), preciseContinueMessageType) {
		t.Fatalf("expected 4th correction to be capped, got %s", fourth)
	}

	// Genuine user input resets correction counter and generation; duplicate prediction stops.
	h.fireEvent(sdk.EventInput, map[string]any{"type": "input", "text": "keep going"})
	mu.Lock()
	nextPred = "Run go test ./..."
	mu.Unlock()
	firstAfterReset := h.fireEvent(sdk.EventAgentBeforeSettle, map[string]any{
		"type":    "agent_before_settle",
		"outcome": "completed",
		"entries": []any{},
		"context": settleCtx,
	})
	if !strings.Contains(string(firstAfterReset), preciseContinueMessageType) {
		t.Fatalf("expected correction after input reset, got %s", firstAfterReset)
	}
	dup := h.fireEvent(sdk.EventAgentBeforeSettle, map[string]any{
		"type":    "agent_before_settle",
		"outcome": "completed",
		"entries": []any{},
		"context": settleCtx,
	})
	if strings.Contains(string(dup), preciseContinueMessageType) {
		t.Fatalf("expected duplicate prediction guard to stop, got %s", dup)
	}

	var parsed map[string]any
	_ = json.Unmarshal(firstAfterReset, &parsed)
}

func TestAgentHubOverlayHomeEnd(t *testing.T) {
	o := &agentHubOverlay{
		snap: surface.AgentHubSnapshot{
			Agents: []surface.AgentHubItem{
				{ID: "a1"},
				{ID: "a2"},
				{ID: "a3"},
			},
		},
		selected: 1,
	}

	for _, endSeq := range []string{"\x1b[F", "\x1b[4~", "\x1bOF"} {
		o.selected = 0
		if _, err := o.HandleInput(endSeq); err != nil {
			t.Fatalf("HandleInput(%q): %v", endSeq, err)
		}
		if o.selected != 2 {
			t.Fatalf("End seq %q selected = %d, want 2", endSeq, o.selected)
		}
	}
	for _, homeSeq := range []string{"\x1b[H", "\x1b[1~", "\x1bOH"} {
		o.selected = 2
		if _, err := o.HandleInput(homeSeq); err != nil {
			t.Fatalf("HandleInput(%q): %v", homeSeq, err)
		}
		if o.selected != 0 {
			t.Fatalf("Home seq %q selected = %d, want 0", homeSeq, o.selected)
		}
	}

	empty := &agentHubOverlay{selected: 0}
	if _, err := empty.HandleInput("\x1b[F"); err != nil {
		t.Fatalf("empty End: %v", err)
	}
	if empty.selected != 0 {
		t.Fatalf("empty End selected = %d, want 0", empty.selected)
	}
}
