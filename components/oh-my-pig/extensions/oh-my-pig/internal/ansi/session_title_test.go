package ansi

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestMaybeStartAutoTitleSkipsHeadlessContext(t *testing.T) {
	var calls atomic.Int32
	origComplete := CompleteTitleFn
	CompleteTitleFn = func(_ context.Context, _ sdk.Context, _, _, _ map[string]any) (json.RawMessage, error) {
		calls.Add(1)
		return json.RawMessage(`{"content":"<title>Test</title>"}`), nil
	}
	t.Cleanup(func() { CompleteTitleFn = origComplete })

	s := newChromeState()
	s.titleInput = "Read hello.txt and write out.txt."
	// Zero/headless sdk.Context has HasUI() == false; auto-titling must not fire.
	s.maybeStartAutoTitle(sdk.Context{})
	if got := calls.Load(); got != 0 {
		t.Fatalf("expected 0 auto-title completions for headless context, got %d", got)
	}
	if s.titleTried || s.titleInFlight {
		t.Fatalf("expected titleTried/titleInFlight false for headless context, got tried=%v inFlight=%v", s.titleTried, s.titleInFlight)
	}
}
