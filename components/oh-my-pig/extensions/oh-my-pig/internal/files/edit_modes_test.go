package files

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestEditModesReplacePatchApplyPatchSloppy(t *testing.T) {
	dir := t.TempDir()
	var zero sdk.Context

	// 1. replace mode
	f1 := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(f1, []byte("hello world\nhello again\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := executeEditDispatch(zero, nil, dir, map[string]any{
		"path":        "hello.txt",
		"old_string":  "hello",
		"new_string":  "hi",
		"replace_all": true,
	})
	if err != nil || res.IsError {
		t.Fatalf("replace failed: res=%+v err=%v", res, err)
	}
	got, _ := os.ReadFile(f1)
	if string(got) != "hi world\nhi again\n" {
		t.Fatalf("replace content = %q", string(got))
	}

	// 2. patch mode (create + update + rename)
	res, err = executeEditDispatch(zero, nil, dir, map[string]any{
		"path": "src.txt",
		"edits": []any{
			map[string]any{"op": "create", "diff": "+alpha\n+beta\n"},
			map[string]any{"op": "update", "rename": "dst.txt", "diff": "@@\n alpha\n-beta\n+gamma\n"},
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("patch failed: res=%+v err=%v", res, err)
	}
	got, err = os.ReadFile(filepath.Join(dir, "dst.txt"))
	if err != nil || string(got) != "alpha\ngamma\n" {
		t.Fatalf("patch dst.txt = %q, err=%v", string(got), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "src.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected src.txt removed after rename")
	}

	// 3. apply_patch mode
	patchInput := strings.Join([]string{
		"*** Begin Patch",
		"*** Add File: added.txt",
		"+line one",
		"+line two",
		"*** Update File: dst.txt",
		"@@",
		" alpha",
		"-gamma",
		"+delta",
		"*** Delete File: hello.txt",
		"*** End Patch",
	}, "\n")
	res, err = executeEditDispatch(zero, nil, dir, map[string]any{"input": patchInput})
	if err != nil || res.IsError {
		t.Fatalf("apply_patch failed: res=%+v err=%v", res, err)
	}
	gotAdded, _ := os.ReadFile(filepath.Join(dir, "added.txt"))
	if string(gotAdded) != "line one\nline two" {
		t.Fatalf("added.txt = %q", string(gotAdded))
	}
	gotDst, _ := os.ReadFile(filepath.Join(dir, "dst.txt"))
	if string(gotDst) != "alpha\ndelta\n" {
		t.Fatalf("dst.txt = %q", string(gotDst))
	}
	if _, err := os.Stat(f1); !os.IsNotExist(err) {
		t.Fatalf("expected hello.txt deleted")
	}

	// 4. sloppy / magic mode
	prevSetting := Setting
	Setting = func(_ sdk.Context, key string) any {
		if key == "edit.mode" {
			return "magic"
		}
		return nil
	}
	defer func() { Setting = prevSetting }()

	sloppyInput := "dst.txt\n<<<<<<< SEARCH\nalpha\ndelta\n=======\nalpha\nomega\n>>>>>>> REPLACE\n"
	res, err = executeEditDispatch(zero, nil, dir, map[string]any{"input": sloppyInput})
	if err != nil || res.IsError {
		t.Fatalf("sloppy edit failed: res=%+v err=%v", res, err)
	}
	gotDst, _ = os.ReadFile(filepath.Join(dir, "dst.txt"))
	if string(gotDst) != "alpha\nomega\n" {
		t.Fatalf("sloppy dst.txt = %q", string(gotDst))
	}

	// Under sloppy, conflict markers in a Find are file text, not a
	// SEARCH/REPLACE block.
	Setting = func(_ sdk.Context, key string) any {
		if key == "edit.mode" {
			return "sloppy"
		}
		return nil
	}
	conflicted := filepath.Join(dir, "conflict.txt")
	if err := os.WriteFile(conflicted, []byte("<<<<<<< ours\na\n=======\nb\n>>>>>>> theirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = executeEditDispatch(zero, nil, dir, map[string]any{
		"input": "@@:open conflict.txt\n@@:find\n<<<<<<< ours\na\n=======\nb\n>>>>>>> theirs\n@@:rep\nb\n",
	})
	if err != nil || res.IsError {
		t.Fatalf("sloppy conflict resolution failed: res=%+v err=%v", res, err)
	}
	if got, _ := os.ReadFile(conflicted); string(got) != "b\n" {
		t.Fatalf("conflict.txt = %q", string(got))
	}

	// Verify dynamic schema shapes.
	if props, _ := EditSchemaForMode("replace")["properties"].(map[string]any); props["old_string"] == nil {
		t.Fatalf("replace schema missing old_string")
	}
	if props, _ := EditSchemaForMode("patch")["properties"].(map[string]any); props["edits"] == nil {
		t.Fatalf("patch schema missing edits")
	}
}

func TestReportIssueToolPersistsGrievance(t *testing.T) {
	dir := t.TempDir()
	prev := ReportIssueDir
	ReportIssueDir = func() string { return dir }
	defer func() { ReportIssueDir = prev }()

	var zero sdk.Context
	res, err := executeReportIssue(zero, map[string]any{
		"report": "grep: skipped matching line in symlinked file",
	})
	if err != nil {
		t.Fatalf("executeReportIssue: %v", err)
	}
	if res.Content != "Noted, thanks!" {
		t.Fatalf("content = %q, want Noted, thanks!", res.Content)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "grievances.jsonl"))
	if err != nil {
		t.Fatalf("grievances.jsonl not written: %v", err)
	}
	var rec GrievanceRecord
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &rec); err != nil {
		t.Fatalf("invalid jsonl: %v", err)
	}
	if rec.Tool != "grep" || !strings.Contains(rec.Report, "symlinked") {
		t.Fatalf("unexpected grievance record: %+v", rec)
	}
}

