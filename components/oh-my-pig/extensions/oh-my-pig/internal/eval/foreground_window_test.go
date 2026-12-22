package eval

import (
	"encoding/json"
	"os"
	"path/filepath"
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
