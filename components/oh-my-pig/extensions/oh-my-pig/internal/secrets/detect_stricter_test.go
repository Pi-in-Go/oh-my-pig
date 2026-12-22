package secrets

import "testing"

// omp v19.8.8 reads a word ending in a number as part of a readable name, so it
// passes keys made of such groups. The port redacts detected pastes on its own,
// so it keeps the older, stricter rule.
func TestDetectKeepsFlaggingWordNumberGroups(t *testing.T) {
	const key = "abc123-def456-ghi789-jkl012"
	got := DetectSecrets(key)
	if len(got) != 1 || got[0].Kind != KindHighEntropy || got[0].Value != key {
		t.Fatalf("%q should be one high-entropy token, got %+v", key, got)
	}
}
