package approval

import (
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// A tool command run by a job whose starting call has returned must not open
// a prompt: it is refused with omp's text. Allow policies still let it run,
// and a call made while its caller is still running is unaffected.
func TestToolCommandOfAReturnedCallCannotAsk(t *testing.T) {
	saveApprovalGlobals(t)
	policy := ""
	Setting = func(_ sdk.Context, key string) any {
		switch key {
		case "tools.approvalMode":
			return "always-ask"
		case "tools.approval.write":
			if policy != "" {
				return policy
			}
		}
		return nil
	}
	SessionSetting = Setting
	call := func(id string, extra map[string]any) (map[string]any, error) {
		event := map[string]any{
			"toolName":   "write",
			"toolCallId": id,
			"input":      map[string]any{"path": "notes.txt", "content": "x"},
		}
		for k, v := range extra {
			event[k] = v
		}
		res, err := HandleToolCallVeto(sdk.Context{}, event)
		m, _ := res.(map[string]any)
		return m, err
	}
	want := "Tool \"write\" requires approval, but a background job cannot ask once the call that started it has returned; run it in a call that waits for it, or allow the tool (`tools.approval`)."

	// The caller is still running: the ordinary (here headless) answer.
	live, err := call("call-live/1", nil)
	if err != nil || live == nil || live["block"] != true {
		t.Fatalf("live caller: %#v %v", live, err)
	}
	if reason, _ := live["reason"].(string); strings.Contains(reason, "background job") {
		t.Fatalf("a call under a running caller was treated as a background job: %q", reason)
	}

	MarkCallReturned("call-done")
	for _, id := range []string{"call-done/1", "call-done/3/2"} {
		got, err := call(id, nil)
		if err != nil || got == nil || got["block"] != true || got["reason"] != want {
			t.Fatalf("%s: got %#v, want block with %q", id, got, want)
		}
	}
	if got, _ := call("other-id", map[string]any{"parentToolCallId": "call-done"}); got == nil || got["reason"] != want {
		t.Fatalf("parentToolCallId: got %#v", got)
	}
	// A sibling id that merely starts with the same text is another call.
	if got, _ := call("call-done-2/1", nil); got != nil && got["reason"] == want {
		t.Fatalf("call-done-2/1 was taken for a child of call-done")
	}
	// The returned call itself is not its own child.
	if got, _ := call("call-done", nil); got != nil && got["reason"] == want {
		t.Fatalf("the call itself was refused as a background job")
	}

	// An allow policy needs no prompt, so the job's command runs.
	policy = "allow"
	if got, err := call("call-done/4", nil); err != nil || got != nil {
		t.Fatalf("allowed tool under a returned call: %#v %v", got, err)
	}
	// A deny stays a deny, with its own text.
	policy = "deny"
	if got, _ := call("call-done/5", nil); got == nil || got["block"] != true || got["reason"] == want {
		t.Fatalf("denied tool under a returned call: %#v", got)
	}
}
