package snapcompact

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestCollapseOversizedToolExchangesStripsRawBlockAndThoughtSignature(t *testing.T) {
	prevSpill := WriteSpill
	defer func() { WriteSpill = prevSpill }()

	spillSeq := 0
	WriteSpill = func(_ sdk.Context, _ string, _ string) string {
		spillSeq++
		return fmt.Sprintf("local://%d.log", spillSeq)
	}

	oversized := strings.Repeat("func line() {}\n", 80)
	origCall1 := map[string]any{
		"type":             "toolCall",
		"id":               "call_1",
		"name":             "write",
		"arguments":        map[string]any{"path": "a.go", "content": oversized},
		"thoughtSignature": "sig-gemini-1",
		"rawBlock":         map[string]any{"raw": "opaque-1"},
	}
	origCall2 := map[string]any{
		"type":             "toolCall",
		"id":               "call_2",
		"name":             "edit",
		"arguments":        map[string]any{"path": "b.go", "input": oversized},
		"thoughtSignature": "sig-gemini-2",
	}
	origAsstContent := []any{
		map[string]any{"type": "text", "text": "applying edits"},
		origCall1,
		origCall2,
	}
	msgs := []map[string]any{
		{"role": "user", "content": "edit files"},
		{"role": "assistant", "content": origAsstContent},
		{
			"role":       "toolResult",
			"toolCallId": "call_1",
			"toolName":   "write",
			"content":    []any{map[string]any{"type": "text", "text": "wrote a.go"}},
		},
		{
			"role":       "toolResult",
			"toolCallId": "call_2",
			"toolName":   "edit",
			"content":    []any{map[string]any{"type": "text", "text": "edited b.go"}},
		},
		{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "all done"}}},
	}

	mgr := newManager()
	collapsed, charsFreed, changed := mgr.collapseOversizedToolExchanges(sdk.Context{}, "sess-strip-sig", msgs)
	if collapsed != 2 || charsFreed <= 0 {
		t.Fatalf("collapsed=%d charsFreed=%d, want 2 and >0", collapsed, charsFreed)
	}
	if _, ok := changed[1]; !ok {
		t.Fatalf("expected assistant index 1 changed")
	}

	// Original caller-owned block maps must remain untouched.
	if origCall1["thoughtSignature"] != "sig-gemini-1" || origCall1["rawBlock"] == nil {
		t.Fatalf("original toolCall map was mutated in place: %+v", origCall1)
	}

	aBlocks := msgs[1]["content"].([]any)
	// No "[collapsed ...]" note may ever land in assistant text (#22412).
	for _, raw := range aBlocks {
		bm := raw.(map[string]any)
		if strField(bm, "type") == "text" && strings.Contains(strField(bm, "text"), "[collapsed ") {
			t.Fatalf("unexpected collapsed text in assistant message: %+v", bm)
		}
	}
	for _, idx := range []int{1, 2} {
		call := aBlocks[idx].(map[string]any)
		if _, has := call["rawBlock"]; has {
			t.Errorf("call[%d] still has rawBlock: %+v", idx, call)
		}
		if _, has := call["thoughtSignature"]; has {
			t.Errorf("call[%d] still has thoughtSignature: %+v", idx, call)
		}
		args := call["arguments"].(map[string]any)
		if len(args) != 0 {
			t.Errorf("call[%d] arguments not emptied: %+v", idx, args)
		}
	}

	r1 := msgs[2]["content"].([]any)[0].(map[string]any)["text"].(string)
	r2 := msgs[3]["content"].([]any)[0].(map[string]any)["text"].(string)
	if r1 != "[collapsed 1 tool call (write) — recover: local://1.log]" {
		t.Fatalf("unexpected r1 note: %q", r1)
	}
	if r2 != "[collapsed 1 tool call (edit) — recover: local://2.log]" {
		t.Fatalf("unexpected r2 note: %q", r2)
	}
}

