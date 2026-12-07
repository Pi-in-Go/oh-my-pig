package approval

import (
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestToolInterceptorRulesAndEnabledGate(t *testing.T) {
	prevSession := SessionSetting
	defer func() { SessionSetting = prevSession }()

	var zero sdk.Context
	// Disabled by default -> does not block.
	SessionSetting = func(_ sdk.Context, key string) any {
		if key == "toolInterceptor.enabled" {
			return false
		}
		if key == "toolInterceptor.rules" {
			return []any{map[string]any{"pattern": "rm -rf /", "message": "blocked dangerous rm"}}
		}
		return nil
	}
	if _, blocked := EvaluateToolInterceptor(zero, "bash", map[string]any{"command": "rm -rf /"}); blocked {
		t.Fatalf("expected no block when toolInterceptor.enabled=false")
	}

	// Enabled -> blocks matching tool & pattern, ignores non-matching tool.
	SessionSetting = func(_ sdk.Context, key string) any {
		if key == "toolInterceptor.enabled" {
			return true
		}
		if key == "toolInterceptor.rules" {
			return []any{
				map[string]any{
					"tools":   []any{"bash"},
					"pattern": "drop table",
					"flags":   "i",
					"message": "Use migrations instead of raw DROP TABLE",
				},
			}
		}
		return nil
	}
	msg, blocked := EvaluateToolInterceptor(zero, "bash", map[string]any{"command": "psql -c 'DROP TABLE users'"})
	if !blocked || msg != "Use migrations instead of raw DROP TABLE" {
		t.Fatalf("expected block with message, got blocked=%v msg=%q", blocked, msg)
	}
	if _, blocked := EvaluateToolInterceptor(zero, "read", map[string]any{"path": "drop table.sql"}); blocked {
		t.Fatalf("expected non-matching tool to pass")
	}
}
