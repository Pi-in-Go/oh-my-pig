package shell

import (
	"os"
	"strings"
	"testing"
)

// omp v19.8.8 removed out://. A shell redirect to it is an ordinary path the
// shell cannot open: the command fails and no `./out:/reply` appears.
func TestBashRedirectToOutSchemeFailsAndCreatesNothing(t *testing.T) {
	for _, command := range []string{
		"echo hi > out://reply",
		"echo hi >> out://reply",
		"echo hi | tee out://reply",
		"cat <<'EOF' > out://\nhi\nEOF",
	} {
		tool, dir := newTestTool(t, nil)
		res, err := runTool(t, tool, map[string]any{"command": command})
		text := res.Content
		if err != nil {
			text += err.Error()
		}
		if err == nil && !res.IsError && !strings.Contains(text, "[exit code") {
			t.Errorf("%q reported success: %q", command, text)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("%q created %q in the session directory", command, entries[0].Name())
		}
	}
}