func TestCollapseOversizedToolExchangesMarksStubClearsUselessAndHandlesPrunedResults(t *testing.T) {
	prevSpill := WriteSpill
	defer func() { WriteSpill = prevSpill }()
	WriteSpill = func(_ sdk.Context, _ string, _ string) string { return "local://9.log" }

	oversized := strings.Repeat("payload_chunk_0123456789\n", 50)
	msgs := []map[string]any{
		{
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "toolCall", "id": "c_already_stub", "name": "write", "arguments": map[string]any{"content": oversized}},
				map[string]any{"type": "toolCall", "id": "c_already_at", "name": "write", "arguments": map[string]any{"content": oversized}},
				map[string]any{"type": "toolCall", "id": "c_pruned_result", "name": "write", "arguments": map[string]any{"content": oversized}},
			},
		},
		{
			"role":          "toolResult",
			"toolCallId":    "c_already_stub",
			"toolName":      "write",
			"collapsedStub": true,
			"content":       []any{map[string]any{"type": "text", "text": "custom stub"}},
		},
		{
			"role":        "toolResult",
			"toolCallId":  "c_already_at",
			"toolName":    "write",
			"collapsedAt": 123456,
			"content":     []any{map[string]any{"type": "text", "text": "legacy collapsed"}},
		},
		{
			"role":       "toolResult",
			"toolCallId": "c_pruned_result",
			"toolName":   "write",
			"useless":    true,
			"content":    []any{map[string]any{"type": "text", "text": "head\n[…shook write: 9000 chars elided…]\ntail"}},
		},
		{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "tail"}}},
	}

	mgr := newManager()
	collapsed, charsFreed, _ := mgr.collapseOversizedToolExchanges(sdk.Context{}, "sess-stub-meta", msgs)
	if collapsed != 1 {
		t.Fatalf("collapsed=%d, want 1 (skip collapsedStub/collapsedAt, still collapse previously-shook result with oversized call)", collapsed)
	}
	if !boolField(msgs[3], "collapsedStub") {
		t.Fatalf("expected collapsedStub=true on collapsed toolResult: %+v", msgs[3])
	}
	if _, hasAt := msgs[3]["collapsedAt"]; hasAt {
		t.Fatalf("collapsed toolResult must not set collapsedAt (would orphan kept toolCall): %+v", msgs[3])
	}
	if _, hasUseless := msgs[3]["useless"]; hasUseless {
		t.Fatalf("expected useless to be cleared on collapsed toolResult: %+v", msgs[3])
	}

	// Verify charsFreed subtracts both the note and the 2-byte "{}" surviving arguments.
	argsRaw, _ := json.Marshal(map[string]any{"content": oversized})
	origText := "head\n[…shook write: 9000 chars elided…]\ntail"
	note := "[collapsed 1 tool call (write) — recover: local://9.log]"
	wantFreed := len(argsRaw) + len(origText) - (len(note) + 2)
	if charsFreed != wantFreed {
		t.Fatalf("charsFreed=%d, want %d", charsFreed, wantFreed)
	}

	// elideLargeToolResults must also skip collapsedStub / collapsedAt entries even if body is >8KB.
	hugeBody := strings.Repeat("A", shakeElideMinBytes+512)
	elideMsgs := []map[string]any{
		{
			"role":          "toolResult",
			"toolCallId":    "stub1",
			"toolName":      "bash",
			"collapsedStub": true,
			"content":       []any{map[string]any{"type": "text", "text": hugeBody}},
		},
		{
			"role":        "toolResult",
			"toolCallId":  "at1",
			"toolName":    "bash",
			"collapsedAt": 999,
			"content":     []any{map[string]any{"type": "text", "text": hugeBody}},
		},
		{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "tail"}}},
	}
	if elided, _, _ := mgr.elideLargeToolResults(sdk.Context{}, "sess-elide-skip", elideMsgs); elided != 0 {
		t.Fatalf("expected elideLargeToolResults to skip collapsedStub/collapsedAt entries, elided=%d", elided)
	}
}

