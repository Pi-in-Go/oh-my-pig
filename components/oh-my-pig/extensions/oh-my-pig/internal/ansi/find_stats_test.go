package ansi

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// omp v19.8.8: find counts judge requests that ran out of time in
// stats.expired; the card's head names them beside the failed ones.
func TestFindCardNamesFailedAndExpiredRequests(t *testing.T) {
	details := map[string]any{
		"hits":  []any{map[string]any{"rel": "a.go", "contentScore": 0.9, "linesSeen": 10}},
		"stats": map[string]any{"requests": 8, "failed": 1, "expired": 3},
	}
	if got := findRequestWarnings(asMap(details["stats"])); len(got) != 2 || got[0] != "1/8 requests failed" || got[1] != "3/8 requests ran out of time" {
		t.Fatalf("warnings = %q", got)
	}
	if got := findRequestWarnings(map[string]any{"requests": 8, "failed": 0}); got != nil {
		t.Fatalf("a clean find warns: %q", got)
	}

	h := startAnsiTestHost(t, "", nil)
	rid, _ := h.resolveRenderer("find")
	res := sdk.ToolRenderResult{Content: []map[string]any{{"type": "text", "text": "a.go"}}, Details: details}
	v := h.renderToolView(rid, "find-exp", "find", "result", map[string]any{"query": "where"}, &res, false, false, false, 120)
	term := StripANSI(strings.Join(assertTerminalViewInvariants(t, "find-expired", v, 120), "\n"))
	if !strings.Contains(term, "3/8 requests ran out of time") || !strings.Contains(term, "1/8 requests failed") {
		t.Errorf("terminal find card:\n%s", term)
	}

	var ctx sdk.Context
	n, err := nativeFindResult(ctx, sdk.ToolRenderResult{Details: details}, sdk.ToolRenderResultOptions{}, sdk.ToolRenderContext{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(n)
	if !strings.Contains(string(raw), "3/8 requests ran out of time:warning") {
		t.Errorf("native find card: %s", raw)
	}
}
