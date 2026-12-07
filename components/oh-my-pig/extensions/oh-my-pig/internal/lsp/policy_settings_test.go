package lsp

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestWorkspaceDiagnosticsDisabledBySetting(t *testing.T) {
	isolateEnv(t)
	setTestHooks(t, true, "sess-ws-diag-off", map[string]any{
		"lsp.enabled":              true,
		"lsp.workspaceDiagnostics": false,
	})
	var zero sdk.Context
	res, err := executeLspTool(context.Background(), zero, newClientManager(), t.TempDir(), LspParams{
		Action: "diagnostics",
		File:   "*",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(res.Content, "Workspace diagnostics are disabled (lsp.workspaceDiagnostics)") {
		t.Fatalf("unexpected content: %q", res.Content)
	}
}