func TestElideSupersededReadsSkipsCollapsedStubs(t *testing.T) {
	body := strings.Repeat("package main\nfunc helper() {}\n", 10)
	msgs := []map[string]any{
		{
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "toolCall", "id": "r1", "name": "read", "arguments": map[string]any{"path": "pkg/a.go"}},
			},
		},
		{
			"role":       "toolResult",
			"toolCallId": "r1",
			"toolName":   "read",
			"content":    []any{map[string]any{"type": "text", "text": body}},
		},
		{
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "toolCall", "id": "r2", "name": "read", "arguments": map[string]any{"path": "pkg/a.go"}},
				map[string]any{"type": "toolCall", "id": "r3", "name": "read", "arguments": map[string]any{"path": "pkg/a.go"}},
			},
		},
		{
			"role":          "toolResult",
			"toolCallId":    "r2",
			"toolName":      "read",
			"collapsedStub": true,
			"content":       []any{map[string]any{"type": "text", "text": "[collapsed 1 tool call (read) — recover: local://1.log]"}},
		},
		{
			"role":       "toolResult",
			"toolCallId": "r3",
			"toolName":   "read",
			"content":    []any{map[string]any{"type": "text", "text": "[collapsed 1 tool call (read)]"}},
		},
		{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "done"}}},
	}

	elided, _, _ := elideSupersededReads(msgs)
	if elided != 0 {
		t.Fatalf("collapsed read stubs must not supersede an earlier intact read, got elided=%d", elided)
	}
	got := msgs[1]["content"].([]any)[0].(map[string]any)["text"].(string)
	if got != body {
		t.Fatalf("earlier intact read was unexpectedly altered: %q", got)
	}
}

func TestShakeProtectsSkillReadToolResults(t *testing.T) {
	hugeSkill := strings.Repeat("# Skill instruction line\n", 500) // >8KB
	hugeArg := strings.Repeat("x", 1200)
	msgs := []map[string]any{
		{
			"role": "assistant",
			"content": []any{
				map[string]any{
					"type":      "toolCall",
					"id":        "skill_read_1",
					"name":      "read",
					"arguments": map[string]any{"path": "skill://my-skill/SKILL.md", "extra": hugeArg},
				},
			},
		},
		{
			"role":       "toolResult",
			"toolCallId": "skill_read_1",
			"toolName":   "read",
			"content":    []any{map[string]any{"type": "text", "text": hugeSkill}},
		},
		{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "tail"}}},
	}

	mgr := newManager()
	if collapsed, _, _ := mgr.collapseOversizedToolExchanges(sdk.Context{}, "sess-skill", msgs); collapsed != 0 {
		t.Fatalf("expected skill:// read exchange to be protected from collapse, got %d", collapsed)
	}
	if elided, _, _ := mgr.elideLargeToolResults(sdk.Context{}, "sess-skill", msgs); elided != 0 {
		t.Fatalf("expected skill:// read result to be protected from elision, got %d", elided)
	}
}

func TestHandleShakeCommandNotifiesCollapsedExchanges(t *testing.T) {
	prevSpill := WriteSpill
	defer func() { WriteSpill = prevSpill }()
	WriteSpill = func(_ sdk.Context, _ string, _ string) string { return "local://77.log" }

	ext := sdk.New("shake-collapse-notify")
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

	oversized := strings.Repeat("package demo\n", 100)
	h.entries = []json.RawMessage{
		mustEntryJSON(t, map[string]any{
			"id":       "u1",
			"parentId": nil,
			"type":     "message",
			"message":  map[string]any{"role": "user", "content": "write file"},
		}),
		mustEntryJSON(t, map[string]any{
			"id":       "a1",
			"parentId": "u1",
			"type":     "message",
			"message": map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{
						"type":             "toolCall",
						"id":               "tc1",
						"name":             "write",
						"arguments":        map[string]any{"path": "demo.go", "content": oversized},
						"thoughtSignature": "sig-drop",
					},
				},
			},
		}),
		mustEntryJSON(t, map[string]any{
			"id":       "tr1",
			"parentId": "a1",
			"type":     "message",
			"message": map[string]any{
				"role":       "toolResult",
				"toolCallId": "tc1",
				"toolName":   "write",
				"content":    []any{map[string]any{"type": "text", "text": "wrote demo.go"}},
			},
		}),
		mustEntryJSON(t, map[string]any{
			"id":       "a2",
			"parentId": "tr1",
			"type":     "message",
			"message":  map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "done"}}},
		}),
	}

	resp := h.emit(sdk.EventInput, map[string]any{"text": "/shake elide"})
	if resp["action"] != "handled" {
		t.Fatalf("/shake elide action = %v, want handled", resp["action"])
	}
	if len(h.notifies) == 0 || !strings.Contains(h.notifies[len(h.notifies)-1], "1 collapsed exchange") {
		t.Fatalf("expected collapsed exchange summary notification, got %#v", h.notifies)
	}
	if strings.Contains(h.notifies[len(h.notifies)-1], "Nothing to shake") {
		t.Fatalf("unexpected Nothing to shake notification: %#v", h.notifies)
	}
}

