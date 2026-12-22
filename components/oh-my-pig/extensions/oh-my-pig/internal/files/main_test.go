package files

import (
	"os"
	"testing"
)

// shippedDefaultEditMode is DefaultEditMode as the package ships it, captured
// before TestMain pins the mode for this package's tests.
var shippedDefaultEditMode = DefaultEditMode

// Most tests in this package were written for hashline rows and anchored
// edits: they read `[path#TAG]` headers and feed them back to `edit`. They
// keep testing that mode, so the package's tests run with hashline as the
// fallback mode. Tests of another mode set `edit.mode` through Setting.
func TestMain(m *testing.M) {
	DefaultEditMode = "hashline"
	os.Exit(m.Run())
}

// omp v19.8.8's default edit mode is sloppy.
// upstream: packages/coding-agent/src/edit/settings.ts (cfgEditMode default)
func TestShippedDefaultEditModeIsSloppy(t *testing.T) {
	if shippedDefaultEditMode != "sloppy" {
		t.Fatalf("DefaultEditMode ships as %q, want sloppy", shippedDefaultEditMode)
	}
}
