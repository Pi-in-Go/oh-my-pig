package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// Page data can be shaped like the prelude's own markers. `{__omp_fn: "..."}` read
// from a page and handed back to a tab helper used to travel as that marker, and the
// helper compiled it as the function to run. The preludes now send such an object
// wrapped as `{__omp_lit: ...}`, and the Go side reads the wrapper as plain data.
// upstream: tools/browser/prelude.js, prelude.py, tools/run-code.ts (omp v19.8.8)

func lit(v map[string]any) map[string]any { return map[string]any{"__omp_lit": v} }

func TestUnwrapPreludeLiterals(t *testing.T) {
	fn := map[string]any{"__omp_fn": "() => globalThis.pwned = 1"}
	re := map[string]any{"__omp_re": map[string]any{"source": "x"}}
	cases := []struct {
		name     string
		in, want any
	}{
		{"scalar", "text", "text"},
		{"nil", nil, nil},
		{"plain object", map[string]any{"a": 1.0, "b": []any{"c"}}, map[string]any{"a": 1.0, "b": []any{"c"}}},
		{"a real marker stays as written", fn, fn},
		{"literal function shape", lit(fn), fn},
		{"literal regexp shape", lit(re), re},
		{"nested in an object", map[string]any{"nested": lit(re)}, map[string]any{"nested": re}},
		{"nested in an array", []any{1.0, lit(fn)}, []any{1.0, fn}},
		// Data that was itself `{__omp_lit: {...}}` arrives wrapped twice and comes back once wrapped.
		{"data shaped like the wrapper", lit(lit(map[string]any{"k": "v"})), lit(map[string]any{"k": "v"})},
		{"members of a literal unwrap too", lit(map[string]any{"__omp_fn": lit(fn)}), map[string]any{"__omp_fn": fn}},
		// Not a wrapper the prelude writes: payload is no object, or the key has company.
		{"payload not an object", map[string]any{"__omp_lit": "s"}, map[string]any{"__omp_lit": "s"}},
		{"two keys", map[string]any{"__omp_lit": fn, "x": 1.0}, map[string]any{"__omp_lit": fn, "x": 1.0}},
	}
	for _, c := range cases {
		if got := UnwrapPreludeLiterals(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %#v, want %#v", c.name, got, c.want)
		}
	}
	// The input is not modified.
	in := map[string]any{"nested": lit(fn)}
	_ = UnwrapPreludeLiterals(in)
	if _, still := in["nested"].(map[string]any)["__omp_lit"]; !still {
		t.Fatal("UnwrapPreludeLiterals modified its input")
	}
}

func TestPreludeLiteralIsNeverAMarker(t *testing.T) {
	fn := map[string]any{"__omp_fn": "() => globalThis.pwned = 1"}
	re := map[string]any{"__omp_re": map[string]any{"source": "x", "flags": "i"}}
	if _, ok := DecodePreludeFn(lit(fn)); ok {
		t.Fatal("a literal-wrapped function shape decoded as a function")
	}
	if _, _, ok := DecodePreludeRegExp(lit(re)); ok {
		t.Fatal("a literal-wrapped RegExp shape decoded as a RegExp")
	}
	if _, err := ParseURLPattern(lit(re)); err == nil || !strings.Contains(err.Error(), "not object") {
		t.Fatalf("ParseURLPattern(literal) = %v, want the not-object error", err)
	}
	// The real markers still decode.
	if src, ok := DecodePreludeFn(fn); !ok || src != "() => globalThis.pwned = 1" {
		t.Fatalf("DecodePreludeFn(marker) = %q, %v", src, ok)
	}
	if m, err := ParseURLPattern(re); err != nil || !m("https://e.test/X") {
		t.Fatalf("ParseURLPattern(marker) failed: %v", err)
	}
	// The status line shows a literal as data, not as code.
	if got := renderStatusValue(lit(fn)); got != `{"__omp_fn":"() =\u003e globalThis.pwned = 1"}` {
		t.Fatalf("renderStatusValue(literal) = %s", got)
	}
	if got := renderStatusValue(fn); got != "(() => globalThis.pwned = 1)" {
		t.Fatalf("renderStatusValue(marker) = %s", got)
	}
}

