package ohmypig

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/extensions/sdk/clihook"
)

// TestCLIHookDispatchesSecretsCommand checks `oh-my-pig secrets rename <old> <new>`
// is served by the CLI hook (omp's `omp secrets` command) against the piglet vault.
func TestCLIHookDispatchesSecretsCommand(t *testing.T) {
	agentDir := t.TempDir()
	t.Setenv("PIG_CODING_AGENT_DIR", agentDir)
	t.Setenv("OMP_AGENT_DIR", t.TempDir())
	hook := clihook.Registered()

	run := func(stdin string, args ...string) (clihook.Result, string, string) {
		var stdout, stderr bytes.Buffer
		res := hook(clihook.Env{
			Args:   args,
			Stdin:  strings.NewReader(stdin),
			Stdout: &stdout,
			Stderr: &stderr,
			Getenv: os.Getenv,
		})
		return res, stdout.String(), stderr.String()
	}

	res, out, errOut := run("value-for-old-name-1", "secrets", "add", "old-name", "--stdin")
	if !res.Handled || res.Exit != 0 || out != "Saved @s:old-name\n" {
		t.Fatalf("add: handled=%v exit=%d out=%q err=%q", res.Handled, res.Exit, out, errOut)
	}
	res, out, errOut = run("", "secrets", "rename", "old-name", "new-name")
	if !res.Handled || res.Exit != 0 || out != "Renamed @s:old-name to @s:new-name\n" {
		t.Fatalf("rename: handled=%v exit=%d out=%q err=%q", res.Handled, res.Exit, out, errOut)
	}
	data, err := os.ReadFile(filepath.Join(agentDir, "user-secrets.json"))
	if err != nil || !strings.Contains(string(data), `"new-name"`) || strings.Contains(string(data), `"old-name"`) {
		t.Fatalf("vault file after rename: %s (%v)", data, err)
	}
	res, _, errOut = run("", "secrets", "rename", "old-name", "x-name")
	if !res.Handled || res.Exit != 1 || !strings.HasPrefix(errOut, "error: Secret to rename was not found.\n") {
		t.Fatalf("rename missing: handled=%v exit=%d err=%q", res.Handled, res.Exit, errOut)
	}
}
