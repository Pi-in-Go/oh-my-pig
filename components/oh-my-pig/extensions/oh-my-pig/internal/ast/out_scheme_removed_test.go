package ast

import (
	"os"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// omp v19.8.8 removed out://. ast_edit aimed at it fails and writes nothing.
func TestAstEditOnOutSchemeFailsAndCreatesNothing(t *testing.T) {
	for _, target := range []string{"out://", "out://reply"} {
		cwd := t.TempDir()
		installStrictFakeAstGrep(t, `exit 0`)
		ext := sdk.New("test-ast-out-" + target)
		Register(ext)
		h := startHost(t, ext, cwd, []string{"ast_edit", "resolve"})
		res, errMsg := h.callTool("ast_edit", map[string]any{
			"ops":   []any{map[string]any{"pat": "a($A)", "out": "b($A)"}},
			"paths": []any{target},
		})
		if errMsg == "" {
			t.Errorf("ast_edit on %q succeeded: %+v", target, res)
		}
		if entries, _ := os.ReadDir(cwd); len(entries) != 0 {
			t.Errorf("ast_edit on %q created %q", target, entries[0].Name())
		}
	}
}