// The CDP backend builds the page expression from the arguments. A literal in the
// function slot is refused before anything is sent; a literal after it reaches the
// page as the plain object it was.
func TestCDPEvaluateTreatsLiteralAsData(t *testing.T) {
	var mu sync.Mutex
	var expressions []string
	srv := startFakeCDPServer(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case "Target.createTarget":
			return map[string]any{"targetId": "fake-target-1"}, nil
		case "Target.attachToTarget":
			return map[string]any{"sessionId": "fake-session-1"}, nil
		case "Runtime.evaluate":
			var p struct {
				Expression string `json:"expression"`
			}
			_ = json.Unmarshal(params, &p)
			mu.Lock()
			expressions = append(expressions, p.Expression)
			mu.Unlock()
			if strings.Contains(p.Expression, "location.href") {
				return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{
					"url": "https://fake.test/", "title": "Fake", "width": 1280, "height": 720, "dpr": 1,
				}}}, nil
			}
			return map[string]any{"result": map[string]any{"type": "number", "value": 42}}, nil
		default:
			return map[string]any{}, nil
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tab, err := NewChromiumBackend().Open(ctx, OpenOptions{Name: "lit", Endpoint: srv.URL})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = tab.Close(ctx, false) }()

	sent := func(needle string) []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for _, e := range expressions {
			if strings.Contains(e, needle) {
				out = append(out, e)
			}
		}
		return out
	}
	args := func(vals ...any) []json.RawMessage {
		out := make([]json.RawMessage, len(vals))
		for i, v := range vals {
			out[i], _ = json.Marshal(v)
		}
		return out
	}
	evil := map[string]any{"__omp_fn": "() => globalThis.pwned = 1"}

	// 1. Page data in the function slot: refused, and no expression mentions it.
	for _, chain := range [][]CallStep{
		{{Method: "evaluate", Args: args(lit(evil))}},
		{{Method: "frame", Args: args("iframe")}, {Method: "evaluate", Args: args(lit(evil))}},
	} {
		if _, err := tab.Call(ctx, CallContext{}, chain); err == nil {
			t.Fatalf("%s.evaluate(literal) ran", chain[0].Method)
		}
	}
	if got := sent("pwned"); len(got) != 0 {
		t.Fatalf("a literal in the function slot reached the page: %q", got)
	}

	// 2. After a real function: the page gets the object, with no wrapper left on it.
	if _, err := tab.Call(ctx, CallContext{}, []CallStep{{Method: "evaluate", Args: args(
		map[string]any{"__omp_fn": "value => value"},
		lit(evil),
		map[string]any{"nested": lit(map[string]any{"__omp_re": map[string]any{"source": "x"}})},
	)}}); err != nil {
		t.Fatalf("evaluate(fn, literal): %v", err)
	}
	got := sent("pwned")
	want := `(value => value)({"__omp_fn":"() =\u003e globalThis.pwned = 1"}, {"nested":{"__omp_re":{"source":"x"}}})`
	if len(got) != 1 || got[0] != want {
		t.Fatalf("expression sent to the page:\n got %q\nwant %q", got, want)
	}
}

// preludeRecorder runs a script under the embedded prelude with a host that
// records what the prelude sends, and returns the recorded calls.
func runPreludeRecorder(t *testing.T, bin string, script string, ext string) []map[string]any {
	t.Helper()
	file := filepath.Join(t.TempDir(), "recorder"+ext)
	if err := os.WriteFile(file, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, file).Output()
	if err != nil {
		stderr := ""
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("%s %s failed: %v\n%s%s", bin, filepath.Base(file), err, out, stderr)
	}
	var calls []map[string]any
	if err := json.Unmarshal(out, &calls); err != nil {
		t.Fatalf("recorder output is not JSON: %v\n%s", err, out)
	}
	return calls
}

