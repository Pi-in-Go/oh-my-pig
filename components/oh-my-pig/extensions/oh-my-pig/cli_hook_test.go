package ohmypig

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ompsession"
)

const hookOmpSession = `{"type":"title","v":1,"title":"T"}
{"type":"session","version":3,"id":"sess-1","timestamp":"2026-11-25T09:00:00Z","cwd":"/p"}
{"type":"message","id":"e1","parentId":null,"timestamp":"t","message":{"role":"user","content":"hi"}}
`

// hookFixture is a home with one omp session of the project at cwd, and the PiG session directory of that project.
func hookFixture(t *testing.T) (home, cwd, src, sessionDir string, getenv func(string) string) {
	t.Helper()
	home = t.TempDir()
	cwd = filepath.Join(home, "proj")
	srcDir := ompsession.SourceDirs(home, cwd)[0]
	if err := os.MkdirAll(srcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	src = filepath.Join(srcDir, "a_sess-1.jsonl")
	if err := os.WriteFile(src, []byte(hookOmpSession), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv = func(string) string { return "" }
	sessionDir, err := ompsession.PigSessionDir("", home, cwd, getenv)
	if err != nil {
		t.Fatal(err)
	}
	return home, cwd, src, sessionDir, getenv
}

func sessionFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".jsonl") {
			names = append(names, entry.Name())
		}
	}
	return names
}

func TestCommandLinesThatResumeFindTheProjectsOmpSessions(t *testing.T) {
	for _, args := range [][]string{{"--resume"}, {"-r"}, {"--continue"}, {"-c", "-p", "go on"}, {"--session", "sess-1"}} {
		home, cwd, _, sessionDir, getenv := hookFixture(t)
		var stderr bytes.Buffer
		got := importOmpSessions(args, home, cwd, getenv, &stderr)
		if !slices.Equal(got, args) {
			t.Errorf("%v: PiG parses %v", args, got)
		}
		if files := sessionFiles(t, sessionDir); !slices.Equal(files, []string{"a_sess-1-omp.jsonl"}) {
			t.Errorf("%v: session directory holds %v (stderr %q)", args, files, stderr.String())
		}
	}
}

func TestCommandLinesThatStartANewSessionReadNothing(t *testing.T) {
	for _, args := range [][]string{nil, {"-p", "hello"}, {"--continue", "--no-session"}, {"--model", "x"}} {
		home, cwd, _, sessionDir, getenv := hookFixture(t)
		var stderr bytes.Buffer
		if got := importOmpSessions(args, home, cwd, getenv, &stderr); !slices.Equal(got, args) {
			t.Errorf("%v: PiG parses %v", args, got)
		}
		if files := sessionFiles(t, sessionDir); len(files) != 0 || stderr.Len() != 0 {
			t.Errorf("%v: session directory holds %v, stderr %q", args, files, stderr.String())
		}
	}
}

