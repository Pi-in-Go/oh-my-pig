package slashui

import (
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestMentionPickerTabsAndScopes(t *testing.T) {
	base := &sdk.AutocompleteProvider{
		GetSuggestions: func(_ sdk.Context, lines []string, _, _ int, _ bool) (*sdk.AutocompleteSuggestions, error) {
			if len(lines) > 0 && strings.HasPrefix(lines[0], "@") {
				return &sdk.AutocompleteSuggestions{
					Prefix: lines[0],
					Items: []sdk.AutocompleteItem{
						{Value: "@notes.txt", Label: "notes.txt", Description: "notes.txt"},
					},
				}, nil
			}
			return nil, nil
		},
	}
	wrapped := WrapProvider(base, nil)

	// Bare `@` returns the category tab bar followed by file matches.
	sugg, err := wrapped.GetSuggestions(sdk.Context{}, []string{"@"}, 0, 1, false)
	if err != nil || sugg == nil {
		t.Fatalf("expected mention suggestions for @, got sugg=%v err=%v", sugg, err)
	}
	if len(sugg.Items) < 2 {
		t.Fatalf("expected tab row + file item, got %+v", sugg.Items)
	}
	wantTabs := "Files  ✦ Models  ≡ Chat  ⎇ Git  ⌁ MCP  ⇢ SSH  🔒 Secrets"
	if sugg.Items[0].Icon != "·" || sugg.Items[0].Label != wantTabs {
		t.Fatalf("tab bar = (icon=%q, label=%q), want (icon=%q, label=%q)", sugg.Items[0].Icon, sugg.Items[0].Label, "·", wantTabs)
	}
	if sugg.Items[1].Label != "notes.txt" || sugg.Items[1].Icon != "·" {
		t.Fatalf("file item = %+v, want notes.txt with · icon", sugg.Items[1])
	}

	// Empty scope (e.g. `@s:` with no secrets) shows "No matching mentions".
	emptySugg, err := wrapped.GetSuggestions(sdk.Context{}, []string{"@s:"}, 0, 3, false)
	if err != nil || emptySugg == nil || len(emptySugg.Items) != 2 {
		t.Fatalf("expected tab row + empty row for @s:, got %+v err=%v", emptySugg, err)
	}
	if emptySugg.Items[1].Label != "No matching mentions" {
		t.Fatalf("empty row = %q, want %q", emptySugg.Items[1].Label, "No matching mentions")
	}

	// Accepting the tab header row cycles scope `@` -> `@m:`.
	comp, err := wrapped.ApplyCompletion(sdk.Context{}, []string{"@"}, 0, 1, sugg.Items[0], "@")
	if err != nil {
		t.Fatalf("ApplyCompletion tab row err: %v", err)
	}
	if len(comp.Lines) != 1 || comp.Lines[0] != "@m:" {
		t.Fatalf("cycled scope = %q, want %q", comp.Lines, "@m:")
	}
}

func TestSlashMoMatchesUpstreamAndHidesAliases(t *testing.T) {
	raw := []sdk.AutocompleteItem{
		{Value: "model", Label: "model", Description: "Switch model for this session"},
		{Value: "modelpreset", Label: "modelpreset", Description: "Save and switch model presets (role models + thinking level)"},
		{Value: "move", Label: "move", Description: "Move the current session to a different directory"},
		{Value: "cd", Label: "cd", Description: "Move the current session to a different directory"},
		{Value: "memory", Label: "memory", Description: "Inspect and operate memory maintenance"},
		{Value: "remove-dir", Label: "remove-dir", Description: "Remove a workspace directory from this session"},
		{Value: "wt", Label: "wt", Description: "Move this session into a new worktree, changes included"},
		{Value: "goal", Label: "goal", Description: "Toggle goal mode (persistent autonomous objective for this session)"},
		{Value: "plan", Label: "plan", Description: "Toggle plan mode (agent plans before executing)"},
		{Value: "plan-review", Label: "plan-review", Description: "Re-open the plan review for the latest plan (plan mode only)"},
		{Value: "vibe", Label: "vibe", Description: "Toggle vibe mode (direct persistent fast/good worker sessions; read-only toolset)"},
		// PiG-only commands that must sort after all omp commands:
		{Value: "scoped-models", Label: "scoped-models", Description: "Enable/disable models for Ctrl+P cycling"},
		{Value: "import", Label: "import", Description: "Import a JSONL session, preserving its ID and working directory"},
		{Value: "import-omp", Label: "import-omp", Description: "Import and switch to an omp session JSONL"},
	}

	entries := buildCandidates(raw, nil, nil)
	got := rankSlashCommands(entries, "mo")

	wantTop10 := []string{
		"model", "modelpreset", "move", "memory", "remove-dir",
		"wt", "goal", "plan", "plan-review", "vibe",
	}
	if len(got) < len(wantTop10) {
		t.Fatalf("expected at least %d items, got %d: %+v", len(wantTop10), len(got), got)
	}
	for i, want := range wantTop10 {
		if got[i].Value != want {
			t.Fatalf("rank[%d] = %q, want %q (full: %v)", i, got[i].Value, want, got)
		}
	}
	// Standalone `cd` alias must not appear alongside `move`.
	for _, it := range got {
		if it.Value == "cd" {
			t.Fatalf("standalone alias 'cd' leaked into /mo results")
		}
	}
}