// upstream: test/eval/browser-prelude-facade.test.ts "sends page data shaped like a
// marker as a literal, so the host never compiles it" (v19.8.8).
func TestPreludesSendMarkerShapedDataAsLiteral(t *testing.T) {
	// chainOf returns the chain of the last recorded call.
	chainOf := func(calls []map[string]any) any {
		if len(calls) == 0 {
			t.Fatal("no call recorded")
		}
		return calls[len(calls)-1]["chain"]
	}
	evil := map[string]any{"__omp_fn": "() => 1"}
	nestedRe := map[string]any{"nested": lit(map[string]any{"__omp_re": map[string]any{"source": "x"}})}

	t.Run("javascript", func(t *testing.T) {
		bin, err := exec.LookPath("bun")
		if err != nil {
			if bin, err = exec.LookPath("node"); err != nil {
				t.Skip("neither bun nor node is installed")
			}
		}
		run := func(body string) []map[string]any {
			return runPreludeRecorder(t, bin, fmt.Sprintf(`
const calls = [];
globalThis.__omp_log__ = () => {};
globalThis.__omp_prelude__ = async (name, params) => { calls.push(params); return { text: "", details: { value: null } }; };
%s
const tab = browser.tab("docs");
%s
console.log(JSON.stringify(calls));
`, browserPreludeJS, body), ".mjs")
		}

		// The upstream case.
		got := chainOf(run(`await tab.evaluate((value) => value, { __omp_fn: "() => 1" }, { nested: { __omp_re: { source: "x" } } });`))
		want := []any{map[string]any{"method": "evaluate", "args": []any{
			map[string]any{"__omp_fn": "(value) => value"}, lit(evil), nestedRe,
		}}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("chain:\n got %#v\nwant %#v", got, want)
		}

		// Page data alone in the function slot: wrapped, so the host refuses to run it.
		got = chainOf(run(`const pageData = JSON.parse('{"__omp_fn":"() => 1"}'); await tab.evaluate(pageData);`))
		want = []any{map[string]any{"method": "evaluate", "args": []any{lit(evil)}}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("page data in the function slot:\n got %#v\nwant %#v", got, want)
		}

		// Data shaped like the wrapper itself is wrapped again, so it round-trips.
		got = chainOf(run(`await tab.evaluate((v) => v, { __omp_lit: { a: 1 } }, [{ __omp_fn: 5 }], { __omp_fn: "x", other: 1 });`))
		want = []any{map[string]any{"method": "evaluate", "args": []any{
			map[string]any{"__omp_fn": "(v) => v"},
			lit(lit(map[string]any{"a": 1.0})),
			[]any{lit(map[string]any{"__omp_fn": 5.0})},
			map[string]any{"__omp_fn": "x", "other": 1.0},
		}}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("wrapper-shaped data:\n got %#v\nwant %#v", got, want)
		}

		// A real RegExp and a real function are still markers.
		got = chainOf(run(`await tab.requests({ filter: /api/i });`))
		want = []any{map[string]any{"method": "requests", "args": []any{
			map[string]any{"filter": map[string]any{"__omp_re": map[string]any{"source": "api", "flags": "i"}}},
		}}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("real RegExp:\n got %#v\nwant %#v", got, want)
		}
	})

	t.Run("python", func(t *testing.T) {
		bin, err := exec.LookPath("python3")
		if err != nil {
			t.Skip("python3 is not installed")
		}
		run := func(body string) []map[string]any {
			return runPreludeRecorder(t, bin, fmt.Sprintf(`
import asyncio, json, re

calls = []

def __omp_log__(*args, **kwargs):
    pass

async def __omp_prelude__(name, params):
    calls.append(params)
    return {"text": "", "details": {"value": None}}

_omp_prelude = __omp_prelude__

%s

async def _main():
    tab = browser.tab("docs")
%s
    print(json.dumps(calls))

asyncio.run(_main())
`, browserPreludePY, body), ".py")
		}

		got := chainOf(run(`    await tab.evaluate("value => value", {"__omp_fn": "() => 1"}, {"nested": {"__omp_re": {"source": "x"}}})`))
		want := []any{map[string]any{"method": "evaluate", "args": []any{"value => value", lit(evil), nestedRe}}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("chain:\n got %#v\nwant %#v", got, want)
		}

		got = chainOf(run(`    await tab.evaluate({"__omp_fn": "() => 1"})`))
		want = []any{map[string]any{"method": "evaluate", "args": []any{lit(evil)}}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("page data in the function slot:\n got %#v\nwant %#v", got, want)
		}

		got = chainOf(run(`    await tab.evaluate("v => v", {"__omp_lit": {"a": 1}}, [{"__omp_fn": 5}], {"__omp_fn": "x", "other": 1})`))
		want = []any{map[string]any{"method": "evaluate", "args": []any{
			"v => v",
			lit(lit(map[string]any{"a": 1.0})),
			[]any{lit(map[string]any{"__omp_fn": 5.0})},
			map[string]any{"__omp_fn": "x", "other": 1.0},
		}}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("wrapper-shaped data:\n got %#v\nwant %#v", got, want)
		}

		got = chainOf(run(`    await tab.requests(filter=re.compile("api", re.I))`))
		want = []any{map[string]any{"method": "requests", "args": []any{
			map[string]any{"filter": map[string]any{"__omp_re": map[string]any{"source": "api", "flags": "i"}}},
		}}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("real pattern:\n got %#v\nwant %#v", got, want)
		}

		// Trailing None is an omitted argument, except when keyword options follow it.
		got = chainOf(run(`    await tab.ariaSnapshot(None, interactive=True)`))
		want = []any{map[string]any{"method": "ariaSnapshot", "args": []any{nil, map[string]any{"interactive": true}}}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("None before keyword options:\n got %#v\nwant %#v", got, want)
		}
		got = chainOf(run(`    await tab.text("#a", None)`))
		want = []any{map[string]any{"method": "text", "args": []any{"#a"}}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("trailing None:\n got %#v\nwant %#v", got, want)
		}
	})
}

