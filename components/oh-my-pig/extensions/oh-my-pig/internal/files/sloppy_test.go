package files

import (
	"fmt"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

)

func withSloppyEditMode(t *testing.T) {
	t.Helper()
	prev := Setting
	Setting = func(_ sdk.Context, key string) any {
		if key == "edit.mode" {
			return "sloppy"
		}
		return nil
	}
	t.Cleanup(func() { Setting = prev })
}

func TestSloppyDispatchOperationsAndFormatting(t *testing.T) {
	withSloppyEditMode(t)
	dir := t.TempDir()
	var zero sdk.Context

	// 1. Insert Before and Insert After preserving EOF newline conventions.
	aPath := filepath.Join(dir, "a.ts")
	if err := os.WriteFile(aPath, []byte("function old() {\n  old();\n}\nnew();\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	input := strings.Join([]string{
		"@@:open a.ts",
		"@@:find",
		"  old();",
		"@@:before",
		"  before();",
		"@@:find",
		"new();",
		"@@:after",
		"after();",
	}, "\n")
	res, err := executeEditDispatch(zero, nil, dir, map[string]any{"input": input})
	if err != nil || res.IsError {
		t.Fatalf("sloppy insert before/after failed: err=%v res=%+v", err, res)
	}
	gotA, _ := os.ReadFile(aPath)
	wantA := "function old() {\n  before();\n  old();\n}\nnew();\nafter();\n"
	if string(gotA) != wantA {
		t.Fatalf("a.ts =\n%q\nwant:\n%q", string(gotA), wantA)
	}

	// 2. Insert After without trailing EOF newline preserves no-trailing-newline.
	noEOF := filepath.Join(dir, "noeof.txt")
	if err := os.WriteFile(noEOF, []byte("first\nsecond"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = executeEditDispatch(zero, nil, dir, map[string]any{
		"input": "@@:open noeof.txt\n@@:find\nsecond\n@@:after\nthird",
	})
	if err != nil || res.IsError {
		t.Fatalf("sloppy noeof after failed: err=%v res=%+v", err, res)
	}
	gotNoEOF, _ := os.ReadFile(noEOF)
	if string(gotNoEOF) != "first\nsecond\nthird" {
		t.Fatalf("noeof.txt = %q", string(gotNoEOF))
	}

	// 3. @@:repn rewrites all matches, backslash-escaped headers stay literal,
	//    repeated @@:open coalesces, and *** End Patch terminates cleanly.
	bPath := filepath.Join(dir, "b.txt")
	if err := os.WriteFile(bPath, []byte("tag\n@@:find\nmid\ntag\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repnInput := strings.Join([]string{
		"@@:open b.txt",
		"@@:find",
		"tag",
		"@@:repn",
		"TAG",
		"@@:open b.txt",
		"@@:find",
		`\@@:find`,
		"@@:rep",
		`\@@:rep`,
		"*** End Patch",
	}, "\n")
	res, err = executeEditDispatch(zero, nil, dir, map[string]any{"input": repnInput})
	if err != nil || res.IsError {
		t.Fatalf("sloppy repn/escape failed: err=%v res=%+v", err, res)
	}
	gotB, _ := os.ReadFile(bPath)
	if string(gotB) != "TAG\n@@:rep\nmid\nTAG\n" {
		t.Fatalf("b.txt = %q", string(gotB))
	}
}

// upstream: crates/edit/tests/sloppy_parse.rs (retired_actions_are_not_recovered_on_any_target_spelling, malformed_raw_pairs_never_commit_an_earlier_file)
func TestSloppyDispatchRetiredActionsAndAtomicity(t *testing.T) {
	withSloppyEditMode(t)
	dir := t.TempDir()
	var zero sdk.Context

	aPath := filepath.Join(dir, "a.ts")
	aAllPath := filepath.Join(dir, "a.ts all")
	origA := "function old() {\n  old();\n}\nnew();\n"
	origAll := "old();\n"
	if err := os.WriteFile(aPath, []byte(origA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(aAllPath, []byte(origAll), 0o644); err != nil {
		t.Fatal(err)
	}

	headers := []string{"*** Edit File:", "*** Update File:", "@@:open"}
	retiredOps := []string{
		"*** Find\nold();\n*** Replace\nchanged();",
		"*** Find all\nold();\n*** Replace\nnew();",
		"*** Find all\nold();\n*** Insert After\nnew();",
		"*** Find\nold();\n*** Cut\n*** Find\nnew();\n*** Paste Before",
		"*** Find\nold();\n*** Paste After",
		"*** Replace Block: function old(\nfunction new() {}",
		"*** Delete Block: function old(",
		"*** Cut Block: function old(\n*** Paste After Block: new();",
		"*** Insert Before Block: function old(\nadded();",
		"*** Insert After Block: function old(\nadded();",
	}
	for _, hdr := range headers {
		for _, op := range retiredOps {
			input := fmt.Sprintf("%s a.ts\n%s", hdr, op)
			res, err := executeEditDispatch(zero, nil, dir, map[string]any{"input": input})
			if err == nil && !res.IsError {
				t.Fatalf("expected error for retired payload:\n%s", input)
			}
		}
	}

	for _, badHeader := range []string{"*** Edit File:", "*** Update File:", " @@:open", "@@:Open", "@@:opener"} {
		input := fmt.Sprintf("%s a.ts\n@@:find\nold();\n@@:rep\nchanged();", badHeader)
		res, err := executeEditDispatch(zero, nil, dir, map[string]any{"input": input})
		if err == nil && !res.IsError {
			t.Fatalf("expected error for malformed header:\n%s", input)
		}
	}

	// Unquoted trailing "all" must be rejected without touching "a.ts" or "a.ts all".
	res, err := executeEditDispatch(zero, nil, dir, map[string]any{
		"input": "@@:open a.ts all\n@@:find\nold();\n@@:rep\nchanged();",
	})
	if err == nil && !res.IsError {
		t.Fatalf("expected error for unquoted all suffix")
	}
	if b, _ := os.ReadFile(aPath); string(b) != origA {
		t.Fatalf("a.ts modified unexpectedly: %q", string(b))
	}
	if b, _ := os.ReadFile(aAllPath); string(b) != origAll {
		t.Fatalf("a.ts all modified unexpectedly: %q", string(b))
	}

	// JSON-quoted path ending in "all" succeeds and edits only "a.ts all".
	res, err = executeEditDispatch(zero, nil, dir, map[string]any{
		"input": "@@:open \"a.ts all\"\n@@:find\nold();\n@@:rep\nchanged();",
	})
	if err != nil || res.IsError {
		t.Fatalf("JSON-quoted open failed: err=%v res=%+v", err, res)
	}
	if b, _ := os.ReadFile(aAllPath); string(b) != "changed();\n" {
		t.Fatalf("a.ts all = %q", string(b))
	}
	if b, _ := os.ReadFile(aPath); string(b) != origA {
		t.Fatalf("a.ts modified unexpectedly: %q", string(b))
	}

	// Malformed second file never commits earlier file.
	cPath := filepath.Join(dir, "c.txt")
	dPath := filepath.Join(dir, "d.txt")
	if err := os.WriteFile(cPath, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dPath, []byte("context\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, badSuffix := range []string{
		"@@:rep\n-context\n+new",
		"@@:find\n@@:rep\nnew",
		"@@:find\ncontext",
		"@@:find\ncontext\n@@:find\nother\n@@:rep\nnew",
		"@@:find\ncontext\n@@:before\n",
	} {
		input := fmt.Sprintf("@@:open c.txt\n@@:find\nold\n@@:rep\nnew\n@@:open d.txt\n%s", badSuffix)
		res, err := executeEditDispatch(zero, nil, dir, map[string]any{"input": input})
		if err == nil && !res.IsError {
			t.Fatalf("expected malformed multi-file payload error for suffix:\n%s", badSuffix)
		}
		if b, _ := os.ReadFile(cPath); string(b) != "old\n" {
			t.Fatalf("c.txt committed on malformed payload: %q", string(b))
		}
		if b, _ := os.ReadFile(dPath); string(b) != "context\n" {
			t.Fatalf("d.txt changed on malformed payload: %q", string(b))
		}
	}

	// Ambiguous match returns ambiguous errorKind and leaves file untouched.
	dupPath := filepath.Join(dir, "dup.txt")
	if err := os.WriteFile(dupPath, []byte("dup\nmiddle\ndup\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = executeEditDispatch(zero, nil, dir, map[string]any{
		"input": "@@:open dup.txt\n@@:find\ndup\n@@:before\nadded",
	})
	if err != nil || !res.IsError {
		t.Fatalf("expected ambiguous error result, got err=%v res=%+v", err, res)
	}
	if details, _ := res.Details.(map[string]any); details["errorKind"] != "no_match" || !strings.Contains(res.Content, "is ambiguous: 2 ordered tuples match") {
		t.Fatalf("expected a no_match ambiguity, got %#v\n%s", res.Details, res.Content)
	}
	if b, _ := os.ReadFile(dupPath); string(b) != "dup\nmiddle\ndup\n" {
		t.Fatalf("dup.txt modified on ambiguous error: %q", string(b))
	}

	// v19.8.8 retired the @@:begin / @@:end framing rows: both are unknown headers.
	for _, framed := range []string{
		"@@:begin\n@@:open dup.txt\n@@:find\nmiddle\n@@:rep\nMIDDLE\n",
		"@@:open dup.txt\n@@:find\nmiddle\n@@:rep\nMIDDLE\n@@:end\n",
	} {
		res, err = executeEditDispatch(zero, nil, dir, map[string]any{"input": framed})
		if err != nil || !res.IsError {
			t.Fatalf("retired framing accepted: err=%v res=%+v", err, res)
		}
		if b, _ := os.ReadFile(dupPath); string(b) != "dup\nmiddle\ndup\n" {
			t.Fatalf("dup.txt modified by retired framing: %q", string(b))
		}
	}

	// Rejected operations beside applied ones: the diff lands and the result is an error.
	res, err = executeEditDispatch(zero, nil, dir, map[string]any{
		"input": "@@:open dup.txt\n@@:find\nmiddle\n@@:rep\nMIDDLE\n@@:find\nabsent line\n@@:rep\nx\n",
	})
	if err != nil || !res.IsError {
		t.Fatalf("partial apply must be an error result: err=%v res=%+v", err, res)
	}
	details, _ := res.Details.(map[string]any)
	rejected, _ := details["rejected"].(string)
	if !strings.Contains(rejected, "Operation 2 did not match dup.txt") || !strings.Contains(res.Content, "Rejected the operations below") {
		t.Fatalf("partial apply details = %#v\n%s", details, res.Content)
	}
	if !strings.HasPrefix(res.Content, "[dup.txt]\n") {
		t.Fatalf("sloppy result must lead with a tagless [path] header:\n%s", res.Content)
	}
	if b, _ := os.ReadFile(dupPath); string(b) != "dup\nMIDDLE\ndup\n" {
		t.Fatalf("applied operation did not land: %q", string(b))
	}
	if err := os.WriteFile(dupPath, []byte("dup\nmiddle\ndup\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Retired block directive inside *** Begin Patch apply_patch must also fail cleanly.
	applyPatchRetired := strings.Join([]string{
		"*** Begin Patch",
		"*** Update File: dup.txt",
		"*** Insert Before Block: dup",
		"added",
		"*** End Patch",
	}, "\n")
	res, err = executeEditDispatch(zero, nil, dir, map[string]any{"input": applyPatchRetired})
	if err != nil || !res.IsError {
		t.Fatalf("expected apply_patch retired directive error, got err=%v res=%+v", err, res)
	}
}


// Outside the hashline edit mode nothing can consume `[path#TAG]` headers or
// `LINE:` anchors, so read and write show plain text.
// upstream: packages/coding-agent/src/utils/file-display-mode.ts
func TestReadAndWriteArePlainOutsideHashlineMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var zero sdk.Context
	settings := map[string]any{"edit.mode": "sloppy"}
	prev := Setting
	Setting = func(_ sdk.Context, key string) any { return settings[key] }
	defer func() { Setting = prev }()

	store := hashline.NewStore()
	res, err := executeReadWithCtx(zero, store, dir, "a.txt")
	if err != nil || res.Content != "one\ntwo\nthree" {
		t.Fatalf("plain read = %q, err=%v", res.Content, err)
	}
	if details, _ := res.Details.(map[string]any); details["rowPrefixes"] != false {
		t.Fatalf("rowPrefixes = %v", details["rowPrefixes"])
	}
	res, err = executeReadWithCtx(zero, store, dir, "a.txt:2-3,1")
	if err != nil || strings.Contains(res.Content, "#") || strings.Contains(res.Content, "2:") {
		t.Fatalf("plain multi-range read = %q, err=%v", res.Content, err)
	}

	settings["readLineNumbers"] = true
	res, err = executeReadWithCtx(zero, store, dir, "a.txt:2-3")
	if err != nil || !strings.Contains(res.Content, "2|two\n3|three") || strings.Contains(res.Content, "[a.txt#") {
		t.Fatalf("numbered read = %q, err=%v", res.Content, err)
	}
	res, err = executeReadWithCtx(zero, store, dir, "a.txt:raw")
	if err != nil || res.Content != "one\ntwo\nthree\n" {
		t.Fatalf("raw read = %q, err=%v", res.Content, err)
	}
	settings["readLineNumbers"] = false

	content := "fresh\n"
	res, err = executeWrite(zero, store, dir, "b.txt", &content)
	if err != nil || strings.Contains(res.Content, "[b.txt#") || !strings.Contains(res.Content, "Successfully wrote") {
		t.Fatalf("plain write = %q, err=%v", res.Content, err)
	}

	settings["edit.mode"] = "hashline"
	res, err = executeReadWithCtx(zero, store, dir, "a.txt")
	if err != nil || !strings.HasPrefix(res.Content, "[a.txt#") || !strings.Contains(res.Content, "\n1:one\n") {
		t.Fatalf("hashline read = %q, err=%v", res.Content, err)
	}
}

// upstream: packages/coding-agent/src/prompts/tools/read.md, crates/edit/prompts/*.md
func TestToolDescriptionsFollowTheEditMode(t *testing.T) {
	hash := ReadDescriptionForMode(FileDisplayMode{HashLines: true})
	plain := ReadDescriptionForMode(FileDisplayMode{})
	numbered := ReadDescriptionForMode(FileDisplayMode{LineNumbers: true})
	if !strings.Contains(hash, "[FILENAME#TAG]") || !strings.Contains(hash, "without anchors/prefixes") {
		t.Fatalf("hashline read description:\n%s", hash)
	}
	if strings.Contains(plain, "#TAG") || strings.Contains(plain, "anchors") || !strings.Contains(plain, "- :raw verbatim (skips") {
		t.Fatalf("plain read description still describes anchors:\n%s", plain)
	}
	if strings.Contains(numbered, "#TAG") || !strings.Contains(numbered, "without line prefixes") {
		t.Fatalf("numbered read description:\n%s", numbered)
	}
	// v19.8.8 removed the `rev` parameter.
	if strings.Contains(hash, "`rev`") {
		t.Fatal("read description still documents rev")
	}
	if got := EditDescriptionForMode("sloppy"); !strings.HasPrefix(got, "Start with `@@:open path`.") || strings.Contains(got, "@@:begin") {
		t.Fatalf("sloppy edit description:\n%s", got)
	}
	if got := EditDescriptionForMode("hashline"); !strings.HasPrefix(got, "Hashline patches existing files") {
		t.Fatalf("hashline edit description:\n%s", got)
	}
	props, _ := EditSchemaForMode("sloppy")["properties"].(map[string]any)
	input, _ := props["input"].(map[string]any)
	if desc, _ := input["description"].(string); !strings.Contains(desc, "@@:repn") {
		t.Fatalf("sloppy schema input description = %q", desc)
	}
}
