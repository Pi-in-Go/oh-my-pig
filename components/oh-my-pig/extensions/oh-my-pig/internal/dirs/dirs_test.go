package dirs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStandardize(t *testing.T) {
	// /private/tmp and /tmp are one place; /private/etc/x exists only under /private/etc
	// here, and /private/other is unrelated to /other.
	real := map[string]string{
		"/private/tmp":       "/private/tmp",
		"/tmp":               "/private/tmp",
		"/private/tmp/w":     "/private/tmp/w",
		"/tmp/w":             "/private/tmp/w",
		"/private/other":     "/private/other",
		"/other":             "/other",
		"/private/other/dir": "/private/other/dir",
		"/other/dir":         "/other/dir",
	}
	realpath := func(p string) (string, error) {
		if r, ok := real[p]; ok {
			return r, nil
		}
		return "", errors.New("no such file")
	}
	for _, c := range []struct{ in, want string }{
		{"/private/tmp/w", "/tmp/w"},
		{"/private/tmp/w/missing/child.txt", "/tmp/w/missing/child.txt"},
		{"/private/tmp", "/tmp"},
		{"/private/other/dir", "/private/other/dir"},
		{"/private/other/dir/missing", "/private/other/dir/missing"},
		{"/private/nowhere/at/all", "/private/nowhere/at/all"},
		{"/private", "/private"},
		{"/privatetmp/w", "/privatetmp/w"},
		{"/tmp/w", "/tmp/w"},
		{"relative/private/tmp", "relative/private/tmp"},
		{"", ""},
	} {
		if got := standardize(c.in, realpath); got != c.want {
			t.Errorf("standardize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// upstream: packages/coding-agent/test/session/symlinked-cwd.test.ts (omp v19.8.8):
// a symlink spelling of a directory is the same directory.
func TestSamePathThroughSymlink(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "real")
	link := filepath.Join(root, "link")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	if filepath.Clean(real) == filepath.Clean(link) {
		t.Fatal("test setup: the two spellings are equal")
	}
	if !SamePath(real, link) {
		t.Errorf("SamePath(%q, %q) = false", real, link)
	}
	if !SamePath(link+string(filepath.Separator), real) {
		t.Errorf("a trailing separator changed the answer")
	}
	if got := NormalizePathForComparison(link); got != real {
		t.Errorf("NormalizePathForComparison(link) = %q, want %q", got, real)
	}
	// A child that exists is compared through the link too.
	if err := os.Mkdir(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !SamePath(filepath.Join(real, "sub"), filepath.Join(link, "sub")) {
		t.Errorf("existing child under the link compares different")
	}
	other := filepath.Join(root, "other")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if SamePath(real, other) {
		t.Errorf("two different directories compare equal")
	}
	// Missing paths are compared by their absolute spelling, as omp does without throughMissing.
	if SamePath(filepath.Join(real, "missing"), filepath.Join(link, "missing")) {
		t.Errorf("missing paths under two spellings compare equal; omp compares them lexically")
	}
	if !SamePath(filepath.Join(real, "missing"), filepath.Join(real, ".", "missing")) {
		t.Errorf("one missing path spelled twice compares different")
	}
}

func TestComparableWindowsRules(t *testing.T) {
	abs := func(p string) (string, error) { return p, nil }
	missing := func(string) (string, error) { return "", os.ErrNotExist }
	for in, want := range map[string]string{
		`\\?\C:\Users\Me`:        `c:\users\me`,
		`C:\Users\Me`:            `c:\users\me`,
		`\\?\UNC\Host\Share\Dir`: `\\host\share\dir`,
		`\\?\Volume{1234}\Dir`:   `\\?\volume{1234}\dir`,
		`\\?\`:                   `\\?\`,
		`\\?\C`:                  `\\?\c`,
	} {
		if got := comparablePath(in, "windows", abs, missing); got != want {
			t.Errorf("comparablePath(%q, windows) = %q, want %q", in, got, want)
		}
	}
	// Elsewhere the prefix means nothing and case is kept.
	if got := comparablePath(`\\?\C:\X`, "linux", abs, missing); got != `\\?\C:\X` {
		t.Errorf("comparable on linux = %q", got)
	}
	// A resolved spelling wins when the path exists.
	real := func(string) (string, error) { return "/private/tmp/x", nil }
	if got := comparablePath("/tmp/x", "darwin", abs, real); got != "/private/tmp/x" {
		t.Errorf("comparable through realpath = %q", got)
	}
}
