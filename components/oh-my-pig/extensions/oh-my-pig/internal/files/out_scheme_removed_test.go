package files

import (
	"os"
	"path/filepath"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
)

// omp v19.8.8 removed out://. A write or edit aimed at it must fail and must
// not fall through to a local path: `out://reply` resolved against the
// session directory is the file `./out:/reply`.
func TestOutSchemeTargetsFailAndCreateNoLocalFile(t *testing.T) {
	for _, target := range []string{"out://", "out://reply", "OUT://reply", "[out://reply#1A2B]"} {
		for _, mode := range []string{"hashline", "sloppy", "magic", "apply_patch", "replace", "patch"} {
			dir := t.TempDir()
			prev := Setting
			Setting = func(_ sdk.Context, key string) any {
				if key == "edit.mode" {
					return mode
				}
				return nil
			}
			check := func(what string, res sdk.ToolResult, err error) {
				t.Helper()
				if err == nil && !res.IsError {
					t.Errorf("%s to %q under %s succeeded: %q", what, target, mode, res.Content)
				}
				if entries, _ := os.ReadDir(dir); len(entries) != 0 {
					t.Errorf("%s to %q under %s created %v", what, target, mode, entries[0].Name())
					_ = os.RemoveAll(filepath.Join(dir, entries[0].Name()))
				}
			}
			text := "hello"
			res, err := executeWrite(sdk.Context{}, hashline.NewStore(), dir, target, &text)
			check("write", res, err)
			for name, params := range map[string]map[string]any{
				"sloppy edit":      {"input": "@@:open " + target + "\n@@:find\na\n@@:rep\nb\n"},
				"hashline edit":    {"input": "[" + target + "]\nPUT 1.=1:\n+x\n"},
				"apply_patch add":  {"input": "*** Begin Patch\n*** Add File: " + target + "\n+x\n*** End Patch\n"},
				"apply_patch move": {"input": "*** Begin Patch\n*** Add File: seed.txt\n+x\n*** Update File: seed.txt\n*** Move to: " + target + "\n*** End Patch\n"},
				"replace edit":     {"path": target, "old_string": "a", "new_string": "b"},
				"patch create":     {"path": target, "edits": []any{map[string]any{"op": "create", "diff": "+x"}}},
				"magic block":      {"input": target + "\n<<<<<<< SEARCH\na\n=======\nb\n>>>>>>> REPLACE\n"},
			} {
				res, err := executeEditDispatch(sdk.Context{}, hashline.NewStore(), dir, params)
				if name == "apply_patch move" {
					_ = os.Remove(filepath.Join(dir, "seed.txt"))
				}
				check(name, res, err)
			}
			Setting = prev
		}
	}
}
