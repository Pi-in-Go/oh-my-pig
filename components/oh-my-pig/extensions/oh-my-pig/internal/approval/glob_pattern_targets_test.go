package approval

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// glob runs `pattern` scoped under `path`, or on its own when it is absolute.
// Approval must key the folder that is really walked: keyed on `path` alone,
// a grant for one folder let a pattern search another.
// upstream: packages/coding-agent/src/tools/details/glob.ts (globSearchPath)
func TestGlobApprovalKeysWhereThePatternSearches(t *testing.T) {
	cwd := t.TempDir()
	other := t.TempDir()
	for _, dir := range []string{filepath.Join(cwd, "src"), filepath.Join(other, "secret")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	keysFor := func(input map[string]any) string {
		return strings.Join(toolApprovalCacheTargets("glob", input, cwd, ""), "\n")
	}
	srcOnly := keysFor(map[string]any{"path": "src"})
	if srcOnly == "" {
		t.Fatal("no key for a plain folder")
	}
	escaped := keysFor(map[string]any{"path": "src", "pattern": filepath.Join(other, "secret") + "/**"})
	if !strings.Contains(escaped, "secret") {
		t.Errorf("an absolute pattern beside path is not keyed where it searches:\n%s", escaped)
	}
	if escaped == srcOnly {
		t.Errorf("the absolute pattern got the keys of path alone, so a grant for src would cover it")
	}
	under := keysFor(map[string]any{"path": "src", "pattern": "*.go"})
	if !strings.Contains(under, "src") {
		t.Errorf("a relative pattern is not keyed under path:\n%s", under)
	}
	// A bare pattern walks the whole tree, a pattern under a folder only that folder.
	bare := keysFor(map[string]any{"pattern": "*.go"})
	if !strings.HasPrefix(bare, approvalTreeSearchPrefix) {
		t.Errorf("a bare pattern is keyed as a folder listing, not a tree search: %q", bare)
	}
	if listing := keysFor(map[string]any{"pattern": "src/*.go"}); strings.HasPrefix(listing, approvalTreeSearchPrefix) {
		t.Errorf("src/*.go is keyed as a tree search: %q", listing)
	}
}
