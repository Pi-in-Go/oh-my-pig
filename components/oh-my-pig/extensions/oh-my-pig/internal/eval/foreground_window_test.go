package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// v19.8.8 removed `eval.autoBackground.enabled` and
// `eval.autoBackground.thresholdMs`; production no longer reads them. Tests
// written against them keep stubbing those keys through Setting: here they
// drive the test seam that replaces the fixed 60s window, and nothing else.
func init() {
	foregroundWindowForTests = func(ctx sdk.Context) (bool, int, bool) {
		if Setting == nil {
			return false, DefaultAutoBackgroundThresholdMs, true
		}
		enabled, hasEnabled := settingAsBool(Setting(ctx, "eval.autoBackground.enabled"))
		ms, hasMs := settingAsFloat(Setting(ctx, "eval.autoBackground.thresholdMs"))
		if !hasEnabled && !hasMs {
			// Tests that never mention the window run their cells inline, as
			// they did before v19.8.8 made the window unconditional;
			// TestV1988_* below cover the production defaults.
			return false, DefaultAutoBackgroundThresholdMs, true
		}
		window := DefaultAutoBackgroundThresholdMs
		if hasMs {
			window = clampAutoBackgroundThresholdMs(ms)
		}
		return hasEnabled && enabled, window, true
	}
}

// upstream: async/auto-background.ts FOREGROUND_WINDOW_MS, sdk.ts timedPromotion
func TestV1988_EvalSharesTheFixed60sForegroundWindow(t *testing.T) {
	prevSeam, prevSetting := foregroundWindowForTests, Setting
	foregroundWindowForTests = nil
	t.Cleanup(func() { foregroundWindowForTests, Setting = prevSeam, prevSetting })
	// The removed settings no longer change anything.
	Setting = func(_ sdk.Context, key string) any {
		switch key {
		case "eval.autoBackground.enabled":
			return false
		case "eval.autoBackground.thresholdMs":
			return 5
		}
		return nil
	}
	s := readSessionSettings(sdk.Context{})
	if !s.AutoBackgroundEnabled || s.AutoBackgroundThresholdMs != 60_000 {
		t.Fatalf("window = enabled %v, %dms; want enabled, 60000ms", s.AutoBackgroundEnabled, s.AutoBackgroundThresholdMs)
	}
	sec := 30.0
	if got := resolveAutoBackgroundWaitMs(s.AutoBackgroundThresholdMs, &sec); got != 29_000 {
		t.Fatalf("a 30s cell waits %dms in the foreground, want 29000 (1s before its deadline)", got)
	}
	if got := formatEvalBackgroundNotice("eval_1", &sec); got != "[backgrounded as eval_1, deadline 30s total; result arrives as follow-up; never poll]" {
		t.Fatalf("notice = %q", got)
	}
	if got := formatEvalBackgroundNotice("eval_2", nil); got != "[backgrounded as eval_2, no deadline; result arrives as follow-up; never poll]" {
		t.Fatalf("notice = %q", got)
	}
}

// upstream: eval/write-bridge.ts runEvalWrite (the host writes what the
// `write()` helper resolved; malformed requests are refused).
func TestV1988_WriteBridgeWritesAbsolutePathsOnly(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "nested", "note.txt")
	raw, _ := json.Marshal(map[string]any{"path": target, "content": "abc"})
	got, err := dispatchBridgeCall(nil, "__write__", raw)
	if err != nil || got != target {
		t.Fatalf("write = %v, %v", got, err)
	}
	if data, _ := os.ReadFile(target); string(data) != "abc" {
		t.Fatalf("file content = %q", data)
	}
	raw, _ = json.Marshal(map[string]any{"path": "relative.txt", "content": "x"})
	if _, err := dispatchBridgeCall(nil, "__write__", raw); err == nil || err.Error() != "write() bridge expects an absolute path: relative.txt" {
		t.Fatalf("relative path: %v", err)
	}
	raw, _ = json.Marshal(map[string]any{"path": target, "content": 5})
	if _, err := dispatchBridgeCall(nil, "__write__", raw); err == nil || err.Error() != "write() expects a path and string content" {
		t.Fatalf("non-string content: %v", err)
	}
}

// An abort that overtakes its own request is remembered: the request is
// refused and the tool never starts. Without `/v1/cancel` the only abort
// signal was the call's socket closing, which the host notices on its own
// schedule, so a call could start after its caller had aborted it.
func TestBridgeRefusesACallAbortedBeforeItArrived(t *testing.T) {
	b, err := startBridgeServer()
	if err != nil {
		t.Fatal(err)
	}
	defer b.stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	unregister := b.register("s", "r", &bridgeRun{ctx: ctx, sessionID: "s"})
	post := func(path string, body map[string]any) (int, bridgeResponse) {
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, b.url+path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+b.token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out bridgeResponse
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	target := filepath.Join(t.TempDir(), "must-not-exist.txt")
	args := map[string]any{"path": target, "content": "x"}

	if code, out := post("/v1/cancel", map[string]any{"session": "s", "run": "r", "call": "7"}); code != 200 || !out.OK {
		t.Fatalf("cancel = %d %+v", code, out)
	}
	_, out := post("/v1/tool", map[string]any{"session": "s", "run": "r", "name": "__write__", "args": args, "call": "7"})
	if out.OK || out.Error != `bridge call "__write__" aborted by its caller` {
		t.Fatalf("aborted call was not refused: %+v", out)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("the aborted call ran")
	}
	// Another call of the run is unaffected, and the refusal is used up.
	if _, out := post("/v1/tool", map[string]any{"session": "s", "run": "r", "name": "__write__", "args": args, "call": "8"}); !out.OK {
		t.Fatalf("an unrelated call was refused: %+v", out)
	}
	// A cancel needs the bridge token, and leaves nothing behind once the run ends.
	req, _ := http.NewRequest(http.MethodPost, b.url+"/v1/cancel", strings.NewReader(`{"session":"s","run":"r","call":"9"}`))
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("unauthenticated cancel was not refused: %v %v", res, err)
	}
	post("/v1/cancel", map[string]any{"session": "s", "run": "r", "call": "10"})
	unregister()
	b.callMu.Lock()
	left := len(b.aborted)
	b.callMu.Unlock()
	if left != 0 {
		t.Fatalf("%d abort record(s) outlived their run", left)
	}
}
