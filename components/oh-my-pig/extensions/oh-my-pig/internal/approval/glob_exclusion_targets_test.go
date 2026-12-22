package approval

import (
	"os"
	"path/filepath"
	"testing"
)

// A glob whose every entry is a `!glob` exclusion searches cwd recursively, so
// it must key cwd; otherwise always-ask-cached allows it with no targets.
// upstream: packages/coding-agent/src/tools/search-exclusions.ts (exclusionAwareApprovalCacheTargets)
func TestGlobExclusionEntriesKeyCwd(t *testing.T) {
	cwd, _ := filepath.EvalSymlinks(t.TempDir())
	_ = os.MkdirAll(filepath.Join(cwd, "src"), 0o755)
	cwdTree, _ := searchRootApprovalKey(".", cwd, true)
	has := func(keys []string, want string) bool {
		for _, k := range keys {
			if k == want {
				return true
			}
		}
		return false
	}
	for _, path := range []string{"!vendor/**", "!a/**;!b/**", "!a/** !b/**", "src/*.go;!src/gen/**", "src/*.go !src/gen/**"} {
		keys := toolApprovalCacheTargets("glob", map[string]any{"path": path}, cwd, "")
		if !has(keys, cwdTree) {
			t.Errorf("glob %q: targets %v do not key the recursive cwd read %q", path, keys, cwdTree)
		}
	}
	// No exclusion: unchanged, cwd is not keyed.
	if keys := toolApprovalCacheTargets("glob", map[string]any{"path": "src/*.go"}, cwd, ""); has(keys, cwdTree) || len(keys) != 1 {
		t.Errorf("plain glob targets = %v", keys)
	}
}
