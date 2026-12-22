package todo

import (
	"reflect"
	"strings"
	"testing"
)

func initPhasesForTest(t *testing.T, h *fakeHost, phases map[string][]string, order ...string) {
	t.Helper()
	list := make([]any, 0, len(order))
	for _, name := range order {
		items := make([]any, len(phases[name]))
		for i, item := range phases[name] {
			items[i] = item
		}
		list = append(list, map[string]any{"phase": name, "items": items})
	}
	if res, errMsg := h.callTool("todo", map[string]any{"op": "init", "list": list}); errMsg != "" || resIsErr(res) {
		t.Fatalf("init failed: %q %v", errMsg, res)
	}
}

// upstream: packages/coding-agent/test/tools/todo.test.ts: "treats an empty phase on append like an omitted one"
func TestTodoAppendBlankPhaseIsOmitted(t *testing.T) {
	for _, blank := range []string{"", "   "} {
		h := startTodoHost(t, hostOptions{})
		initPhasesForTest(t, h, map[string][]string{"A": {"a1"}, "B": {"b1"}}, "A", "B")
		_, _ = h.callTool("todo", map[string]any{"op": "start", "task": "b1"})
		res, errMsg := h.callTool("todo", map[string]any{"op": "append", "phase": blank, "items": []any{"b2"}})
		if errMsg != "" || resIsErr(res) {
			t.Fatalf("blank phase %q rejected: %q %s", blank, errMsg, resSummary(res))
		}
		phases := decodePhasesFromRes(t, res)
		if len(phases) != 2 || len(phases[0].Tasks) != 1 || len(phases[1].Tasks) != 2 || phases[1].Tasks[1].Content != "b2" {
			t.Fatalf("blank phase %q: got %+v", blank, phases)
		}
	}
}

// upstream: packages/coding-agent/test/tools/todo.test.ts: "accepts {op: '{\"op\":\"append\",...}'}"
func TestTodoUnwrapsOperationEncodedIntoOp(t *testing.T) {
	h := startTodoHost(t, hostOptions{})
	initPhasesForTest(t, h, map[string][]string{"Work": {"First"}}, "Work")

	encoded := map[string]any{"op": `{"op":"append","phase":"Work","items":["Second"]}`}
	prepared, errMsg := h.prepareArgs("todo", encoded)
	if errMsg != "" {
		t.Fatalf("prepare rejected an encoded op: %s", errMsg)
	}
	if prepared["op"] != "append" || prepared["phase"] != "Work" {
		t.Fatalf("prepare did not unwrap: %#v", prepared)
	}
	res, errMsg := h.callTool("todo", prepared)
	if errMsg != "" || resIsErr(res) {
		t.Fatalf("append failed: %q %s", errMsg, resSummary(res))
	}
	if got := decodePhasesFromRes(t, res); len(got) != 1 || len(got[0].Tasks) != 2 || got[0].Tasks[1].Content != "Second" {
		t.Fatalf("got %+v", got)
	}
	// execute() unwraps as well: omp hands it the raw arguments when validation fails.
	res, _ = h.callTool("todo", map[string]any{"op": ` {"op":"done","task":"First"}`})
	if resIsErr(res) || decodePhasesFromRes(t, res)[0].Tasks[0].Status != StatusCompleted {
		t.Fatalf("raw encoded op not unwrapped: %s", resSummary(res))
	}

	// Outer fields survive, the encoded ones win, and the input is left alone.
	in := map[string]any{"op": `{"op":"append","items":["x"]}`, "phase": "Work", "items": []any{"y"}}
	out := UnwrapEncodedOp(in)
	want := map[string]any{"op": "append", "phase": "Work", "items": []any{"x"}}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("UnwrapEncodedOp = %#v", out)
	}
	if in["op"] != `{"op":"append","items":["x"]}` {
		t.Fatalf("input modified: %#v", in)
	}
	// Depth 3 is unwrapped, depth 4 is left with a string in `op`.
	nest := func(n int) map[string]any {
		cur := `{"op":"view"}`
		for i := 1; i < n; i++ {
			cur = `{"op":` + jsonQuote(cur) + `}`
		}
		return map[string]any{"op": cur}
	}
	if got := UnwrapEncodedOp(nest(3)); got["op"] != "view" {
		t.Fatalf("depth 3 = %#v", got)
	}
	if got := UnwrapEncodedOp(nest(4)); got["op"] == "view" {
		t.Fatalf("depth 4 was unwrapped")
	}
	// Text that is not a JSON object stays an invalid op.
	for _, op := range []string{"{not json", `["init"]`, `"init"`} {
		if _, msg := ResolveTodoParams(map[string]any{"op": op}, false); !strings.HasPrefix(msg, "Invalid todo arguments: op must be") {
			t.Fatalf("op %q: %q", op, msg)
		}
	}
}

