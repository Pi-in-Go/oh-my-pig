package ansi

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

const sloppyOneFile = "@@:open src/queue.ts\n@@:find\nfunction drain() {\n  flush(1);\n@@:rep\nfunction drain() {\n  flush(2);\n"

const sloppyTwoFiles = sloppyOneFile + "@@:open src/log.ts\n@@:find\nretrunValue\n@@:repn\nreturnValue\n"

const sloppyDiff = " 1|function drain() {\n-2|  flush(1);\n+2|  flush(2);\n 3|}"

func TestSloppyEditSections(t *testing.T) {
	got := sloppyEditSections(sloppyTwoFiles)
	if len(got) != 2 || got[0].path != "src/queue.ts" || got[1].path != "src/log.ts" {
		t.Fatalf("sections = %+v", got)
	}
	if !strings.HasPrefix(got[0].body, "@@:find\nfunction drain() {") || strings.Contains(got[0].body, "@@:open") {
		t.Errorf("first body = %q", got[0].body)
	}
	// A hashline payload, and a source row escaped with a backslash, are no sloppy headers.
	if s := sloppyEditSections("[a.go#1A2B]\nPUT 2.=2:\n+x\n"); s != nil {
		t.Errorf("hashline payload read as sloppy: %+v", s)
	}
	if s := sloppyEditSections("@@:open a.md\n@@:find\n\\@@:open b.md\n@@:rep\nx\n"); len(s) != 1 || s[0].path != "a.md" {
		t.Errorf("escaped row read as a header: %+v", s)
	}
	sum := resolveEditCallSummary(map[string]any{"input": "@@:open notes/REM\n@@:find\nREM\n@@:rep\nMV a b\n"})
	if sum.callPath() != "notes/REM" || sum.op != "" || sum.rename != "" || sum.fileCount != 1 {
		t.Errorf("a sloppy payload's text was read as hashline operations: %+v", sum)
	}
}

// An edit in the sloppy form, omp v19.8.8's default, on the terminal card:
// while pending, done, failed, and done with some operations rejected.
func TestTerminalEditCardInSloppyForm(t *testing.T) {
	h := startAnsiTestHost(t, "", nil)
	rid, _ := h.resolveRenderer("edit")
	text := func(label string, v encodedView) string {
		return StripANSI(strings.Join(assertTerminalViewInvariants(t, label, v, 100), "\n"))
	}

	pending := text("sloppy-call", h.renderToolView(rid, "s-call", "edit", "call", map[string]any{"input": sloppyOneFile}, nil, false, false, true, 100))
	if !strings.Contains(pending, "queue.ts") || !strings.Contains(pending, "flush(2);") {
		t.Errorf("pending card lacks the file or the new text:\n%s", pending)
	}
	two := text("sloppy-call-2", h.renderToolView(rid, "s-call2", "edit", "call", map[string]any{"input": sloppyTwoFiles}, nil, false, false, true, 100))
	if !strings.Contains(two, "queue.ts") || !strings.Contains(two, "(+1 more)") {
		t.Errorf("pending card for two files:\n%s", two)
	}

	args := map[string]any{"input": sloppyOneFile}
	done := sdk.ToolRenderResult{
		Content: []map[string]any{{"type": "text", "text": "[src/queue.ts]\n" + sloppyDiff}},
		Details: map[string]any{"path": "src/queue.ts", "diff": sloppyDiff, "firstChangedLine": 2},
	}
	ok := text("sloppy-done", h.renderToolView(rid, "s-done", "edit", "result", args, &done, false, false, false, 100))
	if !strings.Contains(ok, "queue.ts") || !strings.Contains(ok, "+1/-1") || !strings.Contains(ok, "flush(2);") {
		t.Errorf("done card:\n%s", ok)
	}

	failedRes := sdk.ToolRenderResult{
		Content: []map[string]any{{"type": "text", "text": "No match for the Find block in src/queue.ts"}},
		Details: map[string]any{"diff": "", "errorKind": "no_match"},
	}
	failed := text("sloppy-failed", h.renderToolView(rid, "s-fail", "edit", "result", args, &failedRes, true, false, false, 100))
	if !strings.Contains(failed, "queue.ts") || !strings.Contains(failed, "No match for the Find block") || strings.Contains(failed, "flush(2);") {
		t.Errorf("failed card:\n%s", failed)
	}

	// IsError with a diff: the applied change shows, then what was rejected.
	partRes := sdk.ToolRenderResult{
		Content: []map[string]any{{"type": "text", "text": "[src/queue.ts]\n" + sloppyDiff + "\n\nRejected: hunk 2 matched nothing"}},
		Details: map[string]any{"path": "src/queue.ts", "diff": sloppyDiff, "rejected": "hunk 2 matched nothing"},
	}
	part := text("sloppy-rejected", h.renderToolView(rid, "s-part", "edit", "result", args, &partRes, true, false, false, 100))
	for _, want := range []string{"queue.ts", "+1/-1", "flush(2);", "hunk 2 matched nothing"} {
		if !strings.Contains(part, want) {
			t.Errorf("partly rejected card lacks %q:\n%s", want, part)
		}
	}

	// Two files, one of them partly rejected.
	multiRes := sdk.ToolRenderResult{
		Content: []map[string]any{{"type": "text", "text": "x"}},
		Details: map[string]any{"diff": sloppyDiff, "rejected": "hunk 2 matched nothing", "perFileResults": []any{
			map[string]any{"path": "src/queue.ts", "diff": sloppyDiff, "rejected": "hunk 2 matched nothing", "isError": true},
			map[string]any{"path": "src/log.ts", "diff": "-1|retrunValue\n+1|returnValue"},
		}},
	}
	multi := text("sloppy-multi", h.renderToolView(rid, "s-multi", "edit", "result", map[string]any{"input": sloppyTwoFiles}, &multiRes, true, true, false, 100))
	for _, want := range []string{"queue.ts", "log.ts", "flush(2);", "returnValue", "hunk 2 matched nothing"} {
		if !strings.Contains(multi, want) {
			t.Errorf("two-file card lacks %q:\n%s", want, multi)
		}
	}
}