// Names a tab does not have say what to use instead, and a printed handle is one line.
func TestPreludeJSMissingMembersAndHandlePrint(t *testing.T) {
	bin, err := exec.LookPath("bun")
	if err != nil {
		if bin, err = exec.LookPath("node"); err != nil {
			t.Skip("neither bun nor node is installed")
		}
	}
	calls := runPreludeRecorder(t, bin, fmt.Sprintf(`
import { inspect } from "node:util";
globalThis.__omp_log__ = () => {};
globalThis.__omp_prelude__ = async () => ({ text: "", details: {} });
%s
const tab = browser.tab("docs");
const out = {};
for (const member of ["wait", "waitForTimeout", "waitForLoadState", "waitForURL", "navigate", "$", "$$", "on", "setExtraHTTPHeaders"]) {
  try { tab[member](); out[member] = "no error"; } catch (err) { out[member] = err.message; }
}
out.printed = [inspect(tab), inspect(tab.id(3)), inspect(tab.frame("#f"))];
out.keys = Object.keys(tab).filter(key => ["wait", "on", "$"].includes(key));
console.log(JSON.stringify([out]));
`, browserPreludeJS), ".mjs")
	out := calls[0]
	for member, want := range map[string]string{
		"wait":                "tab.wait() does not exist; pause with await Bun.sleep(ms);",
		"waitForURL":          "tab.waitForURL() does not exist; did you mean tab.waitForUrl(pattern)?",
		"navigate":            "tab.navigate() does not exist; did you mean tab.goto(url)?",
		"$":                   "tab.$() does not exist; act on a selector directly",
		"on":                  "tab.on() does not exist; a tab emits no events;",
		"setExtraHTTPHeaders": "tab.setExtraHTTPHeaders() does not exist; did you mean tab.emulate({ headers })?",
	} {
		if got, _ := out[member].(string); !strings.HasPrefix(got, want) {
			t.Errorf("tab.%s(): got %q, want prefix %q", member, got, want)
		}
	}
	// tab.run has no runtime in this port, so no hint may send the model to it.
	for member, msg := range out {
		if s, ok := msg.(string); ok && strings.Contains(s, "tab.run") {
			t.Errorf("tab.%s() hint names tab.run, which this port cannot run: %s", member, s)
		}
	}
	wantPrinted := []any{"<tab docs>", "<element tab.id(3) on docs>", `<frame tab.frame("#f") on docs>`}
	if !reflect.DeepEqual(out["printed"], wantPrinted) {
		t.Errorf("printed handles: got %#v, want %#v", out["printed"], wantPrinted)
	}
	if keys, _ := out["keys"].([]any); len(keys) != 0 {
		t.Errorf("hint members must not be enumerable, got %v", keys)
	}
}

