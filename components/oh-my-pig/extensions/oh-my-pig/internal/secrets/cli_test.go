package secrets

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type cliRun struct {
	code           int
	stdout, stderr string
}

func runSecretsCLIForTest(t *testing.T, agentDir, fallbackDir string, stdin string, stdinTTY bool, args ...string) cliRun {
	t.Helper()
	var out, errOut bytes.Buffer
	code := RunCLI(CLIEnv{
		Bin:         "oh-my-pig",
		Args:        args,
		Stdin:       strings.NewReader(stdin),
		StdinTTY:    stdinTTY,
		Stdout:      &out,
		Stderr:      &errOut,
		AgentDir:    agentDir,
		FallbackDir: fallbackDir,
		ReadHidden: func(io.Reader, io.Writer) (string, error) {
			return "hidden-typed-value-77", nil
		},
	})
	return cliRun{code: code, stdout: out.String(), stderr: errOut.String()}
}

// TestSecretsCLIRenameAddListRemove covers `omp secrets rename` end to end on the
// piglet vault: success, not_found, exists, invalid name, and unsafe new names.
// upstream: packages/coding-agent/src/commands/secrets.ts:62-126, secrets/store.ts:140-160
func TestSecretsCLIRenameAddListRemove(t *testing.T) {
	dir := t.TempDir()

	r := runSecretsCLIForTest(t, dir, "", "piped-secret-value-123", false, "add", "My Token!", "--stdin")
	if r.code != 0 || r.stdout != "Saved @s:my-token\n" {
		t.Fatalf("add: code=%d stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
	}
	if r.stderr != "Warning: "+cliUnencryptedNotice+"\n" {
		t.Fatalf("add warning = %q", r.stderr)
	}
	r = runSecretsCLIForTest(t, dir, "", "another-value-456", false, "set", "other", "--stdin")
	if r.code != 0 {
		t.Fatalf("set: %+v", r)
	}

	r = runSecretsCLIForTest(t, dir, "", "", false, "rename", "my-token", "deploy-key")
	if r.code != 0 || r.stdout != "Renamed @s:my-token to @s:deploy-key\n" {
		t.Fatalf("rename: %+v", r)
	}
	v, err := OpenVault(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := v.Get("deploy-key"); !ok || got != "piped-secret-value-123" || v.Has("my-token") {
		t.Fatalf("vault after rename: deploy-key=(%q,%v) my-token=%v", got, ok, v.Has("my-token"))
	}

	cases := []struct {
		name string
		args []string
		msg  string
	}{
		{"not_found", []string{"rename", "missing", "fresh"}, "Secret to rename was not found."},
		{"exists", []string{"rename", "deploy-key", "other"}, "A secret with the new ID already exists."},
		{"invalid new name", []string{"rename", "deploy-key", "!!!"}, "Invalid secret name."},
		{"missing new name", []string{"rename", "deploy-key"}, cliUsage},
		{"unsafe new name", []string{"rename", "deploy-key", "piped-secret-value-123"}, "The new name resembles a secret value. Choose a different name."},
		{"stdin on rename", []string{"rename", "deploy-key", "x", "--stdin"}, cliUsage},
		{"unknown action", []string{"show", "deploy-key"}, cliUsage},
		{"value flag", []string{"add", "x", "--value=abc"}, cliUsage},
		{"rm missing", []string{"rm", "nope"}, "Secret not found."},
	}
	for _, tc := range cases {
		r := runSecretsCLIForTest(t, dir, "", "", false, tc.args...)
		if r.code != 1 {
			t.Fatalf("%s: code=%d, want 1 (stderr=%q)", tc.name, r.code, r.stderr)
		}
		want := "error: " + tc.msg + "\n\nUSAGE\n  $ oh-my-pig secrets [ACTION] [NAME] [NEWNAME] [FLAGS]\n\nRun `oh-my-pig secrets --help` for details.\n"
		if r.stderr != want {
			t.Fatalf("%s: stderr=%q\nwant %q", tc.name, r.stderr, want)
		}
	}

	r = runSecretsCLIForTest(t, dir, "", "", false)
	lines := strings.Split(strings.TrimRight(r.stdout, "\n"), "\n")
	if r.code != 0 || len(lines) != 3 || lines[0] != cliUnencryptedNotice ||
		!strings.HasPrefix(lines[1], "deploy-key\t") || !strings.HasPrefix(lines[2], "other\t") {
		t.Fatalf("list: %+v", r)
	}
	if ts := strings.SplitN(lines[1], "\t", 2)[1]; len(ts) != len("2006-01-02T15:04:05.000Z") || !strings.HasSuffix(ts, "Z") {
		t.Fatalf("list timestamp not ISO millis: %q", ts)
	}

	r = runSecretsCLIForTest(t, dir, "", "", false, "delete", "deploy-key")
	if r.code != 0 || r.stdout != "Removed @s:deploy-key\n" {
		t.Fatalf("delete: %+v", r)
	}
}

func TestSecretsCLIAddInputRules(t *testing.T) {
	dir := t.TempDir()
	// Hidden input needs a TTY; --stdin needs a pipe.
	r := runSecretsCLIForTest(t, dir, "", "v", false, "add", "name")
	if r.code != 1 || !strings.Contains(r.stderr, "Use a terminal for hidden input or pipe the value with --stdin.") {
		t.Fatalf("add without TTY: %+v", r)
	}
	r = runSecretsCLIForTest(t, dir, "", "v", true, "add", "name", "--stdin")
	if r.code != 1 || !strings.Contains(r.stderr, "Use a terminal for hidden input") {
		t.Fatalf("--stdin on TTY: %+v", r)
	}
	r = runSecretsCLIForTest(t, dir, "", "", false, "add", "name", "--stdin")
	if r.code != 1 || !strings.Contains(r.stderr, "A secret value cannot be empty.") {
		t.Fatalf("empty value: %+v", r)
	}
	r = runSecretsCLIForTest(t, dir, "", "abcdefghijklmnop", false, "add", "abcdefghijklmnop", "--stdin")
	if r.code != 1 || !strings.Contains(r.stderr, "The name resembles a secret value. Choose a different name.") {
		t.Fatalf("unsafe name: %+v", r)
	}
	r = runSecretsCLIForTest(t, dir, "", "", true, "add", "typed")
	if r.code != 0 || r.stdout != "Saved @s:typed\n" {
		t.Fatalf("hidden add: %+v", r)
	}
	if v, _ := OpenVault(dir, nil); v == nil || !v.Has("typed") {
		t.Fatal("hidden add did not persist")
	}
	r = runSecretsCLIForTest(t, dir, "", "", false, "--help")
	if r.code != 0 || !strings.Contains(r.stdout, "List, add, remove, or rename encrypted named secrets") {
		t.Fatalf("help: %+v", r)
	}
}

// TestSecretsCLIFallbackVaultIsReadOnly renames a secret that only exists in
// omp's agent dir: the rename lands in the piglet's vault and omp's file is untouched.
func TestSecretsCLIFallbackVaultIsReadOnly(t *testing.T) {
	agentDir := t.TempDir()
	ompDir := t.TempDir()
	ompVault, err := OpenVault(ompDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ompVault.Set("omp-key", "omp-value-0001"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(ompDir, "user-secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := runSecretsCLIForTest(t, agentDir, ompDir, "", false, "rename", "omp-key", "pig-key")
	if r.code != 0 {
		t.Fatalf("rename from fallback: %+v", r)
	}
	after, _ := os.ReadFile(filepath.Join(ompDir, "user-secrets.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("omp's vault file was modified")
	}
	v, _ := OpenVault(agentDir, nil)
	if got, ok := v.Get("pig-key"); !ok || got != "omp-value-0001" {
		t.Fatalf("piglet vault pig-key = (%q, %v)", got, ok)
	}
}

func TestReadMaskedKeys(t *testing.T) {
	read := func(s string) (string, error) { return readMaskedKeys(bufio.NewReader(strings.NewReader(s))) }
	if v, err := read("ab\x7fc\x01d\r"); err != nil || v != "acd" {
		t.Fatalf("backspace/control handling: %q %v", v, err)
	}
	if v, err := read("x\x1b[Ay\n"); err != nil || v != "xy" {
		t.Fatalf("escape sequence swallow: %q %v", v, err)
	}
	for _, in := range []string{"abc\x03", "abc\x04", "abc\x1b", "abc"} {
		if _, err := read(in); !errors.Is(err, errSecretEntryCancelled) {
			t.Fatalf("%q: err=%v, want cancelled", in, err)
		}
	}
}

func TestSecretsCLIStdinLimit(t *testing.T) {
	dir := t.TempDir()
	// Exactly 1 MiB succeeds.
	r := runSecretsCLIForTest(t, dir, "", strings.Repeat("a", 1<<20), false, "add", "big-ok", "--stdin")
	if r.code != 0 || r.stdout != "Saved @s:big-ok\n" {
		t.Fatalf("1 MiB stdin secret: code=%d stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
	}
	// Exceeding 1 MiB fails closed without writing.
	r = runSecretsCLIForTest(t, dir, "", strings.Repeat("a", (1<<20)+1), false, "add", "too-big", "--stdin")
	if r.code != 1 || !strings.Contains(r.stderr, "exceeds 1048576 bytes") {
		t.Fatalf(">1 MiB stdin secret: code=%d stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
	}
	if v, _ := OpenVault(dir, nil); v != nil && v.Has("too-big") {
		t.Fatal("oversized secret should not be stored")
	}
}
