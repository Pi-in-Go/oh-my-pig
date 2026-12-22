package files

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/urls"
)

// upstream: packages/coding-agent/test/internal-urls/git-protocol.test.ts (JSON selectors on git://show), omp 470c0210ea, b9ef75073a
func TestGitShowTakesJSONSelectors(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not installed")
	}
	urls.ResetForTests()
	urls.RegisterExtension(nil)
	t.Cleanup(urls.ResetForTests)
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	_ = os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"demo","version":"1.0.0","scripts":{"a":"x","b":"y"}}`+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "data"), []byte(`[{"id":1},{"id":2}]`+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644)
	git("add", ".")
	git("commit", "-q", "-m", "first")
	// The working tree moves on; the selector reads the committed blob.
	_ = os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"changed"}`+"\n"), 0o644)

	read := func(path string) (string, error) {
		res, err := executeRead(hashline.NewStore(), dir, path)
		return res.Content, err
	}
	for path, want := range map[string]string{
		"git://show/HEAD:package.json?q=.name":                      `"demo"`,
		"git://show/main:package.json?q=.scripts|keys&compact=true": `["a","b"]`,
		"git://show/HEAD:package.json?q=.name&raw=true":             "demo",
		// A JSON-opening blob without a JSON name.
		"git://show/HEAD:data?q=.[1].id": "2",
	} {
		got, err := read(path)
		if err != nil || strings.TrimSpace(got) != want {
			t.Errorf("%s = %q, %v; want %q", path, got, err, want)
		}
		if strings.Contains(got, os.TempDir()) || strings.Contains(got, "blob.json") {
			t.Errorf("%s names the temporary copy: %q", path, got)
		}
	}
	// A line selector applies to the query output.
	if got, err := read("git://show/HEAD:package.json?q=.scripts:raw:2"); err != nil || strings.TrimSpace(got) != `"a": "x",` {
		t.Errorf("ranged query = %q, %v", got, err)
	}
	// Directories refuse; non-JSON files and other views keep their own route.
	if _, err := read("git://show/HEAD:?q=."); err == nil || !strings.Contains(err.Error(), "JSON selectors require a regular file, not a directory.") {
		t.Errorf("directory selector err = %v", err)
	}
	withQuery, errQ := read("git://show/HEAD:main.go?q=.x")
	if errQ == nil && !strings.Contains(withQuery, "package main") {
		t.Errorf("non-JSON blob went through jq: %q", withQuery)
	}
	if errQ != nil && strings.Contains(errQ.Error(), "jq") {
		t.Errorf("non-JSON blob went through jq: %v", errQ)
	}
	if got, err := read("git://log?limit=1"); err != nil || !strings.Contains(got, "first") {
		t.Errorf("git://log?limit=1 = %q, %v", got, err)
	}
}
