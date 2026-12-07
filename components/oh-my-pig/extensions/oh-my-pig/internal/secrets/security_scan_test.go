package secrets

import (
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestSecurityScanLifecycleAndGating(t *testing.T) {
	prev := Setting
	defer func() { Setting = prev }()

	var zero sdk.Context
	// Disabled by default.
	Setting = func(_ sdk.Context, key string) any { return false }
	if _, err := executeSecurityScan(zero, map[string]any{"action": "preflight"}); err == nil || !strings.Contains(err.Error(), "Security is disabled") {
		t.Fatalf("expected disabled error, got %v", err)
	}

	// Enable security.enabled.
	Setting = func(_ sdk.Context, key string) any {
		if key == "security.enabled" {
			return true
		}
		return nil
	}

	// scoped_path requires include_paths.
	if _, err := executeSecurityScan(zero, map[string]any{"action": "preflight", "target_kind": "scoped_path"}); err == nil {
		t.Fatalf("expected error for scoped_path without include_paths")
	}
	// ref_diff requires base_revision and head_revision.
	if _, err := executeSecurityScan(zero, map[string]any{"action": "preflight", "target_kind": "ref_diff"}); err == nil {
		t.Fatalf("expected error for ref_diff without revisions")
	}

	// Full preflight -> start -> status -> validate -> cancel lifecycle.
	pre, err := executeSecurityScan(zero, map[string]any{"action": "preflight", "target_kind": "repository"})
	if err != nil {
		t.Fatalf("preflight: %v", err)
	}
	det := pre.Details.(map[string]any)
	planID := det["plan"].(map[string]any)["id"].(string)
	if !strings.HasPrefix(planID, "secplan_") {
		t.Fatalf("unexpected planID %q", planID)
	}

	started, err := executeSecurityScan(zero, map[string]any{"action": "start", "plan_id": planID})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	op := started.Details.(map[string]any)["operation"].(*SecurityOperation)
	if !strings.HasPrefix(op.OperationID, "secop_") || !strings.HasPrefix(op.ScanID, "secscan_") {
		t.Fatalf("unexpected op=%+v", op)
	}

	st, err := executeSecurityScan(zero, map[string]any{"action": "status", "operation_id": op.OperationID})
	if err != nil || !strings.Contains(st.Content, "running") {
		t.Fatalf("status: res=%+v err=%v", st, err)
	}

	val, err := executeSecurityScan(zero, map[string]any{
		"action":             "validate",
		"scan_id":            op.ScanID,
		"finding_id":         "f-1",
		"validation_status":  "validated",
		"validation_summary": "confirmed",
		"validation_evidence": []any{
			map[string]any{"label": "poc", "explanation": "repro"},
		},
	})
	if err != nil || !strings.Contains(val.Content, "validated") {
		t.Fatalf("validate: res=%+v err=%v", val, err)
	}

	canc, err := executeSecurityScan(zero, map[string]any{"action": "cancel", "operation_id": op.OperationID})
	if err != nil || !strings.Contains(canc.Content, "Cancellation requested") {
		t.Fatalf("cancel: res=%+v err=%v", canc, err)
	}
}