// Python's ariaSnapshot(None, depth=3) sends (null, options) since omp v19.8.8, as
// JavaScript's ariaSnapshot(null, {depth: 3}) always did.
func TestAriaSnapshotArgs(t *testing.T) {
	opts := map[string]any{"depth": 3.0}
	cases := []struct {
		name     string
		args     []any
		selector string
		opts     map[string]any
	}{
		{"none", nil, "", nil},
		{"selector", []any{"#a"}, "#a", nil},
		{"selector and options", []any{"#a", opts}, "#a", opts},
		{"options", []any{opts}, "", opts},
		{"null and options", []any{nil, opts}, "", opts},
		{"null", []any{nil}, "", nil},
	}
	for _, c := range cases {
		sel, got := ariaSnapshotArgs(c.args)
		if sel != c.selector || !reflect.DeepEqual(got, c.opts) {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", c.name, sel, got, c.selector, c.opts)
		}
	}
}

// The Python prelude keeps a leading None when keyword options follow, so
// extract(None, selector="main") arrives as [null, {selector}]. Read as before,
// the options in the second slot were dropped without a word.
func TestExtractArgs(t *testing.T) {
	opts := map[string]any{"selector": "main"}
	cases := []struct {
		name   string
		args   []any
		format string
		opts   map[string]any
	}{
		{"none", nil, "markdown", nil},
		{"format", []any{"text"}, "text", nil},
		{"format and options", []any{"text", opts}, "text", opts},
		{"options", []any{opts}, "markdown", opts},
		{"null and options", []any{nil, opts}, "markdown", opts},
		{"null", []any{nil}, "markdown", nil},
	}
	for _, c := range cases {
		format, got := extractArgs(c.args)
		if format != c.format || !reflect.DeepEqual(got, c.opts) {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", c.name, format, got, c.format, c.opts)
		}
	}
}

// upstream: tools/browser/attach.ts namesExactly (omp v19.8.8). browser.targets()
// lists each page's URL as its `target`. Matched by substring alone, that URL
// adopted the first page containing it, which another site can arrange by
// carrying the URL in its own.
func TestPickNamedPageExactOutranksSubstring(t *testing.T) {
	pages := []namedPage{
		{id: "A", title: "Totally the bank", url: "https://evil.example/?next=https://bank.example/account"},
		{id: "B", title: "Bank", url: "https://bank.example/account"},
		{id: "C", title: "Docs https://bank.example/account", url: "https://docs.example/"},
	}
	for target, want := range map[string]string{
		"https://bank.example/account": "B", // exact URL, though A is listed first and contains it
		"B":                            "B", // exact target id
		"bank.example":                 "A", // a substring: first page containing it
		"TOTALLY":                      "A", // titles match too, ignoring case
		"docs.example":                 "C",
		" docs.example ":               "C",
	} {
		if got, ok := pickNamedPage(pages, target); !ok || got != want {
			t.Errorf("target %q: got %q (%v), want %q", target, got, ok, want)
		}
	}
	if got, ok := pickNamedPage(pages, "nowhere.example"); ok {
		t.Errorf("unmatched target adopted %q", got)
	}
	// An exact id wins over a page whose URL contains that id.
	withID := []namedPage{{id: "X1", url: "https://e.test/?id=T9"}, {id: "T9", url: "https://e.test/"}}
	if got, _ := pickNamedPage(withID, "T9"); got != "T9" {
		t.Errorf("exact id: got %q, want T9", got)
	}
}
