package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSymbolNotFoundNamesNearestAndPartialName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.go")
	content := "package sample\nfunc targetName() {}\n// targetName mention\nvar x = targetName\nvar y = targetName\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	// Nearest lines when the symbol occurs elsewhere in the file.
	if _, err := resolveSymbolColumn(path, 1, "targetName"); err == nil || !strings.Contains(err.Error(), "nearest: lines 2, 3, 4") {
		t.Fatalf("resolveSymbolColumn nearest error = %v, want nearest lines 2, 3, 4", err)
	}
	// A symbol that is only part of a longer name names the longer one.
	if _, err := resolveSymbolColumn(path, 3, "target"); err == nil || !strings.Contains(err.Error(), `only part of "targetName" on line 3`) {
		t.Fatalf("resolveSymbolColumn partial error = %v, want partial-name hint", err)
	}
	if _, _, err := findSymbolInFile(path, "target"); err == nil || !strings.Contains(err.Error(), `only part of "targetName"`) {
		t.Fatalf("findSymbolInFile partial error = %v, want partial-name hint", err)
	}
	// A symbol absent from the file says so.
	if _, err := resolveSymbolColumn(path, 1, "nowhere"); err == nil || !strings.Contains(err.Error(), "occurs nowhere in the file") {
		t.Fatalf("resolveSymbolColumn absent error = %v, want occurs-nowhere hint", err)
	}
}
