package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRequireOnePlaceSameRepoAndCrossRepo(t *testing.T) {
	base := t.TempDir()
	repoA := filepath.Join(base, "repoA")
	repoB := filepath.Join(base, "repoB")
	for _, d := range []string{
		repoA, repoB,
		filepath.Join(repoA, ".git"),
		filepath.Join(repoB, ".git"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a1 := filepath.Join(repoA, "one.go")
	a2 := filepath.Join(repoA, "sub", "two.go")
	b1 := filepath.Join(repoB, "three.go")
	for _, f := range []string{a1, a2, b1} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := requireOnePlace([]string{"one.go", "sub/two.go"}, repoA, "`@@\u200b:open` row", "prefix that row with `\\`"); err != nil {
		t.Fatalf("files in one repo must pass: %v", err)
	}
	err := requireOnePlace([]string{"one.go", filepath.Join("..", "repoB", "three.go")}, repoA, "`@@\u200b:open` row", "prefix that row with `\\`")
	if err == nil {
		t.Fatal("cross-repo multi-file edit must be refused")
	}
	if !strings.Contains(err.Error(), "Nothing was edited:") || !strings.Contains(err.Error(), "outside the repository of `one.go`") {
		t.Fatalf("unexpected error: %v", err)
	}
}
