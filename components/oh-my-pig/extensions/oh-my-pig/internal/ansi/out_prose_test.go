package ansi

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// omp v19.8.8 removed the out:// reply channel, and with it the prose
// drawing. A session written before still holds such writes: they draw as an
// ordinary write card that shows the text.
func TestOldOutWriteDrawsAsAWriteCard(t *testing.T) {
	h := startAnsiTestHost(t, t.TempDir(), nil)
	rid, _ := h.resolveRenderer("write")
	if rid == "" {
		t.Fatal("write renderer not registered")
	}
	args := map[string]any{"path": "out://", "content": "## Progress Update\n\n- Built step 1\n- Running step 2\n"}
	res := sdk.ToolRenderResult{
		Content: []map[string]any{{"type": "text", "text": "Shown to the user."}},
		Details: map[string]any{"touchesNoFiles": true},
	}
	for _, phase := range []string{"call", "result"} {
		var r *sdk.ToolRenderResult
		if phase == "result" {
			r = &res
		}
		v := h.renderToolView(rid, "out-"+phase, "write", phase, args, r, false, true, phase == "call", 100)
		joined := StripANSI(strings.Join(assertTerminalViewInvariants(t, "out-"+phase, v, 100), "\n"))
		for _, want := range []string{"Write", "out://", "Progress Update", "Running step 2"} {
			if !strings.Contains(joined, want) {
				t.Errorf("%s: an old out:// write lacks %q:\n%s", phase, want, joined)
			}
		}
	}

	var ctx sdk.Context
	for phase, build := range map[string]func() (any, error){
		"call": func() (any, error) { return nativeWriteCall(ctx, args, sdk.ToolRenderContext{}, 0) },
		"result": func() (any, error) {
			return nativeWriteResult(ctx, res, sdk.ToolRenderResultOptions{}, sdk.ToolRenderContext{Args: args}, 0)
		},
	} {
		n, err := build()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(n)
		if strings.Contains(string(raw), "omp.assistant") || !strings.Contains(string(raw), "omp.tool.write") || !strings.Contains(string(raw), "Running step 2") {
			t.Errorf("native %s for an old out:// write: %s", phase, raw)
		}
	}
}
