package ternbrowser

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/browser"
)

// Page data shaped like a prelude marker arrives wrapped as {__omp_lit: ...}
// (omp v19.8.8 preludes). In the function slot it is refused and nothing is sent
// to the page; after a real function it reaches the page as the plain object.
func TestEvaluateTreatsPreludeLiteralAsData(t *testing.T) {
	var evalFns []string
	var lastUserArgs []any
	fake := startFakeDaemon(t, func(op map[string]any, _ int64) *fakeAnswer {
		switch op["op"] {
		case "open":
			return okAns(map[string]any{"block": 7, "url": "about:blank"})
		case "events":
			return okAns(map[string]any{"events": []map[string]any{{"seq": 1, "type": "loaded", "url": "about:blank"}}, "next": 1})
		case "state":
			return okAns(map[string]any{"url": "https://example.test/", "title": "Items", "width": 800, "height": 600})
		case "eval":
			fn, _ := op["function"].(string)
			args, _ := op["args"].([]any)
			if strings.Contains(fn, "__ompTernKit") && len(args) > 0 {
				switch args[0] {
				case "count":
					return okAns(map[string]any{"value": map[string]any{"value": 1}})
				case "mark":
					return okAns(map[string]any{"value": map[string]any{"value": "tok1"}})
				default:
					return okAns(map[string]any{"value": map[string]any{"value": nil}})
				}
			}
			evalFns = append(evalFns, fn)
			lastUserArgs = args
			return okAns(map[string]any{"value": "ok"})
		default:
			return okAns(map[string]any{})
		}
	}, fakeDaemonOpts{})
	tab := openFakeTab(t, fake, browser.OpenOptions{})
	ctx := context.Background()

	evil := map[string]any{"__omp_fn": "() => globalThis.pwned = 1"}
	wrapped := map[string]any{"__omp_lit": evil}

	// 1. In the function slot of tab.evaluate and of an element handle's evaluate.
	for _, chain := range [][]browser.CallStep{
		{{Method: "evaluate", Args: jsonArgs(wrapped)}},
		{{Method: "id", Args: jsonArgs(1)}, {Method: "evaluate", Args: jsonArgs(wrapped)}},
	} {
		_, err := tab.Call(ctx, browser.CallContext{}, chain)
		if err == nil || !strings.Contains(err.Error(), "expects a function or a source string") {
			t.Fatalf("%s: evaluate(literal) = %v, want the not-a-function error", chain[0].Method, err)
		}
	}
	for _, fn := range evalFns {
		if strings.Contains(fn, "pwned") {
			t.Fatalf("a literal in the function slot reached the page: %s", fn)
		}
	}

	// 2. After a real function, on the tab.
	nested := map[string]any{"nested": map[string]any{"__omp_lit": map[string]any{"__omp_re": map[string]any{"source": "x"}}}}
	if _, err := tab.Call(ctx, browser.CallContext{}, []browser.CallStep{{
		Method: "evaluate",
		Args:   jsonArgs(map[string]any{"__omp_fn": "value => value"}, wrapped, nested),
	}}); err != nil {
		t.Fatalf("evaluate(fn, literal): %v", err)
	}
	want := []any{evil, map[string]any{"nested": map[string]any{"__omp_re": map[string]any{"source": "x"}}}}
	if !reflect.DeepEqual(lastUserArgs, want) {
		t.Fatalf("page arguments:\n got %#v\nwant %#v", lastUserArgs, want)
	}

	// 3. After a real function, on an element handle: the wrapper passes (token, [extra...]).
	if _, err := tab.Call(ctx, browser.CallContext{}, []browser.CallStep{
		{Method: "id", Args: jsonArgs(1)},
		{Method: "evaluate", Args: jsonArgs(map[string]any{"__omp_fn": "(el, data) => data"}, wrapped)},
	}); err != nil {
		t.Fatalf("id(1).evaluate(fn, literal): %v", err)
	}
	if len(lastUserArgs) != 2 || !reflect.DeepEqual(lastUserArgs[1], []any{evil}) {
		t.Fatalf("element evaluate arguments: %#v", lastUserArgs)
	}

	// 4. A literal where a URL pattern is expected is an object, not a RegExp.
	lre := map[string]any{"__omp_lit": map[string]any{"__omp_re": map[string]any{"source": "example", "flags": ""}}}
	if _, err := tab.Call(ctx, browser.CallContext{}, []browser.CallStep{{
		Method: "waitForUrl", Args: jsonArgs(lre, map[string]any{"timeout": 200}),
	}}); err == nil || !strings.Contains(err.Error(), "not object") {
		t.Fatalf("waitForUrl(literal) = %v, want the not-object error", err)
	}
	if _, err := tab.Call(ctx, browser.CallContext{}, []browser.CallStep{{
		Method: "route", Args: jsonArgs(lre, map[string]any{"abort": true}),
	}}); err == nil || !strings.Contains(err.Error(), "requires a URL glob string or RegExp") {
		t.Fatalf("route(literal) = %v, want the pattern error", err)
	}
}

// The Python prelude sends ariaSnapshot(None, interactive=True) as [null, {interactive}]:
// the null is an omitted selector and the options stay in the second slot.
func TestOptionalSelectorArgsWithLeadingNull(t *testing.T) {
	raw := func(items ...string) []json.RawMessage {
		out := make([]json.RawMessage, len(items))
		for i, s := range items {
			out[i] = json.RawMessage(s)
		}
		return out
	}
	for _, c := range []struct {
		name     string
		args     []json.RawMessage
		selector string
		hasOpts  bool
	}{
		{"none", nil, "", false},
		{"selector", raw(`"#a"`), "#a", false},
		{"options", raw(`{"interactive":true}`), "", true},
		{"selector and options", raw(`"#a"`, `{"interactive":true}`), "#a", true},
		{"null and options", raw(`null`, `{"interactive":true}`), "", true},
		{"null", raw(`null`), "", false},
	} {
		sel, opts, err := parseOptionalSelectorAndOpts(c.args)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if sel != c.selector || (opts["interactive"] == true) != c.hasOpts {
			t.Errorf("%s: got (%q, %v)", c.name, sel, opts)
		}
	}
}
