package slashui

import (
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestPromptActionHashTrigger(t *testing.T) {
	pfx, q, ok := matchPromptActionPrefix([]string{"#"}, 0, 1)
	if !ok || pfx != "#" || q != "" {
		t.Fatalf("expected # prefix match, got ok=%v pfx=%q q=%q", ok, pfx, q)
	}
	sugg := promptActionSuggestions(q, pfx)
	if sugg == nil || len(sugg.Items) != 7 {
		t.Fatalf("expected 7 prompt actions, got %+v", sugg)
	}
	if sugg.Items[0].Label != "Copy current line" || sugg.Items[2].Label != "Undo" {
		t.Fatalf("unexpected prompt action order: %+v", sugg.Items)
	}

	// Filtering by query narrows list.
	_, q2, ok := matchPromptActionPrefix([]string{"#undo"}, 0, 5)
	if !ok {
		t.Fatalf("expected #undo match")
	}
	sugg2 := promptActionSuggestions(q2, "#undo")
	if sugg2 == nil || len(sugg2.Items) == 0 || sugg2.Items[0].Label != "Undo" {
		t.Fatalf("expected Undo top match for #undo, got %+v", sugg2)
	}

	// Numeric #123 is a GitHub ref, not a prompt action.
	if _, _, ok := matchPromptActionPrefix([]string{"#123"}, 0, 4); ok {
		t.Fatalf("numeric #123 should not match prompt action")
	}

	// Applying cursor-line-start strips # prefix and moves cursor to 0.
	comp := applyPromptActionCompletion(sdk.Context{}, []string{"hello #start"}, 0, 12, sugg.Items[5], "#start")
	if comp.Lines[0] != "hello " || comp.CursorCol != 0 {
		t.Fatalf("unexpected cursor-line-start completion: %+v", comp)
	}
}
