package ansi

import "testing"

// omp v19.8.8: a card code has up to 8 characters; a longer one is shortened.
func TestTitleCodesUpToEightCharacters(t *testing.T) {
	for reply, want := range map[string]string{
		`<title emoji="🧪" code="PROVIDER">Fix provider fallback</title>`:      "🧪 PROVIDER: Fix provider fallback",
		`<title emoji="🧪" code="NOTIFICATIONS">Fix notification bell</title>`: "🧪 NTFCTNS: Fix notification bell",
		`<title>🧪 PROVIDER: Fix provider fallback</title>`:                    "🧪 PROVIDER: Fix provider fallback",
		`<title emoji="🧪">PROVIDER Fix provider fallback</title>`:             "🧪 PROVIDER: Fix provider fallback",
	} {
		if got := parseCardTitleReply(reply); got != want {
			t.Errorf("parseCardTitleReply(%q) = %q, want %q", reply, got, want)
		}
	}
}
