package ompsession

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestStripCardTitlePrefix(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"🧪 FLAKY: Fix flaky park tests", "Fix flaky park tests"},
		{"Fix parser crash on empty input", "Fix parser crash on empty input"},
		{"A CODE: Keep ASCII prefix", "A CODE: Keep ASCII prefix"},
		// omp v19.8: a code has up to 8 characters.
		{"🧪 NTFCTNS8: Rework notifications", "Rework notifications"},
		{"🧪 TOOLONG89: Keep invalid code", "🧪 TOOLONG89: Keep invalid code"},
	}
	for _, tc := range cases {
		if got := stripCardTitlePrefix(tc.in); got != tc.want {
			t.Errorf("stripCardTitlePrefix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseTitleDriftAnswer(t *testing.T) {
	cases := []struct {
		in   string
		want float64
		ok   bool
	}{
		{"fits: yes", 1.0, true},
		{"fits: NO", 0.0, true},
		{"  `fits: true` ", 0, false},
		{"fits: `true`", 1.0, true},
		{"no", 0.0, true},
		{"fits: 0.25", 0.25, true},
		{"unclear text", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseTitleDriftAnswer(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("parseTitleDriftAnswer(%q) = (%v, %v), want (%v, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestClassifyTitleDriftChatFallbackAndRefreshAfterPrompts(t *testing.T) {
	agentDir := t.TempDir()
	cwd := t.TempDir()
	sessFile := filepath.Join(agentDir, "sess-drift.jsonl")
	slot, err := FormatTitleSlot("🧪 AUTH: Migrate auth to OAuth", TitleSourceAuto, "2026-12-13T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessFile, append(slot, []byte(`{"type":"session","id":"sess-drift"}`+"\n")...), 0o600); err != nil {
		t.Fatal(err)
	}

	origAgentDir := AgentDir
	origSetting := Setting
	origJudge := JudgeTitleDrift
	origRegen := RegenerateTitle
	t.Cleanup(func() {
		AgentDir = origAgentDir
		Setting = origSetting
		JudgeTitleDrift = origJudge
		RegenerateTitle = origRegen
	})
	AgentDir = func() string { return agentDir }
	refreshEvery := 2
	Setting = func(_ sdk.Context, key string) any {
		if key == "title.refreshAfterPrompts" {
			return refreshEvery
		}
		return nil
	}
	JudgeTitleDrift = ClassifyTitleDrift
	RegenerateTitle = func(_ sdk.Context, _ []string) (string, bool) {
		return "📊 DB: Benchmark query latency", true
	}

	m := &runtimeManager{sessions: make(map[string]*activeSession)}
	ext := sdk.New("test-title-drift")
	registerRuntime(ext, m)

	var seenPrompt string
	completeCalls := 0
	reply := "fits: no"
	h := startFakeSessionHost(t, ext, cwd, "sess-drift", sessFile)
	h.sessionName = "🧪 AUTH: Migrate auth to OAuth"
	h.customCall = func(method string, args map[string]any) (any, bool) {
		switch method {
		case "getModelInfo":
			return map[string]any{
				"id":       "test-chat-judge",
				"provider": "testprov",
				"name":     "Test Chat Judge",
			}, true
		case "complete":
			completeCalls++
			if req, ok := args["request"].(map[string]any); ok {
				if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
					if m0, ok := msgs[0].(map[string]any); ok {
						seenPrompt, _ = m0["content"].(string)
					}
				}
			}
			return map[string]any{
				"stopReason": "stop",
				"content":    []any{map[string]any{"type": "text", "text": reply}},
			}, true
		}
		return nil, false
	}

	h.emit(sdk.EventSessionStart, map[string]any{})
	h.emit(sdk.EventInput, map[string]any{"text": "benchmark database query latency"})
	h.emit(sdk.EventTurnEnd, map[string]any{})
	if completeCalls != 0 {
		t.Fatalf("expected 0 judge calls after 1 prompt (<2), got %d", completeCalls)
	}

	// Second prompt reaches title.refreshAfterPrompts=2 and triggers ClassifyTitleDrift.
	h.emit(sdk.EventInput, map[string]any{"text": "compare postgres index plans"})
	h.emit(sdk.EventTurnEnd, map[string]any{})
	if completeCalls != 1 {
		t.Fatalf("expected 1 judge call, got %d", completeCalls)
	}
	if !strings.Contains(seenPrompt, "<title>Migrate auth to OAuth</title>") {
		t.Fatalf("expected stripped card title in judge prompt, got %s", seenPrompt)
	}
	if strings.Contains(seenPrompt, "🧪 AUTH:") {
		t.Fatalf("card prefix should be stripped before judging: %s", seenPrompt)
	}
	h.mu.Lock()
	gotName := h.sessionName
	h.mu.Unlock()
	if gotName != "📊 DB: Benchmark query latency" {
		t.Fatalf("session name after drift = %q, want regenerated title", gotName)
	}

	// When judge answers "fits: yes", title stays unchanged.
	reply = "fits: yes"
	RegenerateTitle = func(_ sdk.Context, _ []string) (string, bool) {
		return "SHOULD NOT APPLY", true
	}
	h.emit(sdk.EventInput, map[string]any{"text": "check index scan timing"})
	h.emit(sdk.EventInput, map[string]any{"text": "export benchmark csv"})
	h.emit(sdk.EventTurnEnd, map[string]any{})
	if completeCalls != 2 {
		t.Fatalf("expected 2 judge calls, got %d", completeCalls)
	}
	h.mu.Lock()
	gotName = h.sessionName
	h.mu.Unlock()
	if gotName != "📊 DB: Benchmark query latency" {
		t.Fatalf("title changed despite fits:yes: %q", gotName)
	}

	// When title.refreshAfterPrompts == 0, judge does not fire.
	refreshEvery = 0
	h.emit(sdk.EventInput, map[string]any{"text": "something else"})
	h.emit(sdk.EventInput, map[string]any{"text": "another topic"})
	h.emit(sdk.EventTurnEnd, map[string]any{})
	if completeCalls != 2 {
		t.Fatalf("expected no judge call when refreshAfterPrompts=0, got %d", completeCalls)
	}
}