func TestGoogleAIUltraCatalogEndpointURLAndStreamHookGating(t *testing.T) {
	allowed := []ModelTarget{
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com/v1beta/"},
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com/v1alpha"},
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com:443/v1beta"},
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com"},
	}
	for i, target := range allowed {
		if !ReaderImagesReadResults(target) {
			t.Errorf("allowed case %d (%+v): expected true", i, target)
		}
	}

	blocked := []ModelTarget{
		// Empty BaseURL must fail closed for catalog-endpoint image reads (catalog-endpoint.ts:31).
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: ""},
		// Non-HTTPS URL must be rejected.
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: "http://generativelanguage.googleapis.com/v1beta"},
		// Spoofed suffix host must be rejected.
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com.evil.example/v1beta"},
		// Custom proxy URL must be rejected.
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: "https://proxy.example.com/v1beta"},
		// Non-direct transport must be rejected.
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com/v1beta", Transport: "pi-native"},
		// Custom provider stream hook must be rejected (snapcompact.ts:584).
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com/v1beta", CustomStreamHook: true},
		// Prefixed id, other APIs, other providers, and sibling models stay opted out.
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "acme/gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
		{Provider: "google-ai-ultra", API: "openai-completions", ID: "gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
		{Provider: "google-ai-ultra", API: "google-generative-ai", ID: "gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
		{Provider: "antigravity-cli", API: "google-interactions", ID: "gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
		{Provider: "devin", API: "devin-agent", ID: "gemini-4-carbon", BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-neon", BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-4-hydrogen", BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
		{Provider: "google-ai-ultra", API: "google-interactions", ID: "gemini-3.5-flash-lite", BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
	}
	for i, target := range blocked {
		if ReaderImagesReadResults(target) {
			t.Errorf("blocked case %d (%+v): expected false", i, target)
		}
	}
}

func TestGoogleAIUltraImageAndFrameDataBytesBudgets(t *testing.T) {
	direct := ModelTarget{
		Provider: "google-ai-ultra",
		API:      "google-interactions",
		ID:       "gemini-4-carbon",
		BaseURL:  "https://generativelanguage.googleapis.com/v1beta",
	}
	directUnsetURL := ModelTarget{
		Provider: "google-ai-ultra",
		API:      "google-interactions",
		ID:       "gemini-4-carbon",
	}
	proxy := ModelTarget{
		Provider: "google-ai-ultra",
		API:      "google-interactions",
		ID:       "gemini-4-carbon",
		BaseURL:  "https://ultra-proxy.example/v1beta",
	}
	otherWire := ModelTarget{
		Provider: "google-ai-ultra",
		API:      "google-generative-ai",
		ID:       "gemini-4-carbon",
		BaseURL:  "https://generativelanguage.googleapis.com/v1beta",
	}

	if got := ProviderImageBudget(direct); got != 200 {
		t.Errorf("ProviderImageBudget(direct) = %d, want 200", got)
	}
	if got := ProviderImageBudget(directUnsetURL); got != 200 {
		t.Errorf("ProviderImageBudget(directUnsetURL) = %d, want 200", got)
	}
	if got := ProviderImageBudget(proxy); got != DefaultProviderImageBudget {
		t.Errorf("ProviderImageBudget(proxy) = %d, want %d (DefaultProviderImageBudget)", got, DefaultProviderImageBudget)
	}
	if got := ProviderImageBudget(otherWire); got != DefaultProviderImageBudget {
		t.Errorf("ProviderImageBudget(otherWire) = %d, want %d (DefaultProviderImageBudget)", got, DefaultProviderImageBudget)
	}

	// FrameDataBytesBudget is half of google-ai-ultra's 120_000_000 inline-image-byte-budget = 60_000_000.
	if got := FrameDataBytesBudget(direct); got != 60_000_000 {
		t.Errorf("FrameDataBytesBudget(direct) = %d, want 60000000", got)
	}
	if got := FrameDataBytesBudget(directUnsetURL); got != 60_000_000 {
		t.Errorf("FrameDataBytesBudget(directUnsetURL) = %d, want 60000000", got)
	}
	if got := FrameDataBytesBudget(proxy); got != DefaultFrameDataBytesBudget {
		t.Errorf("FrameDataBytesBudget(proxy) = %d, want %d", got, DefaultFrameDataBytesBudget)
	}
	if got := FrameDataBytesBudget(otherWire); got != DefaultFrameDataBytesBudget {
		t.Errorf("FrameDataBytesBudget(otherWire) = %d, want %d", got, DefaultFrameDataBytesBudget)
	}

	// Verify bundled google-ai-ultra gemini-4-carbon shape & verified fixed 1089-token rate.
	sh := ResolveShape(direct, "auto")
	if sh.FrameSize != 2048 || sh.CellWidth != 8 || sh.CellHeight != 22 || sh.FrameTokenEstimate != 1089 || !sh.FrameTokensVerified {
		t.Fatalf("ResolveShape(direct carbon) = %+v, want 8on22-bw@2048 1089 verified", sh)
	}
}

func TestInlineContextWithSystemGoogleAIUltraGemini4CarbonReadResults(t *testing.T) {
	prevSetting := Setting
	defer func() { Setting = prevSetting }()
	Setting = func(_ sdk.Context, key string) any {
		if key == "snapcompact.toolResults" {
			return true
		}
		return nil
	}

	var readBuf strings.Builder
	readBuf.WriteString("[src/carbon_sample.go#1F2E]\n")
	for i := 1; i <= 450; i++ {
		fmt.Fprintf(&readBuf, "%d:\t\tconst sampleIdentifier_%03d = \"The quick brown fox jumps over the lazy dog.\"\n", i, i)
	}
	largeRead := readBuf.String()
	largeGrep := makeLargeText("GREP", 24000)

	makeMessages := func() []any {
		return []any{
			map[string]any{"role": "user", "content": "go"},
			map[string]any{
				"role":       "toolResult",
				"toolCallId": "read-1",
				"toolName":   "read",
				"content":    []any{map[string]any{"type": "text", "text": largeRead}},
			},
			map[string]any{
				"role":       "toolResult",
				"toolCallId": "grep-1",
				"toolName":   "grep",
				"content":    []any{map[string]any{"type": "text", "text": largeGrep}},
			},
		}
	}

	hasImageBlocks := func(msg map[string]any) bool {
		blocks, ok := msg["content"].([]any)
		if !ok || len(blocks) < 2 {
			return false
		}
		for _, raw := range blocks[1:] {
			if bm, ok := raw.(map[string]any); ok && strField(bm, "type") == "image" {
				return true
			}
		}
		return false
	}

	runForModel := func(t *testing.T, model map[string]any) []any {
		t.Helper()
		ext := sdk.New("snap-carbon-reads")
		mgr := newManager()
		registerWithManager(ext, mgr)
		host, cleanup := startFakeHost(t, ext, model)
		defer cleanup()
		res := host.emit(sdk.EventContextWithSystem, map[string]any{"messages": makeMessages()})
		if res == nil {
			t.Fatalf("expected non-nil EventContextWithSystem result for model %+v", model)
		}
		out, ok := res["messages"].([]any)
		if !ok || len(out) != 3 {
			t.Fatalf("unexpected messages output: %#v", res)
		}
		return out
	}

	// 1. Direct Google AI Ultra Gemini 4 Carbon images BOTH read and grep results at 2048px.
	directOut := runForModel(t, map[string]any{
		"id":            "gemini-4-carbon",
		"provider":      "google-ai-ultra",
		"api":           "google-interactions",
		"baseUrl":       "https://generativelanguage.googleapis.com/v1beta",
		"contextWindow": 1048576,
		"input":         []any{"text", "image"},
	})
	readMsg := directOut[1].(map[string]any)
	grepMsg := directOut[2].(map[string]any)
	if !hasImageBlocks(readMsg) || !hasImageBlocks(grepMsg) {
		t.Fatalf("expected both read and grep results to be imaged on direct google-ai-ultra gemini-4-carbon")
	}
	readBlocks := readMsg["content"].([]any)
	readNote := readBlocks[0].(map[string]any)["text"].(string)
	if !strings.Contains(readNote, "[src/carbon_sample.go#1F2E]") || !strings.Contains(readNote, "[Indentation:") {
		t.Fatalf("expected lifted header and indentation legend in read note, got %q", readNote)
	}
	w, h := decodeBase64PNG(t, readBlocks[1].(map[string]any)["data"].(string))
	// 8on22-bw at 2048px: 256 cols * 8px = 2048 wide, 93 rows * 22px = 2046 tall.
	if w != 2048 || h != 2046 {
		t.Fatalf("expected 2048x2046 frame for gemini-4-carbon (8on22-bw@2048), got %dx%d", w, h)
	}

	// 2. Proxy baseUrl, empty baseUrl, pi-native transport, custom stream hook, prefixed id, and sibling neon keep read as text while still imaging grep.
	blockedModels := []struct {
		name  string
		model map[string]any
	}{
		{
			name: "proxy baseUrl",
			model: map[string]any{
				"id": "gemini-4-carbon", "provider": "google-ai-ultra", "api": "google-interactions",
				"baseUrl": "https://proxy.example.com/v1beta", "contextWindow": 1048576, "input": []any{"text", "image"},
			},
		},
		{
			name: "empty baseUrl",
			model: map[string]any{
				"id": "gemini-4-carbon", "provider": "google-ai-ultra", "api": "google-interactions",
				"contextWindow": 1048576, "input": []any{"text", "image"},
			},
		},
		{
			name: "pi-native transport",
			model: map[string]any{
				"id": "gemini-4-carbon", "provider": "google-ai-ultra", "api": "google-interactions",
				"baseUrl": "https://generativelanguage.googleapis.com/v1beta", "transport": "pi-native",
				"contextWindow": 1048576, "input": []any{"text", "image"},
			},
		},
		{
			name: "custom stream hook",
			model: map[string]any{
				"id": "gemini-4-carbon", "provider": "google-ai-ultra", "api": "google-interactions",
				"baseUrl": "https://generativelanguage.googleapis.com/v1beta", "customStreamHook": true,
				"contextWindow": 1048576, "input": []any{"text", "image"},
			},
		},
		{
			name: "prefixed id",
			model: map[string]any{
				"id": "acme/gemini-4-carbon", "provider": "google-ai-ultra", "api": "google-interactions",
				"baseUrl": "https://generativelanguage.googleapis.com/v1beta", "contextWindow": 1048576, "input": []any{"text", "image"},
			},
		},
		{
			name: "sibling neon",
			model: map[string]any{
				"id": "gemini-4-neon", "provider": "google-ai-ultra", "api": "google-interactions",
				"baseUrl": "https://generativelanguage.googleapis.com/v1beta", "contextWindow": 1048576, "input": []any{"text", "image"},
			},
		},
	}

	for _, tc := range blockedModels {
		t.Run(tc.name, func(t *testing.T) {
			out := runForModel(t, tc.model)
			if hasImageBlocks(out[1].(map[string]any)) {
				t.Errorf("%s: expected read result to remain text", tc.name)
			}
			if !hasImageBlocks(out[2].(map[string]any)) {
				t.Errorf("%s: expected grep result to still be imaged", tc.name)
			}
		})
	}
}
