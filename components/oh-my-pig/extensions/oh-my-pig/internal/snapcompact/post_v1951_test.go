package snapcompact

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestCollapseOversizedToolExchanges(t *testing.T) {
	prevSpill := WriteSpill
	defer func() { WriteSpill = prevSpill }()

	var spilledBody string
	WriteSpill = func(_ sdk.Context, label, content string) string {
		spilledBody = label + "\n" + content
		return "local://42.log"
	}

	oversized := strings.Repeat("func line() {}\n", 80) // > 800 bytes => >= 200 tokens
	msgs := []map[string]any{
		{"role": "user", "content": "write file"},
		{
			"role": "assistant",
			"content": []any{
				map[string]any{
					"type":      "toolCall",
					"id":        "call_1",
					"name":      "write",
					"arguments": map[string]any{"path": "a.go", "content": oversized},
				},
			},
		},
		{
			"role":       "toolResult",
			"toolCallId": "call_1",
			"toolName":   "write",
			"content":    []any{map[string]any{"type": "text", "text": "wrote a.go"}},
		},
		{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "done"}}},
	}

	mgr := newManager()
	collapsed, charsFreed, changed := mgr.collapseOversizedToolExchanges(sdk.Context{}, "sess-collapse", msgs)
	if collapsed != 1 || charsFreed <= 0 {
		t.Fatalf("collapsed=%d charsFreed=%d, want 1 and >0", collapsed, charsFreed)
	}
	if _, ok := changed[1]; !ok {
		t.Fatalf("expected assistant index 1 changed, got %+v", changed)
	}
	if _, ok := changed[2]; !ok {
		t.Fatalf("expected toolResult index 2 changed, got %+v", changed)
	}

	aBlocks := msgs[1]["content"].([]any)
	call := aBlocks[0].(map[string]any)
	args := call["arguments"].(map[string]any)
	if len(args) != 0 {
		t.Fatalf("expected emptied toolCall arguments, got %+v", args)
	}
	rBlocks := msgs[2]["content"].([]any)
	rText := rBlocks[0].(map[string]any)["text"].(string)
	if rText != "[collapsed 1 tool call (write) — recover: local://42.log]" {
		t.Fatalf("unexpected collapsed note: %q", rText)
	}
	if !strings.Contains(spilledBody, "write-exchange") || !strings.Contains(spilledBody, "wrote a.go") {
		t.Fatalf("unexpected spilled body: %q", spilledBody)
	}

	// Re-running must be a no-op because the note is recognized as already collapsed.
	collapsedAgain, _, _ := mgr.collapseOversizedToolExchanges(sdk.Context{}, "sess-collapse", msgs)
	if collapsedAgain != 0 {
		t.Fatalf("expected idempotent 0 on second pass, got %d", collapsedAgain)
	}
}

func TestCollapseOversizedToolExchangesSkipsProviderPayloadAndImages(t *testing.T) {
	oversized := strings.Repeat("x", 1200)
	msgs := []map[string]any{
		{
			"role":            "assistant",
			"providerPayload": map[string]any{"opaque": true},
			"content": []any{
				map[string]any{"type": "toolCall", "id": "c1", "name": "edit", "arguments": map[string]any{"input": oversized}},
			},
		},
		{
			"role":       "toolResult",
			"toolCallId": "c1",
			"toolName":   "edit",
			"content":    []any{map[string]any{"type": "text", "text": "ok"}},
		},
		{
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "toolCall", "id": "c2", "name": "bash", "arguments": map[string]any{"command": oversized}},
			},
		},
		{
			"role":       "toolResult",
			"toolCallId": "c2",
			"toolName":   "bash",
			"content":    []any{map[string]any{"type": "text", "text": "ok"}, map[string]any{"type": "image", "data": "abc"}},
		},
		{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "tail"}}},
	}

	mgr := newManager()
	collapsed, _, _ := mgr.collapseOversizedToolExchanges(sdk.Context{}, "sess-skip", msgs)
	if collapsed != 0 {
		t.Fatalf("expected 0 collapsed when providerPayload or image content is present, got %d", collapsed)
	}
}

