package tern

import "testing"

// omp v19.8.8 lets a card code have up to 8 characters and shortens a longer
// one instead of dropping the card.
func TestCardCodesUpToEightCharacters(t *testing.T) {
	for reply, want := range map[string]string{
		`<title emoji="🧪" code="FLAKY">Fix flaky park tests</title>`:           "🧪 FLAKY: Fix flaky park tests",
		`<title emoji="🧪" code="PROVIDER">Fix provider fallback</title>`:       "🧪 PROVIDER: Fix provider fallback",
		`<title emoji="🧪" code="NOTIFICATIONS">Fix notification bell</title>`:  "🧪 NTFCTNS: Fix notification bell",
		`<title emoji="🧪" code="ABCDEFGHIJKL">Sort the long alphabet</title>`:  "🧪 ABCDFGHJ: Sort the long alphabet",
		`<title>🧪 PROVIDER: Fix provider fallback</title>`:                     "🧪 PROVIDER: Fix provider fallback",
		`<title emoji="🧪">PROVIDER Fix provider fallback</title>`:              "🧪 PROVIDER: Fix provider fallback",
	} {
		got, ok := ParseCardTitleReply(reply, TitleIconsEmoji, "", nil)
		if !ok || got != want {
			t.Errorf("ParseCardTitleReply(%q) = %q, %v; want %q", reply, got, ok, want)
		}
	}
	if parts, ok := SplitCardTitle("🧪 PROVIDER: Fix provider fallback"); !ok || parts.Code != "PROVIDER" {
		t.Errorf("SplitCardTitle on an 8-character code = %+v, %v", parts, ok)
	}
	if _, ok := SplitCardTitle("🧪 PROVIDERS: Fix provider fallback"); ok {
		t.Error("a 9-character code read as a card")
	}
}
