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
