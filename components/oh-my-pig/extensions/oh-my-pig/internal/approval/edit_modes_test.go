package approval

import (
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/files"
)

// withEditMode makes the session's edit.mode what execution would see.
func withEditMode(t *testing.T, mode string) {
	t.Helper()
	prev := files.Setting
	files.Setting = func(_ sdk.Context, key string) any {
		if key == "edit.mode" {
			return mode
		}
		return nil
	}
	t.Cleanup(func() { files.Setting = prev })
}

const sloppyTwoFiles = "@@:open a.txt\n@@:find\nalpha\n@@:rep\nALPHA\n@@:open sub/b.txt\n@@:find\nbeta\n@@:rep\nBETA\n"

func sloppyOne(target string) map[string]any {
	return map[string]any{"input": "@@:open " + target + "\n@@:find\nalpha\n@@:rep\nALPHA\n"}
}

// Under the sloppy and magic modes the prompt names every file the payload
// writes. Before, these payloads were read as hashline and named none.
func TestSloppyEditPromptNamesEveryFile(t *testing.T) {
	for _, mode := range []string{"sloppy", "magic"} {
		withEditMode(t, mode)
		got := FormatApprovalPromptFor(sdk.Context{}, "edit", map[string]any{"input": sloppyTwoFiles}, "")
		want := "Allow tool: edit\nFile: a.txt\nFile: sub/b.txt"
		if got != want {
			t.Fatalf("%s prompt = %q, want %q", mode, got, want)
		}
	}
	withEditMode(t, "sloppy")
	patch := "*** Begin Patch\n*** Update File: a.txt\n*** Move to: ../elsewhere.txt\n*** End Patch\n"
	got := FormatApprovalPromptFor(sdk.Context{}, "edit", map[string]any{"input": patch}, "")
	if !strings.Contains(got, "File: a.txt") || !strings.Contains(got, "Move: a.txt → ../elsewhere.txt") {
		t.Fatalf("patch prompt = %q", got)
	}
	got = FormatApprovalPromptFor(sdk.Context{}, "edit", map[string]any{"path": "x.txt", "old_string": "a", "new_string": "b"}, "")
	if got != "Allow tool: edit\nFile: x.txt" {
		t.Fatalf("replace-shaped prompt = %q", got)
	}
	got = FormatApprovalPromptFor(sdk.Context{}, "edit", map[string]any{"path": "x.txt", "edits": []any{map[string]any{"op": "update", "rename": "y.txt"}}}, "")
	if got != "Allow tool: edit\nFile: x.txt\nMove: x.txt → y.txt" {
		t.Fatalf("patch-shaped prompt = %q", got)
	}
	withEditMode(t, "magic")
	got = FormatApprovalPromptFor(sdk.Context{}, "edit", map[string]any{"input": "a.txt\n<<<<<<< SEARCH\nx\n=======\ny\n>>>>>>> REPLACE\n"}, "")
	if got != "Allow tool: edit\nFile: a.txt" {
		t.Fatalf("magic block prompt = %q", got)
	}
}

// The URL rules apply to sloppy targets as they do to hashline ones.
func TestSloppyEditTargetsGetTheURLRules(t *testing.T) {
	registerTestSchemes(t)
	withEditMode(t, "sloppy")
	if dec := EvaluateToolDecision(sdk.Context{}, "edit", sloppyOne("skill://foo")); dec.Policy != PolicyDeny || dec.Reason != "skill:// URLs are read-only" {
		t.Fatalf("skill:// = %+v", dec)
	}
	if dec := EvaluateToolDecision(sdk.Context{}, "edit", sloppyOne("ssh://host/etc/x")); dec.Tier != TierExec {
		t.Fatalf("ssh:// = %+v", dec)
	}
	if dec := EvaluateToolDecision(sdk.Context{}, "edit", sloppyOne("proc://bg_1/kill")); dec.Tier != TierExec {
		t.Fatalf("proc:// = %+v", dec)
	}
	if dec := EvaluateToolDecision(sdk.Context{}, "edit", sloppyOne("a.txt")); dec.Tier != TierWrite || dec.Policy != "" {
		t.Fatalf("plain file = %+v", dec)
	}
	// One strict target decides for the whole payload.
	mixed := map[string]any{"input": "@@:open a.txt\n@@:find\nalpha\n@@:rep\nALPHA\n@@:open skill://foo\n@@:find\nx\n@@:rep\ny\n"}
	if dec := EvaluateToolDecision(sdk.Context{}, "edit", mixed); dec.Policy != PolicyDeny {
		t.Fatalf("mixed = %+v", dec)
	}
	patch := map[string]any{"input": "*** Begin Patch\n*** Update File: a.txt\n*** Move to: proc://bg_1/kill\n*** End Patch\n"}
	if dec := EvaluateToolDecision(sdk.Context{}, "edit", patch); dec.Tier != TierExec {
		t.Fatalf("move to proc:// = %+v", dec)
	}
}

