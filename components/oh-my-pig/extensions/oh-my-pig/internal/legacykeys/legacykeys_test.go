package legacykeys

import (
	"testing"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

// A terminal with the Kitty keyboard protocol on (Tern, kitty, ghostty)
// reports Escape as CSI 27 u; the overlays compare "\x1b".
func TestData(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[27u":       "\x1b",
		"\x1b[27;1:1u":   "\x1b",
		"\x1b[13u":       "\r",
		"\x1b[9u":        "\t",
		"\x1b[9;2u":      "\x1b[Z",
		"\x1b[127u":      "\x7f",
		"\x1b[32u":       " ",
		"\x1b[99;5u":     "\x03",
		"\x1b[106u":      "j",
		"\x1b[103;2u":    "G",
		"\x1b[103:71;2u": "G",
		"\x1b[1;1:2B":    "\x1b[B",
		"\x1b[B":         "\x1b[B",
		"\x1b[5~":        "\x1b[5~",
		"\x1b":           "\x1b",
		"q":              "q",
		"\x1b[13;5u":     "\x1b[13;5u",
		"\x1b[200~x":     "\x1b[200~x",
		"\x1b[27;5;13~":  "\x1b[27;5;13~",
	} {
		got, ok := Data(in)
		if !ok || got != want {
			t.Errorf("Data(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	if got, ok := Data("\x1b[27;1:3u"); ok {
		t.Errorf("key release passed as %q", got)
	}
}

type rawEscComponent struct{ invalidated, disposed bool }

func (c *rawEscComponent) Render(int) []string { return []string{"x"} }
func (c *rawEscComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	return sdk.RemoteComponentResult{Done: data == "\x1b"}, nil
}
func (c *rawEscComponent) SetInvalidate(func()) { c.invalidated = true }
func (c *rawEscComponent) Dispose()             { c.disposed = true }

func TestLegacyKeysClosesOnKittyEscape(t *testing.T) {
	inner := &rawEscComponent{}
	comp := Wrap(inner)
	if res, _ := inner.HandleInput("\x1b[27u"); res.Done {
		t.Fatal("the bare component should not know CSI 27 u")
	}
	if res, err := comp.HandleInput("\x1b[27u"); err != nil || !res.Done {
		t.Fatalf("wrapped Escape = %+v, %v", res, err)
	}
	if res, _ := comp.HandleInput("\x1b[27;1:3u"); res.Done {
		t.Fatal("a key release closed the component")
	}
	comp.(sdk.RemoteComponentInvalidator).SetInvalidate(func() {})
	comp.(sdk.RemoteComponentDisposer).Dispose()
	if !inner.invalidated || !inner.disposed {
		t.Fatalf("optional interfaces not forwarded: %+v", inner)
	}
}

// What must reach a component exactly as the terminal sent it.
func TestDataLeavesOtherInputIntact(t *testing.T) {
	for _, in := range []string{
		// Pastes, also ones that carry escape sequences or look like keys.
		"\x1b[200~hello\x1b[201~",
		"\x1b[200~\x1b[27u\x1b[201~",
		"\x1b[200~a\x1b[31mb\x1b[0m;1:3u\x1b[201~",
		"\x1b[27u\x1b[27u",
		// Legacy navigation and function keys, with and without modifiers.
		"\x1b[A", "\x1b[1~", "\x1b[4~", "\x1b[H", "\x1b[F", "\x1bOH", "\x1bOF", "\x1b[Z",
		"\x1b[1;5A", "\x1b[1;2B", "\x1b[1;3C", "\x1b[5;5~", "\x1b[3;2~",
		"\x1bOP", "\x1b[15~", "\x1b[15;5~", "\x1b[24~",
		// Legacy control bytes and alt chords the overlays bind.
		"\x03", "\x06", "\x02", "\x11", "\x0f", "\x15", "\x08", "\x7f", "\r", "\n", "\t",
		"\x1bu", "\x1bt", "\x1bl", "\x1bd", "\x1ba",
		// Text.
		"q", "G", "/", "д", "Д", "日", "é", "hello",
		// Mouse and focus reports.
		"\x1b[<0;10;5M", "\x1b[I", "\x1b[O",
	} {
		if got, ok := Data(in); !ok || got != in {
			t.Errorf("Data(%q) = %q, %v; want it unchanged", in, got, ok)
		}
	}
}

// Kitty-form keys become the bytes the overlays compare.
func TestDataDecodesKittyForms(t *testing.T) {
	for in, want := range map[string]string{
		// Non-Latin and shifted characters.
		"\x1b[1076u":        "д",
		"\x1b[1076;2u":      "Д",
		"\x1b[1076:1044;2u": "Д",
		"\x1b[233u":         "é",
		"\x1b[26085u":       "日",
		"\x1b[47u":          "/",
		"\x1b[49;2u":        "1",
		"\x1b[49:33;2u":     "!",
		"\x1b[113;2u":       "Q",
		// Ctrl and alt chords the overlays bind.
		"\x1b[102;5u": "\x06", "\x1b[98;5u": "\x02", "\x1b[113;5u": "\x11", "\x1b[111;5u": "\x0f", "\x1b[117;5u": "\x15",
		"\x1b[117;3u": "\x1bu", "\x1b[116;3u": "\x1bt", "\x1b[108;3u": "\x1bl", "\x1b[100;3u": "\x1bd", "\x1b[97;3u": "\x1ba",
		// Functional keys with an event type; repeats count as presses.
		"\x1b[1;1:1A": "\x1b[A", "\x1b[1;1:2B": "\x1b[B", "\x1b[5;1:1~": "\x1b[5~", "\x1b[1;1:1H": "\x1b[H",
		"\x1b[13;1:2u": "\r", "\x1b[9;2:1u": "\x1b[Z",
		// modifyOtherKeys.
		"\x1b[27;5;99~": "\x03",
		// Chords with no legacy bytes stay as they are.
		"\x1b[13;5u": "\x1b[13;5u", "\x1b[1;5:1A": "\x1b[1;5:1A", "\x1b[27;2u": "\x1b[27;2u",
	} {
		if got, ok := Data(in); !ok || got != want {
			t.Errorf("Data(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, release := range []string{"\x1b[27;1:3u", "\x1b[97;1:3u", "\x1b[1;1:3A", "\x1b[5;1:3~"} {
		if got, ok := Data(release); ok {
			t.Errorf("release %q passed as %q", release, got)
		}
	}
}
