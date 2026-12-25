package modes

import "testing"

// The Escape chain (cancel /btw, /omfg, /cleanse, /loop) answers Escape in
// Kitty form too, and never a key release or another key.
func TestIsEscapeInput(t *testing.T) {
	for in, want := range map[string]bool{
		"\x1b": true, "\x1b[27u": true, "\x1b[27;1:1u": true,
		"\x1b[27;1:3u": false, "\x1b[27;2u": false, "\x1b[A": false, "\x1b[200~\x1b[27u\x1b[201~": false, "q": false,
	} {
		if got := isEscapeInput(in); got != want {
			t.Errorf("isEscapeInput(%q) = %v", in, got)
		}
	}
}
