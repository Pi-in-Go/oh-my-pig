package snapcompact

import (
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// upstream: packages/coding-agent/src/session/snapcompact-inline.ts planInlineSwaps (`decided`), fa42b655ce
func TestPlanInlineSwapsKeepsTheFormAResultWasSentIn(t *testing.T) {
	shape := ResolveShape(ModelTarget{ID: "gemini-4-neon", API: "openai-completions"}, "auto")
	input := InlinePlanInput{
		Options:        InlineOptions{RenderToolResults: true},
		Shape:          shape,
		ImageLimit:     5,
		HasUserMessage: true,
		ToolResults: []InlineToolResultCandidate{
			// Fits now, but went out as text.
			{ID: "text", TextTokens: 10000, Frames: 1, ToolName: "bash"},
			// Does not fit at its position (4 images before it), but went out as frames.
			{ID: "frames", TextTokens: 10000, Frames: 2, ToolName: "bash", ImagesThrough: 4},
			// Went out as frames, pruned to a stub since: planned afresh, and a stub is too small.
			{ID: "stub", TextTokens: 10, Frames: 0, ToolName: "bash"},
			// Never sent: decided by the usual rules.
			{ID: "new", TextTokens: 10000, Frames: 1, ToolName: "bash"},
		},
	}
	ids := func(plan InlineSwapPlan) []string {
		var out []string
		for _, swap := range plan.ToolResults {
			out = append(out, swap.ID)
		}
		return out
	}
	// Planned afresh, the first and the last are framed and the over-cap one is not.
	if got := ids(PlanInlineSwaps(input)); len(got) != 2 || got[0] != "text" || got[1] != "new" {
		t.Fatalf("fresh plan = %v", got)
	}
	input.Decided = map[string]bool{"text": false, "frames": true, "stub": true}
	if got := ids(PlanInlineSwaps(input)); len(got) != 2 || got[0] != "frames" || got[1] != "new" {
		t.Fatalf("plan with sent forms = %v, want [frames new]", got)
	}
}

// A tool result that went out as text must not turn into frames on a later request because an earlier
// image left the context: that would rewrite the cached prompt from that message on.
func TestInlineToolResultKeepsItsSentFormAcrossRequests(t *testing.T) {
	prevSetting := Setting
	defer func() { Setting = prevSetting }()
	Setting = func(_ sdk.Context, key string) any {
		switch key {
		case "snapcompact.systemPrompt":
			return "none"
		case "snapcompact.toolResults":
			return true
		}
		return nil
	}
	ext := sdk.New("snap-inline-sent-forms")
	mgr := newManager()
	registerWithManager(ext, mgr)
	// groq: five images a request.
	host, cleanup := startFakeHost(t, ext, map[string]any{
		"id":            "gemini-4-neon",
		"provider":      "groq",
		"api":           "openai-completions",
		"contextWindow": 200000,
		"input":         []any{"text", "image"},
	})
	defer cleanup()

	image := map[string]any{"type": "image", "data": "iVBORw0KGgo=", "mimeType": "image/png"}
	screenshots := map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "look"}, image, image, image, image, image,
	}}
	large := map[string]any{
		"role": "toolResult", "toolCallId": "tc-large", "toolName": "grep",
		"content": []any{map[string]any{"type": "text", "text": makeLargeText("GREP MATCH", 20000)}},
	}
	isFramed := func(res map[string]any) bool {
		messages, _ := res["messages"].([]any)
		for _, raw := range messages {
			msg := raw.(map[string]any)
			if msg["toolCallId"] != "tc-large" {
				continue
			}
			for _, block := range msg["content"].([]any) {
				if block.(map[string]any)["type"] == "image" {
					return true
				}
			}
		}
		return false
	}

	// First request: five screenshots fill the budget, so the result goes out as text.
	first := host.emit(sdk.EventContextWithSystem, map[string]any{"messages": []any{
		map[string]any{"role": "system", "content": "sys"}, screenshots, large,
	}})
	if isFramed(first) {
		t.Fatal("the result was framed over the image budget")
	}
	// Second request: the screenshots are gone. Planned afresh the result would now be framed.
	later := []any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": "look"}, large,
	}
	if isFramed(host.emit(sdk.EventContextWithSystem, map[string]any{"messages": later})) {
		t.Fatal("a result sent as text turned into frames on a later request")
	}
	// A compaction rewrites the prefix: the memory ends with it.
	mgr.mu.Lock()
	for _, st := range mgr.sessions {
		st.inline.clear()
	}
	mgr.mu.Unlock()
	if !isFramed(host.emit(sdk.EventContextWithSystem, map[string]any{"messages": later})) {
		t.Fatal("after the sent forms were cleared the result should be framed")
	}
}