func TestReadSQLiteReader(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not on PATH")
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.sqlite")
	cmd := exec.Command("sqlite3", dbPath, "CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT); INSERT INTO items VALUES (1, 'alpha'), (2, 'beta');")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create sqlite db: %v (%s)", err, string(out))
	}
	fi, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	res, err := readSQLiteFile(context.Background(), dbPath, "test.sqlite", "", fi.Size(), nil)
	if err != nil {
		t.Fatalf("readSQLiteFile schema: %v", err)
	}
	if !strings.Contains(res.Content, "CREATE TABLE items") {
		t.Fatalf("expected CREATE TABLE items in schema output, got:\n%s", res.Content)
	}
	res2, err := readSQLiteFile(context.Background(), dbPath, "test.sqlite", ":items", fi.Size(), nil)
	if err != nil {
		t.Fatalf("readSQLiteFile table: %v", err)
	}
	if !strings.Contains(res2.Content, "alpha") || !strings.Contains(res2.Content, "beta") {
		t.Fatalf("expected rows in table output, got:\n%s", res2.Content)
	}
}

// A URL is not a local path: created as one it would become a file under
// `<cwd>/<scheme>:/`. omp refuses remote creates even behind an indented or
// wrapped header; the port refuses every URL target in these modes.
// upstream: packages/coding-agent/test/edit-remote-url.test.ts
func TestEditPathModesRefuseURLTargets(t *testing.T) {
	dir := t.TempDir()
	var zero sdk.Context
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inputs := []map[string]any{
		{"input": "*** Begin Patch\n*** Add File: ssh://host/tmp/x.txt\n+pwned\n*** End Patch"},
		// Indented first header, as the parser trims it.
		{"input": "*** Begin Patch\n  *** Add File: ssh://host/tmp/x.txt\n+pwned\n*** End Patch"},
		// Trailing carriage return and whitespace on the path.
		{"input": "*** Begin Patch\n*** Add File: ssh://host/tmp/x.txt \r\n+pwned\n*** End Patch"},
		// A later URL target must not let an earlier local write land.
		{"input": "*** Begin Patch\n*** Add File: early.txt\n+early\n*** Delete File: ssh://host/tmp/x.txt\n*** End Patch"},
		{"input": "*** Begin Patch\n*** Update File: keep.txt\n*** Move to: ssh://host/tmp/x.txt\n@@\n-keep\n+moved\n*** End Patch"},
		{"path": "ssh://host/tmp/x.txt", "edits": []any{map[string]any{"op": "create", "diff": "pwned\n"}}},
		{"path": "keep.txt", "edits": []any{map[string]any{"op": "update", "rename": "ssh://host/tmp/x.txt", "diff": "@@\n-keep\n+moved\n"}}},
		{"path": "ssh://host/tmp/x.txt", "old_string": "a", "new_string": "b"},
	}
	for _, params := range inputs {
		res, err := executeEditDispatch(zero, nil, dir, params)
		if err != nil || !res.IsError || !strings.Contains(res.Content, "not URLs") {
			t.Fatalf("%v: want URL refusal, got err=%v res=%+v", params, err, res)
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 1 || entries[0].Name() != "keep.txt" {
			t.Fatalf("%v: wrote into the workspace: %v", params, entries)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "keep.txt")); string(got) != "keep\n" {
			t.Fatalf("%v: keep.txt = %q", params, got)
		}
	}
	// An indented header-shaped row inside an update stays a context line.
	if err := os.WriteFile(filepath.Join(dir, "doc.txt"), []byte("intro\n  *** Add File: ssh://host/x\nold\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := executeEditDispatch(zero, nil, dir, map[string]any{
		"input": "*** Begin Patch\n*** Update File: doc.txt\n@@\n intro\n   *** Add File: ssh://host/x\n-old\n+new\n*** End Patch",
	})
	if err != nil || res.IsError {
		t.Fatalf("context row read as a header: err=%v res=%+v", err, res)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "doc.txt")); string(got) != "intro\n  *** Add File: ssh://host/x\nnew\n" {
		t.Fatalf("doc.txt = %q", got)
	}
}