// A payload that does not parse must not come out below the write tier it had
// before sloppy targets were read, and must key nothing for the cached mode.
func TestUnparseableEditIsNeverBelowWrite(t *testing.T) {
	registerTestSchemes(t)
	cwd := t.TempDir()
	for _, mode := range []string{"sloppy", "magic", "apply_patch", "replace", "patch", "hashline"} {
		withEditMode(t, mode)
		for name, input := range map[string]map[string]any{
			"local target, no find":   {"input": "@@:open local://note.md\n@@:rep\nno find\n"},
			"local target, bad rows":  {"input": "@@:open local://note.md\n@@:find\n@@:find\n@@:before\n"},
			"words":                   {"input": "please edit the file"},
			"blank":                   {"input": "  \n"},
			"no input":                {},
			"input not a string":      {"input": 7},
			"patch without entries":   {"input": "*** Begin Patch\n*** End Patch\n"},
			"local replace shape":     {"path": "local://note.md", "old_string": "a", "new_string": "b"},
			"local patch shape":       {"path": "local://note.md", "edits": "nope"},
			"blocks on a local file":  {"input": "local://note.md\n<<<<<<< SEARCH\nx\n=======\ny\n>>>>>>> REPLACE\n"},
			"patch on a local file":   {"input": "*** Begin Patch\n*** Update File: local://note.md\n*** End Patch\n@@:bogus\n"},
			"retired patch directive": {"input": "*** Begin Patch\n*** Update File: local://note.md\n*** Replace: x\n*** End Patch\n"},
		} {
			dec := EvaluateToolDecision(sdk.Context{}, "edit", input)
			insp := inspectEdit(mode, input)
			if insp.Certain && !insp.LocalOnly {
				// Parsed in full: the tier is that of its targets, as in omp.
				continue
			}
			if dec.Policy != PolicyDeny && TierRank(dec.Tier) < TierRank(TierWrite) {
				t.Errorf("%s/%s: tier %q is below write (inspection %+v)", mode, name, dec.Tier, insp)
			}
			if insp.Certain {
				continue
			}
			if keys := toolApprovalCacheTargets("edit", input, cwd, mode); len(keys) != 0 {
				t.Errorf("%s/%s: an unparsed payload keyed %v", mode, name, keys)
			}
		}
	}
}

// A sandbox target is the read tier only when the whole payload parsed.
func TestSloppyEditOfALocalFileParsedInFull(t *testing.T) {
	registerTestSchemes(t)
	withEditMode(t, "sloppy")
	if dec := EvaluateToolDecision(sdk.Context{}, "edit", sloppyOne("local://note.md")); dec.Tier != TierRead {
		t.Fatalf("local:// parsed in full = %+v", dec)
	}
}

// Cache keys and folder restrictions see the files a sloppy payload names.
func TestSloppyEditCacheTargetsAndRestrictedFolders(t *testing.T) {
	cwd := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	input := map[string]any{"input": "@@:open a.txt\n@@:find\nalpha\n@@:rep\nALPHA\n@@:open " + filepath.Join(outside, "k.txt") + "\n@@:find\nx\n@@:rep\ny\n"}
	keys := toolApprovalCacheTargets("edit", input, cwd, "sloppy")
	if len(keys) != 2 {
		t.Fatalf("keys = %v, want both files", keys)
	}
	if got := toolApprovalCacheTargets("edit", input, cwd, "hashline"); len(got) != 0 {
		t.Fatalf("the hashline reading of a sloppy payload keyed %v", got)
	}
	restr := &ApprovalRestrictions{RestrictedFolders: []string{outside}, Cwd: cwd, EditMode: "sloppy"}
	if reason := RestrictedFolderReason("edit", input, restr); !strings.HasPrefix(reason, "Restricted folder: ") {
		t.Fatalf("restricted folder not noticed: %q", reason)
	}
	// Named but not parsed in full: the restriction still applies.
	broken := map[string]any{"input": "@@:open " + filepath.Join(outside, "k.txt") + "\n@@:rep\nno find\n"}
	if reason := RestrictedFolderReason("edit", broken, restr); reason == "" {
		t.Fatalf("restricted folder not noticed for an unparsed payload")
	}
	replace := map[string]any{"path": filepath.Join(outside, "k.txt"), "old_string": "a", "new_string": "b"}
	if reason := RestrictedFolderReason("edit", replace, restr); reason == "" {
		t.Fatalf("restricted folder not noticed for a replace-shaped call")
	}
}