// upstream: packages/coding-agent/test/tools/todo.test.ts: "answers a numeric index miss with the label format and a capped list of open tasks"
func TestTodoNotFoundHint(t *testing.T) {
	h := startTodoHost(t, hostOptions{})
	initPhasesForTest(t, h, map[string][]string{"A": {"a1", "a2", "a3", "a4", "a5", "a6", "a7"}}, "A")
	_, _ = h.callTool("todo", map[string]any{"op": "done", "task": "a1"})
	res, _ := h.callTool("todo", map[string]any{"op": "done", "task": "1"})
	want := `Task "1" not found; Tasks are referenced by their exact text, not by index or ID (task-1). Open tasks: "a2", "a3", "a4", "a5", "a6" (+1 more; use view)`
	if !resIsErr(res) || !strings.Contains(resSummary(res), want) {
		t.Fatalf("got %q", resSummary(res))
	}
	// One hint for the batch, after the per-task errors.
	res, _ = h.callTool("todo", map[string]any{"op": "done", "task": []any{"nope", "nada"}})
	if got := resSummary(res); !strings.Contains(got, "Errors: Task \"nope\" not found; Task \"nada\" not found; `task` must be a task's exact text. Open tasks: \"a2\"") {
		t.Fatalf("got %q", got)
	}

	var errs []string
	resolveTasksOrError(nil, []string{"x"}, &errs)
	if want := []string{`Task "x" not found`, "The todo list is empty — was it replaced or not yet created?"}; !reflect.DeepEqual(errs, want) {
		t.Fatalf("empty list: %q", errs)
	}
	errs = nil
	resolveTasksOrError([]TodoPhase{{Name: "A", Tasks: []TodoItem{{Content: "a", Status: StatusCompleted}}}}, []string{"task-2"}, &errs)
	if want := "Tasks are referenced by their exact text, not by index or ID (task-1). No open tasks remain; use view to list all tasks."; len(errs) != 2 || errs[1] != want {
		t.Fatalf("closed list: %q", errs)
	}
}

// upstream: packages/coding-agent/test/tools/todo.test.ts: "rejects non-string init task entries", unknown-field rows of "rejects %j"
func TestTodoRejectsEncodedTaskEntriesAndUnknownFields(t *testing.T) {
	h := startTodoHost(t, hostOptions{})
	res, _ := h.callTool("todo", map[string]any{"op": "init", "items": []any{`{"phase":"Investigate","items":["find usage"]}`, "write issue"}})
	if !resIsErr(res) || !strings.Contains(resSummary(res), `Task entries must be plain strings, got {"phase":"Investigate","items":["find usage"]}; group tasks into phases with list: [{phase, items: [...]}]`) {
		t.Fatalf("init: %q", resSummary(res))
	}
	if got := decodePhasesFromRes(t, res); len(got) != 0 {
		t.Fatalf("state changed: %+v", got)
	}
	initPhasesForTest(t, h, map[string][]string{"A": {"a1"}}, "A")
	long := `["` + strings.Repeat("x", 100) + `"]`
	res, _ = h.callTool("todo", map[string]any{"op": "append", "items": []any{long}})
	if !resIsErr(res) || !strings.Contains(resSummary(res), "got "+long[:80]+"…;") {
		t.Fatalf("append: %q", resSummary(res))
	}
	if got := decodePhasesFromRes(t, res); len(got[0].Tasks) != 1 {
		t.Fatalf("state changed: %+v", got)
	}
	// Text that merely starts with a bracket is a task.
	res, _ = h.callTool("todo", map[string]any{"op": "append", "items": []any{"[WIP] tidy up", "{braces} are fine"}})
	if resIsErr(res) {
		t.Fatalf("bracketed text rejected: %q", resSummary(res))
	}

	_, msg := ResolveTodoParams(map[string]any{"op": "init", "tasks": []any{"a", "b"}, "todos": []any{}}, false)
	if want := `Invalid todo arguments: unknown field "tasks", "todos"; ` + initShapeHint; msg != want {
		t.Fatalf("init unknown field: %q", msg)
	}
	_, msg = ResolveTodoParams(map[string]any{"op": "append", "content": "a"}, true)
	if want := `Invalid todo arguments: unknown field "content"; append wants items: ["task", ...] and optional phase`; msg != want {
		t.Fatalf("append unknown field: %q", msg)
	}
	// Other ops keep ignoring a stray key, as omp's schema does at execute time.
	if _, msg = ResolveTodoParams(map[string]any{"op": "view", "tasks": []any{}}, true); msg != "" {
		t.Fatalf("view: %q", msg)
	}
	if _, errMsg := h.prepareArgs("todo", map[string]any{"op": "init", "tasks": []any{"a"}}); !strings.Contains(errMsg, `unknown field "tasks"`) {
		t.Fatalf("prepare: %q", errMsg)
	}
	var errs []string
	initPhases(TodoParams{Op: OpInit}, &errs)
	if want := []string{"Missing list for init operation; " + initShapeHint}; !reflect.DeepEqual(errs, want) {
		t.Fatalf("missing list: %q", errs)
	}
}