func TestGemini4HydrogenAndDenseMaxFrameSize(t *testing.T) {
	hydrogenCases := []string{
		"gemini-4-hydrogen",
		"gemini-4-hydrogen-xhigh",
		"gemini-4-hydrogen-1m",
		"gemini-4-hydrogen:batch",
		"google/gemini-4-hydrogen",
		"~google/gemini-hydrogen-latest",
	}
	for _, id := range hydrogenCases {
		got, ok := IdealShapeVariant(id)
		if !ok || got.Variant != "8on22-bw" || got.FrameSize != 1568 {
			t.Errorf("IdealShapeVariant(%q) = (%+v, %v), want 8on22-bw@1568", id, got, ok)
		}
	}

	// Sibling Gemini 4 IDs (including namespaces mentioning hydrogen) stay at 2048px.
	for _, id := range []string{"gemini-4-neon", "gemini-4-carbon", "acme-hydrogen/gemini-4-neon", "gemini-4-hydrogen-us/gemini-4-neon"} {
		got, ok := IdealShapeVariant(id)
		if !ok || got.Variant != "8on22-bw" || got.FrameSize != 2048 {
			t.Errorf("IdealShapeVariant(%q) = (%+v, %v), want 8on22-bw@2048", id, got, ok)
		}
	}

	// DenseCompanionForTarget enforces Gemini 1568px denseMaxFrameSize: 1568 drops to 8on16-bw, 2048 stays 8on22-bw.
	hydrogen := ModelTarget{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-hydrogen"}
	defShape := ResolveShape(hydrogen, "")
	if defShape.FrameSize != 1568 {
		t.Fatalf("ResolveShape hydrogen = %d, want 1568", defShape.FrameSize)
	}
	if low := DenseCompanionForTarget(defShape, hydrogen); low.CellHeight != 16 {
		t.Fatalf("hydrogen 1568px dense companion CellHeight = %d, want 16 (8on16-bw)", low.CellHeight)
	}

	explicit2048 := defShape
	explicit2048.FrameSize = 2048
	if low := DenseCompanionForTarget(explicit2048, hydrogen); low.CellHeight != 22 {
		t.Fatalf("hydrogen explicit 2048px dense companion CellHeight = %d, want 22 (kept 8on22-bw)", low.CellHeight)
	}
}

func TestGoogleAIUltraGemini4CarbonImageReads(t *testing.T) {
	direct := ModelTarget{
		Provider: "google-ai-ultra",
		API:      "google-interactions",
		ID:       "gemini-4-carbon",
		BaseURL:  "https://generativelanguage.googleapis.com/v1beta",
	}
	if !ReaderImagesReadResults(direct) {
		t.Fatalf("expected direct google-ai-ultra gemini-4-carbon to allow image read results")
	}

	blocked := []ModelTarget{
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: "https://proxy.example.com/v1beta"},
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", Transport: "pi-native"},
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "acme/gemini-4-carbon"},
		{Provider: "google-ai-ultra", API: "openai-completions", ID: "gemini-4-carbon"},
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-neon"},
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-hydrogen"},
	}
	for i, target := range blocked {
		if ReaderImagesReadResults(target) {
			t.Errorf("case %d (%+v): expected false", i, target)
		}
	}
}

func TestBackgroundHandoffSkipsMidTurnThresholdCompaction(t *testing.T) {
	prevSetting := Setting
	defer func() { Setting = prevSetting }()

	cfg := map[string]any{
		"compaction.enabled":          true,
		"compaction.thresholdTokens":  2000,
		"compaction.keepRecentTokens": 1,
	}
	Setting = func(_ sdk.Context, key string) any { return cfg[key] }

	ext := sdk.New("handoff-guard")
	mgr := newManager()
	registerWithManager(ext, mgr)

	model := map[string]any{
		"id":            "claude-sonnet-4-5",
		"provider":      "anthropic",
		"api":           "anthropic-messages",
		"contextWindow": 200000,
		"input":         []string{"text", "image"},
	}
	h, cleanup := startWave4Host(t, ext, model)
	defer cleanup()
	h.entries = []json.RawMessage{
		mustEntryJSON(t, map[string]any{"id": "u1", "parentId": nil, "type": "message", "message": map[string]any{"role": "user", "content": "hello"}}),
		mustEntryJSON(t, map[string]any{"id": "a1", "parentId": "u1", "type": "message", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "world"}}}}),
	}
	h.usage = map[string]any{"tokens": 20000, "contextWindow": 200000}

	// Simulate /compact handoff starting background compaction.
	h.emit(sdk.EventInput, map[string]any{"text": "/compact handoff"})

	// turn_end past threshold while background handoff is running must NOT emit mid-turn compaction.
	resDuring := h.emit(sdk.EventTurnEnd, map[string]any{
		"type":           "turn_end",
		"outcome":        "completed",
		"entries":        []any{},
		"messageEntryId": "a1",
		"toolResults":    []any{map[string]any{"role": "toolResult", "toolName": "read"}},
	})
	if drafts, _ := unwrapBoundaryEntries(resDuring); len(drafts) != 0 {
		t.Fatalf("expected no mid-turn compaction while background handoff runs, got %+v", drafts)
	}

	// Clearing via EventSessionCompactFailed (even aborted) allows future mid-turn checks again.
	h.emit(sdk.EventSessionCompactFailed, map[string]any{"aborted": true})
	resAfter := h.emit(sdk.EventTurnEnd, map[string]any{
		"type":           "turn_end",
		"outcome":        "completed",
		"entries":        []any{},
		"messageEntryId": "a1",
		"toolResults":    []any{map[string]any{"role": "toolResult", "toolName": "read"}},
	})
	draftsAfter, _ := unwrapBoundaryEntries(resAfter)
	if len(draftsAfter) != 1 {
		t.Fatalf("expected mid-turn compaction to resume after handoff settled, got %d (%+v)", len(draftsAfter), draftsAfter)
	}
	_ = fmt.Sprintf("verified %v", draftsAfter)
}
