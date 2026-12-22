package files

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func snapshotTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		rel, _ := filepath.Rel(dir, path)
		out[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Every file an edit call changes, creates or removes must be one the
// inspection named for the same mode and arguments: approval prompts, cache
// keys and folder restrictions are computed from the inspection alone.
func TestInspectEditCallNamesEveryFileExecutionTouches(t *testing.T) {
	sloppyTwo := "@@:open a.txt\n@@:find\nalpha\n@@:rep\nALPHA\n@@:open sub/b.txt\n@@:find\nbeta\n@@:rep\nBETA\n"
	cases := []struct {
		name   string
		params map[string]any
	}{
		{"sloppy two files", map[string]any{"input": sloppyTwo}},
		{"sloppy one file", map[string]any{"input": "@@:open a.txt\n@@:find\nalpha\n@@:rep\nomega\n"}},
		{"sloppy update patch form", map[string]any{"input": "*** Update File: a.txt\n@@\n-alpha\n+omega\n"}},
		{"sloppy update patch, two files", map[string]any{"input": "*** Update File: a.txt\n@@\n-alpha\n+omega\n*** Update File: sub/b.txt\n@@\n-beta\n+omega\n"}},
		{"begin patch add update delete move", map[string]any{"input": "*** Begin Patch\n*** Add File: new.txt\n+x\n*** Update File: a.txt\n*** Move to: moved.txt\n@@\n-alpha\n+omega\n*** Delete File: sub/b.txt\n*** End Patch\n"}},
		{"begin patch indented header inside update", map[string]any{"input": "*** Begin Patch\n*** Update File: a.txt\n@@\n-alpha\n+omega\n  *** Add File: sneaky.txt\n*** End Patch\n"}},
		{"begin patch indented header at top", map[string]any{"input": "*** Begin Patch\n  *** Add File: indented.txt\n+x\n*** End Patch\n"}},
		{"replace shape", map[string]any{"path": "a.txt", "old_string": "alpha", "new_string": "omega"}},
		{"replace shape with input too", map[string]any{"path": "a.txt", "old_string": "alpha", "new_string": "omega", "input": sloppyTwo}},
		{"old_string without path falls to input", map[string]any{"old_string": "alpha", "input": sloppyTwo}},
		{"patch shape with rename", map[string]any{"path": "a.txt", "edits": []any{map[string]any{"op": "update", "rename": "renamed.txt"}}}},
		{"patch shape create", map[string]any{"path": "made/c.txt", "edits": []any{map[string]any{"op": "create", "diff": "+x"}}}},
		{"patch shape delete then rename", map[string]any{"path": "a.txt", "edits": []any{map[string]any{"op": "update", "rename": "r1.txt"}, map[string]any{"op": "update", "rename": "r2.txt"}}}},
		{"search replace blocks", map[string]any{"input": "a.txt\n<<<<<<< SEARCH\nalpha\n=======\nomega\n>>>>>>> REPLACE\nsub/b.txt\n<<<<<<< SEARCH\nbeta\n=======\nomega\n>>>>>>> REPLACE\n"}},
		{"search replace bracketed path", map[string]any{"input": "[a.txt#1A2B]\n<<<<<<< SEARCH\nalpha\n=======\nomega\n>>>>>>> REPLACE\n"}},
		{"search markers in a sloppy find", map[string]any{"input": "@@:open c.txt\n@@:find\n<<<<<<< ours\na\n=======\nb\n>>>>>>> theirs\n@@:rep\nb\n"}},
		{"unparseable", map[string]any{"input": "@@:open a.txt\n@@:rep\nno find\n"}},
		{"plain text", map[string]any{"input": "just words\n"}},
	}
	for _, mode := range []string{"hashline", "sloppy", "magic", "apply_patch", "replace", "patch"} {
		for _, tc := range cases {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				dir := t.TempDir()
				for name, text := range map[string]string{
					"a.txt":     "alpha\n",
					"sub/b.txt": "beta\n",
					"c.txt":     "<<<<<<< ours\na\n=======\nb\n>>>>>>> theirs\n",
				} {
					full := filepath.Join(dir, filepath.FromSlash(name))
					if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				prev := Setting
				Setting = func(_ sdk.Context, key string) any {
					if key == "edit.mode" {
						return mode
					}
					return nil
				}
				defer func() { Setting = prev }()

				before := snapshotTree(t, dir)
				insp := InspectEditCall(mode, tc.params)
				_, _ = executeEditDispatch(sdk.Context{}, nil, dir, tc.params)
				after := snapshotTree(t, dir)

				named := map[string]bool{}
				for _, target := range insp.Targets() {
					named[filepath.ToSlash(filepath.Clean(strings.TrimSpace(target)))] = true
				}
				var touched []string
				for name, text := range after {
					if old, ok := before[name]; !ok || old != text {
						touched = append(touched, name)
					}
				}
				for name := range before {
					if _, ok := after[name]; !ok {
						touched = append(touched, name)
					}
				}
				sort.Strings(touched)
				for _, name := range touched {
					if !named[name] {
						t.Errorf("execution touched %q, inspection named only %v (moves %v)", name, insp.Paths, insp.Moves)
					}
				}
				if len(touched) > 0 && len(insp.Targets()) == 0 {
					t.Errorf("execution touched %v with no target named", touched)
				}
			})
		}
	}
}

func TestInspectEditCallCertainty(t *testing.T) {
	two := "@@:open a.txt\n@@:find\nalpha\n@@:rep\nALPHA\n@@:open sub/b.txt\n@@:find\nbeta\n@@:rep\nBETA\n"
	got := InspectEditCall("sloppy", map[string]any{"input": two})
	if !got.Certain || strings.Join(got.Paths, ",") != "a.txt,sub/b.txt" {
		t.Fatalf("sloppy two files = %+v", got)
	}
	bad := InspectEditCall("sloppy", map[string]any{"input": "@@:open local://x\n@@:rep\nno find\n@@:open /etc/passwd\n"})
	if bad.Certain {
		t.Fatalf("an unparseable payload must not be certain: %+v", bad)
	}
	if got := InspectEditCall("magic", map[string]any{"input": "a.txt\n<<<<<<< SEARCH\nalpha\n=======\nomega\n>>>>>>> REPLACE\n"}); got.Certain || len(got.Paths) != 1 {
		t.Fatalf("magic blocks = %+v", got)
	}
	mv := InspectEditCall("sloppy", map[string]any{"input": "*** Begin Patch\n*** Update File: a.txt\n*** Move to: ../out.txt\n*** End Patch\n"})
	if len(mv.Moves) != 1 || mv.Moves[0].To != "../out.txt" || strings.Join(mv.Targets(), ",") != "a.txt,../out.txt" {
		t.Fatalf("move = %+v", mv)
	}
	if got := InspectEditCall("sloppy", map[string]any{"input": "   "}); len(got.Targets()) != 0 || got.Certain {
		t.Fatalf("blank = %+v", got)
	}
}
