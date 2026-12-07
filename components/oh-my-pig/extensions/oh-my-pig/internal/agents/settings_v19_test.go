package agents

import (
	"testing"
	"time"
)

func TestParseWaitIdleTimeoutAndMaxEffortByModel(t *testing.T) {
	if mode, dur := parseWaitIdleTimeout("ladder"); mode != "ladder" || dur != 0 {
		t.Fatalf("ladder: mode=%q dur=%v", mode, dur)
	}
	if mode, dur := parseWaitIdleTimeout("none"); mode != "none" || dur != 0 {
		t.Fatalf("none: mode=%q dur=%v", mode, dur)
	}
	if mode, dur := parseWaitIdleTimeout("90s"); mode != "duration" || dur != 90*time.Second {
		t.Fatalf("90s: mode=%q dur=%v", mode, dur)
	}
	if mode, dur := parseWaitIdleTimeout("1h30m"); mode != "duration" || dur != 90*time.Minute {
		t.Fatalf("1h30m: mode=%q dur=%v", mode, dur)
	}

	cfg := Config{
		MaxEffort: "max",
		MaxEffortByModel: map[string]string{
			"anthropic/claude-sonnet-4-5": "medium",
			"openai/*":                    "high",
		},
	}
	if got := ResolveMaxEffortForModel(cfg, map[string]any{"provider": "anthropic", "id": "claude-sonnet-4-5"}); got != "medium" {
		t.Fatalf("exact provider/id = %q, want medium", got)
	}
	if got := ResolveMaxEffortForModel(cfg, map[string]any{"provider": "openai", "id": "gpt-5"}); got != "high" {
		t.Fatalf("provider/* = %q, want high", got)
	}
	if got := ResolveMaxEffortForModel(cfg, map[string]any{"provider": "google", "id": "gemini-2.5-pro"}); got != "max" {
		t.Fatalf("fallback = %q, want max", got)
	}
}