// upstream: packages/coding-agent/test/modes/controllers/todo-command-controller.test.ts: "imports multiline tasks from an unchanged export"
func TestTodoMarkdownMultilineRoundTrip(t *testing.T) {
	phases := []TodoPhase{
		{Name: "Work", Tasks: []TodoItem{
			{Content: "Run tests\nCheck logs", Status: StatusInProgress},
			{Content: "Record results  \n\n# Output\n  - [x] Example\n\\- Literal backslash", Status: StatusPending},
		}},
		{Name: "Cleanup", Tasks: []TodoItem{{Content: "Remove test files", Status: StatusPending}}},
	}
	md := PhasesToMarkdown(phases)
	wantMD := "# Work\n- [/] Run tests\n  Check logs\n- [ ] Record results  \n  \\\n  \\# Output\n    \\- [x] Example\n  \\\\- Literal backslash\n\n# Cleanup\n- [ ] Remove test files\n"
	if md != wantMD {
		t.Fatalf("markdown:\n%q\nwant:\n%q", md, wantMD)
	}
	got, errs := MarkdownToPhases(md)
	if len(errs) != 0 || !reflect.DeepEqual(got, phases) {
		t.Fatalf("round trip: errs=%q\n got %#v\nwant %#v", errs, got, phases)
	}

	// An indented checkbox or heading starts a new entry, it is not a continuation.
	got, errs = MarkdownToPhases("# A\n- [ ] one\n  - [x] two\n  # B\n- [ ] three\n")
	want := []TodoPhase{
		{Name: "A", Tasks: []TodoItem{{Content: "one", Status: StatusInProgress}, {Content: "two", Status: StatusCompleted}}},
		{Name: "B", Tasks: []TodoItem{{Content: "three", Status: StatusPending}}},
	}
	if len(errs) != 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("indented entries: errs=%q got %#v", errs, got)
	}
	// A checkbox with no text is not a task.
	if _, errs = MarkdownToPhases("- [ ]\n"); !reflect.DeepEqual(errs, []string{`Line 1: unrecognized syntax "- [ ]"`}) {
		t.Fatalf("empty checkbox: %q", errs)
	}
}

// upstream: packages/coding-agent/test/agent-session-todo-reminder-loop.test.ts: "does not remind or continue when the stop hands a decision to the user" (#17253 rows)
func TestAwaitingAnswerRecommendationLeavesChoiceOpen(t *testing.T) {
	for _, text := range []string{
		"Which approach?\n\nI recommend the second.",
		"❓ **Q1** - **Baseline**: Should the audit use each repo's current `miniprogram` branch?\n\n➡️ Recommended: accept. This keeps the current implementation separate from unmerged work.",
		"❓ **Q5** - **回滚**：是否保留旧接口？\n\n➡️ 保留。\n\n---\n\n❓ **Q6** - **上线文档**：是否按生产零停机、可灰度、可回滚编写？\n\n➡️ 推荐接受。",
		"❓ **Q2** - **Transport**: Which transport should the bridge use?\n\n- stdio\n- HTTP\n\n➡️ stdio",
	} {
		if !IsAwaitingUserAnswer(text) {
			t.Errorf("should wait for the user: %q", text)
		}
	}
	// A recommendation with no question before it is a plain statement.
	if IsAwaitingUserAnswer("The parser is fixed.\n\nI recommend running the suite next.") {
		t.Errorf("a recommendation after a statement is not a question")
	}
}