func TestAnOmpSessionFileNamedOnTheCommandLineIsOpenedAsItsTranslation(t *testing.T) {
	home, cwd, src, sessionDir, getenv := hookFixture(t)
	other := filepath.Join(home, "elsewhere.jsonl")
	if err := os.WriteFile(other, []byte(hookOmpSession), 0o600); err != nil {
		t.Fatal(err)
	}
	pig := filepath.Join(home, "pig.jsonl")
	if err := os.WriteFile(pig, []byte(`{"type":"session","version":3,"id":"p","timestamp":"t","cwd":"/p"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	for _, tc := range []struct{ arg, want string }{
		{src, filepath.Join(sessionDir, "a_sess-1-omp.jsonl")},
		{"~/elsewhere.jsonl", filepath.Join(sessionDir, "elsewhere-omp.jsonl")},
		{pig, pig},           // a PiG session is PiG's to open
		{"sess-1", "sess-1"}, // an id is PiG's to resolve
		{"missing.jsonl", "missing.jsonl"},
	} {
		got := importOmpSessions([]string{"--fork", tc.arg, "-p", "x"}, home, cwd, getenv, &stderr)
		if want := []string{"--fork", tc.want, "-p", "x"}; !slices.Equal(got, want) {
			t.Errorf("--fork %s: PiG parses %v, want %v", tc.arg, got, want)
		}
	}
	// --session-dir names where PiG looks, so the translations go there.
	custom := filepath.Join(home, "custom")
	got := importOmpSessions([]string{"--session-dir", custom, "--session", src}, home, cwd, getenv, &stderr)
	if want := filepath.Join(custom, "a_sess-1-omp.jsonl"); got[3] != want {
		t.Errorf("--session-dir: PiG opens %s, want %s", got[3], want)
	}
}

func TestImportOmpSessionsRespectsHarnessDiscoveryDisabled(t *testing.T) {
	for _, toggleEnv := range []string{"PIG_DISABLE_HARNESS_DISCOVERY", "OMP_DISABLE_DROPIN"} {
		t.Run(toggleEnv, func(t *testing.T) {
			home, cwd, _, sessionDir, _ := hookFixture(t)
			var stderr bytes.Buffer
			getenv := func(k string) string {
				if k == toggleEnv {
					return "1"
				}
				return ""
			}
			args := []string{"--continue"}
			got := importOmpSessions(args, home, cwd, getenv, &stderr)
			if !slices.Equal(got, args) {
				t.Fatalf("args changed under %s=1: got %v, want %v", toggleEnv, got, args)
			}
			if files := sessionFiles(t, sessionDir); len(files) != 0 {
				t.Fatalf("expected zero imported omp sessions under %s=1, got %v", toggleEnv, files)
			}
			if stderr.Len() != 0 {
				t.Fatalf("expected empty stderr under %s=1, got %q", toggleEnv, stderr.String())
			}
		})
	}
}

func TestApplyStartupCwdHomeRedirectAndFlags(t *testing.T) {
	home := t.TempDir()
	homeTmp := filepath.Join(home, "tmp")
	if err := os.MkdirAll(homeTmp, 0o755); err != nil {
		t.Fatal(err)
	}

	var chdirTarget string
	fakeChdir := func(dir string) error {
		chdirTarget = dir
		return nil
	}

	// 1. Launched in $HOME -> switches to ~/tmp silently.
	args, nextCwd, err := applyStartupCwd([]string{"-ne"}, home, home, fakeChdir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if chdirTarget != homeTmp || nextCwd != homeTmp {
		t.Fatalf("chdir=%q nextCwd=%q, want %q", chdirTarget, nextCwd, homeTmp)
	}
	if !slices.Equal(args, []string{"-ne"}) {
		t.Fatalf("args = %v, want [-ne]", args)
	}

	// 2. --allow-home suppresses redirect and strips flag.
	chdirTarget = ""
	args, nextCwd, err = applyStartupCwd([]string{"--allow-home", "-ne"}, home, home, fakeChdir)
	if err != nil || chdirTarget != "" || nextCwd != home {
		t.Fatalf("--allow-home: chdir=%q nextCwd=%q err=%v", chdirTarget, nextCwd, err)
	}
	if !slices.Equal(args, []string{"-ne"}) {
		t.Fatalf("--allow-home stripped args = %v, want [-ne]", args)
	}

	// 3. --cwd overrides target and strips flag.
	chdirTarget = ""
	sub := filepath.Join(home, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	args, _, err = applyStartupCwd([]string{"--cwd", sub, "-ne"}, home, home, fakeChdir)
	if err != nil || chdirTarget != sub {
		t.Fatalf("--cwd: chdir=%q err=%v", chdirTarget, err)
	}
	if !slices.Equal(args, []string{"-ne"}) {
		t.Fatalf("--cwd stripped args = %v, want [-ne]", args)
	}

	// 4. Non-home cwd is left untouched.
	chdirTarget = ""
	_, nextCwd, err = applyStartupCwd([]string{"-ne"}, home, sub, fakeChdir)
	if err != nil || chdirTarget != "" || nextCwd != sub {
		t.Fatalf("non-home cwd: chdir=%q nextCwd=%q err=%v", chdirTarget, nextCwd, err)
	}
}

func TestParseOutputSchemaFlags(t *testing.T) {
	dir := t.TempDir()
	schemaFile := filepath.Join(dir, "schema.json")
	if err := os.WriteFile(schemaFile, []byte(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Default (no --output-schema): passthrough unchanged.
	outArgs, cfg, err := parseOutputSchemaFlags([]string{"-p", "hello"}, dir)
	if err != nil || cfg != nil || !slices.Equal(outArgs, []string{"-p", "hello"}) {
		t.Fatalf("no flag: outArgs=%v cfg=%+v err=%v", outArgs, cfg, err)
	}

	// Inline JSON schema + default strict mode.
	outArgs, cfg, err = parseOutputSchemaFlags([]string{"-p", "--output-schema", `{"type":"object","properties":{"n":{"type":"number"}},"required":["n"]}`, "hi"}, dir)
	if err != nil {
		t.Fatalf("inline schema failed: %v", err)
	}
	if !slices.Equal(outArgs, []string{"-p", "hi"}) {
		t.Fatalf("stripped args = %v, want [-p hi]", outArgs)
	}
	if cfg == nil || !cfg.Enabled || cfg.Mode != "strict" || cfg.PrintMode != "text" {
		t.Fatalf("cfg = %+v", cfg)
	}

	// File path + --output-schema-mode=permissive + --mode json.
	outArgs, cfg, err = parseOutputSchemaFlags([]string{"--mode", "json", "--output-schema=schema.json", "--output-schema-mode=permissive", "hi"}, dir)
	if err != nil {
		t.Fatalf("file schema failed: %v", err)
	}
	if !slices.Equal(outArgs, []string{"--mode", "json", "hi"}) {
		t.Fatalf("stripped args = %v, want [--mode json hi]", outArgs)
	}
	if cfg.Mode != "permissive" || cfg.PrintMode != "json" {
		t.Fatalf("cfg = %+v", cfg)
	}

	// Usage / validation errors (must fail before session launch).
	errCases := []struct {
		name string
		args []string
		want string
	}{
		{"mode without schema", []string{"-p", "--output-schema-mode", "strict", "hi"}, "--output-schema-mode requires --output-schema"},
		{"invalid mode", []string{"-p", "--output-schema", `{"type":"string"}`, "--output-schema-mode", "loose"}, "Invalid --output-schema-mode"},
		{"interactive rejected", []string{"--output-schema", `{"type":"string"}`}, "requires a headless run"},
		{"rpc rejected", []string{"--mode", "rpc", "--output-schema", `{"type":"string"}`}, "requires a headless run"},
		{"bare resume rejected", []string{"-p", "--resume", "--output-schema", `{"type":"string"}`}, "cannot open the session picker"},
		{"missing file", []string{"-p", "--output-schema", "missing.json", "hi"}, "cannot read"},
		{"invalid json", []string{"-p", "--output-schema", "{bad", "hi"}, "invalid JSON"},
		{"unconstrained empty", []string{"-p", "--output-schema", "{}", "hi"}, "does not constrain"},
		{"invalid schema type", []string{"-p", "--output-schema", `{"type":"bogus"}`, "hi"}, "invalid output schema"},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := parseOutputSchemaFlags(tc.args, dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}
}