// The same states on the native (Tern) card.
func TestNativeEditCardInSloppyForm(t *testing.T) {
	dump := func(n any, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(n)
		return string(raw)
	}
	var ctx sdk.Context
	call := dump(nativeEditCall(ctx, map[string]any{"input": sloppyOneFile}, sdk.ToolRenderContext{}, 0))
	if !strings.Contains(call, "omp.tool.write.source") || !strings.Contains(call, "flush(2);") || strings.Contains(call, "@@:open") {
		t.Errorf("pending native card: %s", call)
	}
	two := dump(nativeEditCall(ctx, map[string]any{"input": sloppyTwoFiles}, sdk.ToolRenderContext{}, 0))
	if strings.Count(two, `omp.tool.edit.file#`) < 2 || !strings.Contains(two, "src/log.ts") || !strings.Contains(two, "returnValue") {
		t.Errorf("pending native card for two files: %s", two)
	}

	rc := sdk.ToolRenderContext{Args: map[string]any{"input": sloppyOneFile}}
	done := dump(nativeEditResult(ctx, sdk.ToolRenderResult{Details: map[string]any{"path": "src/queue.ts", "diff": sloppyDiff}}, sdk.ToolRenderResultOptions{}, rc, 0))
	if !strings.Contains(done, "omp.tool.edit.diff") || strings.Contains(done, "omp.tool.error") {
		t.Errorf("done native card: %s", done)
	}

	rcErr := rc
	rcErr.IsError = true
	failed := dump(nativeEditResult(ctx, sdk.ToolRenderResult{
		Content: []map[string]any{{"type": "text", "text": "No match for the Find block"}},
		Details: map[string]any{"diff": "", "errorKind": "no_match"},
	}, sdk.ToolRenderResultOptions{}, rcErr, 0))
	if !strings.Contains(failed, "omp.tool.error") || !strings.Contains(failed, "No match for the Find block") || strings.Contains(failed, "omp.tool.edit.diff") {
		t.Errorf("failed native card: %s", failed)
	}

	part := dump(nativeEditResult(ctx, sdk.ToolRenderResult{
		Details: map[string]any{"path": "src/queue.ts", "diff": sloppyDiff, "rejected": "hunk 2 matched nothing"},
	}, sdk.ToolRenderResultOptions{}, rcErr, 0))
	if !strings.Contains(part, "omp.tool.edit.diff") || !strings.Contains(part, "omp.tool.error") || !strings.Contains(part, "hunk 2 matched nothing") {
		t.Errorf("partly rejected native card: %s", part)
	}
	if strings.Index(part, "omp.tool.edit.diff") > strings.Index(part, "omp.tool.error") {
		t.Errorf("the rejection comes before the diff: %s", part)
	}

	multi := dump(nativeEditResult(ctx, sdk.ToolRenderResult{Details: map[string]any{"perFileResults": []any{
		map[string]any{"path": "src/queue.ts", "diff": sloppyDiff, "rejected": "hunk 2 matched nothing", "isError": true},
		map[string]any{"path": "src/log.ts", "diff": "-1|retrunValue\n+1|returnValue"},
	}}}, sdk.ToolRenderResultOptions{}, rcErr, 0))
	if strings.Count(multi, "omp.tool.edit.diff#") < 2 || !strings.Contains(multi, "hunk 2 matched nothing") {
		t.Errorf("two-file native card: %s", multi)
	}
}
