package ompsession

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func baseNames(dirs []string) []string {
	out := make([]string, len(dirs))
	for i, dir := range dirs {
		out[i] = filepath.Base(dir)
	}
	return out
}

// upstream: packages/coding-agent/src/session/session-paths.ts getDefaultSessionDirName
func TestSourceDirsFollowOmpsNaming(t *testing.T) {
	// Real directories with links resolved, so the canonical and given spellings agree.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	tmp := filepath.Join(base, "tmp")
	other := filepath.Join(base, "srv", "app")
	for _, dir := range []string{filepath.Join(home, "work", "proj"), filepath.Join(tmp, "scratch"), other} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	prev := tempDir
	tempDir = func() string { return tmp }
	t.Cleanup(func() { tempDir = prev })
	root := filepath.Join(home, ".omp", "agent", "sessions")

	first := func(cwd string) string {
		t.Helper()
		dirs := SourceDirs(home, cwd)
		if filepath.Dir(dirs[0]) != root {
			t.Fatalf("%s is not under %s", dirs[0], root)
		}
		return filepath.Base(dirs[0])
	}
	if got := first(filepath.Join(home, "work", "proj")); got != "-work-proj" {
		t.Errorf("under home: %q", got)
	}
	// Home itself has a bucket of its own; it used to fall through to the absolute name.
	if got := first(home); got != "-" {
		t.Errorf("home itself: %q", got)
	}
	// The temp root is its own scope.
	if got := first(filepath.Join(tmp, "scratch")); got != "-tmp-scratch" {
		t.Errorf("under the temp root: %q", got)
	}
	if got := first(tmp); got != "-tmp" {
		t.Errorf("the temp root: %q", got)
	}
	wantAbs := encodeLegacyAbsoluteDirName(other)
	if got := first(other); got != wantAbs {
		t.Errorf("elsewhere: %q, want %q", got, wantAbs)
	}

	// Every earlier name omp still migrates from is searched too.
	names := baseNames(SourceDirs(home, filepath.Join(home, "work", "proj")))
	canonical := filepath.Join(home, "work", "proj")
	hashed := fmt.Sprintf("home-proj-%x", sha256.Sum256([]byte(filepath.ToSlash(canonical))))
	for _, want := range []string{encodeLegacyAbsoluteDirName(canonical), hashed} {
		if !slices.Contains(names, want) {
			t.Errorf("%q missing from %q", want, names)
		}
	}
	for i, name := range names {
		if slices.Contains(names[i+1:], name) {
			t.Errorf("%q listed twice in %q", name, names)
		}
	}
}

// upstream: packages/coding-agent/src/session/session-manager.ts (9c8b5a1add): the same directory spelled
// through a symbolic link is the same project.
func TestSourceDirsResolveASymlinkedCwd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a symbolic link needs a privilege on Windows")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	realProj := filepath.Join(home, "code", "proj")
	if err := os.MkdirAll(realProj, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(realProj, link); err != nil {
		t.Fatal(err)
	}
	prev := tempDir
	tempDir = func() string { return filepath.Join(base, "no-such-tmp") }
	t.Cleanup(func() { tempDir = prev })

	// omp, started in either spelling, wrote the session under the canonical name.
	srcDir := filepath.Join(home, ".omp", "agent", "sessions", "-code-proj")
	if err := os.MkdirAll(srcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	src := writeOmpSession(t, srcDir, ompSession)

	if got := SourceDirs(home, link)[0]; got != srcDir {
		t.Fatalf("SourceDirs through the link = %q, want %q", got, srcDir)
	}
	newest, err := Newest(home, link)
	if err != nil || newest != src {
		t.Fatalf("Newest through the link = %q, %v", newest, err)
	}
	if n, problems := OpenMirror(filepath.Join(base, "sessions")).SyncAll(home, link); n != 1 || len(problems) != 0 {
		t.Fatalf("SyncAll through the link: %d translated, problems %v", n, problems)
	}
}
