package ansi

import (
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// omp v19.8.8 shows the draft's mode in the brand's place on the status line.
func TestStatusLineShowsTheDraftsModeInTheBrandsPlace(t *testing.T) {
	line := func(d StatusLineData) string {
		return StripANSI(strings.Join(RenderStatusLine(sdk.UITheme{}, d, 120), "\n"))
	}
	base := StatusLineData{ModelName: "m1", SymbolPreset: "ascii"}
	if got := line(base); !strings.Contains(got, asciiSymbolSet.iconOmp) {
		t.Fatalf("a prompt draft keeps the brand: %q", got)
	}
	for _, tc := range []struct {
		draft StatusDraftMode
		want  string
	}{
		{StatusDraftMode{Kind: "bash"}, "sh"},
		{StatusDraftMode{Kind: "python", Excluded: true}, "py"},
		{StatusDraftMode{Kind: "btw"}, "btw"},
		{StatusDraftMode{Kind: "tangent", ID: "T1"}, "@ T1"},
	} {
		d := base
		d.Draft = &tc.draft
		got := line(d)
		if !strings.Contains(got, tc.want) || strings.Contains(got, asciiSymbolSet.iconOmp+" ") {
			t.Errorf("draft %+v: status line %q, want %q in the brand's place", tc.draft, got, tc.want)
		}
	}

	// A bar without the brand leads with the mode.
	d := base
	d.Preset, d.LeftSegments, d.RightSegments = "custom", []string{"model"}, []string{"path"}
	d.Draft = &StatusDraftMode{Kind: "bash"}
	spec := resolveStatusPreset(d)
	segs := paletteFromTheme(sdk.UITheme{}).buildStatusSegmentsWithPriority(d, spec, activeSymbolsFor("ascii"), false, false)
	if len(segs) == 0 || segs[0].key != "draft" || StripANSI(segs[0].text) != "sh" {
		t.Fatalf("a bar without the brand: first segment %+v", segs)
	}
}

func TestDraftModeFromText(t *testing.T) {
	for text, want := range map[string]*StatusDraftMode{
		"":       nil,
		"hello":  nil,
		"!ls":    {Kind: "bash"},
		"  !!ls": {Kind: "bash", Excluded: true},
		"$1+1":   {Kind: "python"},
		"$$x":    {Kind: "python", Excluded: true},
	} {
		got := DraftModeFromText(text)
		if (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Errorf("DraftModeFromText(%q) = %+v, want %+v", text, got, want)
		}
	}
}

// The symbols omp v19.8.8 added exist in every preset (the ASCII preset
// leaves four of the /debug icons empty, as omp does).
func TestV1988SymbolsArePresent(t *testing.T) {
	for name, s := range map[string]symbolSet{"unicode": unicodeSymbolSet, "nerd": nerdSymbolSet, "ascii": asciiSymbolSet} {
		for field, v := range map[string]string{
			"iconCommit": s.iconCommit, "contextShrink": s.contextShrink, "langShell": s.langShell, "langPython": s.langPython,
			"mdCalloutBar": s.mdCalloutBar, "mdNote": s.mdNote, "mdTip": s.mdTip, "mdImportant": s.mdImportant,
			"mdWarning": s.mdWarning, "mdCaution": s.mdCaution, "mdInsight": s.mdInsight, "mdFold": s.mdFold,
		} {
			if v == "" {
				t.Errorf("%s preset has no %s", name, field)
			}
		}
		if name != "ascii" && (s.iconFlame == "" || s.iconRam == "" || s.iconList == "" || s.iconTerminal == "") {
			t.Errorf("%s preset lacks a /debug icon", name)
		}
	}
}

// The editor tells the status line its draft's mode as it draws.
func TestEditorNotesItsDraftMode(t *testing.T) {
	st := &chromeState{}
	st.noteDraft(draftModeOfContent([]string{"\x1b[7m!\x1b[27mls   "}))
	if st.data.Draft == nil || *st.data.Draft != (StatusDraftMode{Kind: "bash"}) {
		t.Fatalf("draft after a shell row = %+v", st.data.Draft)
	}
	st.noteDraft(draftModeOfContent([]string{"hello"}))
	if st.data.Draft != nil {
		t.Fatalf("draft after a prompt row = %+v", st.data.Draft)
	}
}
