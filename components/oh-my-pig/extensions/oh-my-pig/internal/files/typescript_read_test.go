package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
)

// A .ts file is TypeScript, not an MPEG transport stream: read returns its text.
func TestReadTypeScriptIsText(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"queue.ts", "QUEUE2.TS", "types.d.ts"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("function drain() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := executeRead(hashline.NewStore(), dir, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(res.Content, "function drain() {}") {
			t.Fatalf("%s: read did not return the source:\n%s", name, res.Content)
		}
	}
}
