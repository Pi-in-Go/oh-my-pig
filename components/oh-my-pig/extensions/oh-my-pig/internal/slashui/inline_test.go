package slashui

import (
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestInlineEmojiAndModelAutocomplete(t *testing.T) {
	base := &sdk.AutocompleteProvider{
		GetSuggestions: func(_ sdk.Context, _ []string, _, _ int, _ bool) (*sdk.AutocompleteSuggestions, error) {
			return nil, nil
		},
	}
	wrapped := WrapProvider(base, nil)

	// :roc -> rocket emoji
	sugg, err := wrapped.GetSuggestions(sdk.Context{}, []string{"ship it :roc"}, 0, len("ship it :roc"), false)
	if err != nil {
		t.Fatalf("emoji GetSuggestions err: %v", err)
	}
	if sugg == nil || len(sugg.Items) == 0 {
		t.Fatalf("expected emoji suggestions for :roc")
	}
	if sugg.Items[0].Value != "🚀" || sugg.Prefix != ":roc" {
		t.Fatalf("top emoji = %+v prefix=%q", sugg.Items[0], sugg.Prefix)
	}

	// ApplyCompletion replaces :roc with 🚀
	comp, err := wrapped.ApplyCompletion(sdk.Context{}, []string{"ship it :roc"}, 0, len("ship it :roc"), sugg.Items[0], sugg.Prefix)
	if err != nil {
		t.Fatalf("emoji ApplyCompletion err: %v", err)
	}
	if len(comp.Lines) != 1 || comp.Lines[0] != "ship it 🚀" {
		t.Fatalf("completed line = %q, want %q", comp.Lines, "ship it 🚀")
	}

	// Fresh live description
	snap := &snapshot{idleLoaded: true, isIdle: true}
	if got := snap.liveDescription("fresh"); got != "Fresh: ready" {
		t.Fatalf("fresh idle desc = %q", got)
	}
	snap.isIdle = false
	if got := snap.liveDescription("fresh"); got != "Fresh: unavailable while streaming" {
		t.Fatalf("fresh busy desc = %q", got)
	}
}
