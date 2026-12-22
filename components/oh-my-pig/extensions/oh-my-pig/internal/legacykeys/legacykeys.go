// Package legacykeys lets components that compare raw key bytes answer keys
// a terminal reports in Kitty CSI-u or modifyOtherKeys form.
package legacykeys

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// legacyKeyBytes is what each plain key sends without the Kitty keyboard
// protocol, by pi-tui key id.
var legacyKeyBytes = map[string]string{
	"escape": "\x1b", "enter": "\r", "tab": "\t", "shift+tab": "\x1b[Z",
	"backspace": "\x7f", "space": " ", "delete": "\x1b[3~",
	"up": "\x1b[A", "down": "\x1b[B", "right": "\x1b[C", "left": "\x1b[D",
	"home": "\x1b[H", "end": "\x1b[F", "pageUp": "\x1b[5~", "pageDown": "\x1b[6~",
}

// kittyForm reports whether data is one key in a form only the Kitty keyboard
// protocol or xterm's modifyOtherKeys produce: CSI ... u, a CSI key with an
// event type or alternate key (a ':' among its parameters), or CSI 27 ; m ; c ~.
// Legacy sequences, text and pastes are not.
func kittyForm(data string) bool {
	body, ok := strings.CutPrefix(data, "\x1b[")
	if !ok || len(body) < 2 || strings.ContainsAny(body, "\x1b\x07") {
		return false
	}
	final := body[len(body)-1]
	params := body[:len(body)-1]
	for i := 0; i < len(params); i++ {
		if c := params[i]; (c < '0' || c > '9') && c != ';' && c != ':' {
			return false
		}
	}
	switch {
	case final == 'u':
		return true
	case final == '~' && strings.HasPrefix(params, "27;"):
		return true
	case strings.Contains(params, ":"):
		return (final >= 'A' && final <= 'Z') || final == '~'
	}
	return false
}

// Data turns one key event in Kitty CSI-u or modifyOtherKeys form into the
// bytes the same key sends without those protocols, so a component that
// compares raw bytes ("\x1b" for Escape) sees the key a terminal with the
// Kitty protocol on reports as "\x1b[27u". Key releases are dropped (ok
// false). Everything else passes through unchanged: legacy sequences, typed
// text, pastes, and chords that have no legacy bytes (ctrl+enter, ctrl+up).
func Data(data string) (out string, ok bool) {
	if !kittyForm(data) {
		return data, true
	}
	if tui.IsKeyRelease(data) {
		return "", false
	}
	id, _ := tui.ParseKey(data)
	key := string(id)
	if legacy, has := legacyKeyBytes[key]; has {
		return legacy, true
	}
	if rest, isCtrl := strings.CutPrefix(key, "ctrl+"); isCtrl && len(rest) == 1 && rest[0] >= 'a' && rest[0] <= 'z' {
		return string(rune(rest[0] - 'a' + 1)), true
	}
	if rest, isAlt := strings.CutPrefix(key, "alt+"); isAlt && len(rest) == 1 && rest[0] > ' ' && rest[0] < 0x7f {
		return "\x1b" + rest, true
	}
	// A character key, Latin or not; pi-tui names only some of them.
	if ch, printable := tui.DecodePrintableKey(data); printable {
		// A shifted key reported without its shifted form is the base
		// character: the legacy bytes are its upper case.
		if r, size := utf8.DecodeRuneInString(ch); size == len(ch) && unicode.IsLower(r) && shiftOnly(data) {
			return string(unicode.ToUpper(r)), true
		}
		return ch, true
	}
	return data, true
}

// shiftOnly reports whether a CSI-u key carries the shift modifier alone
// (its modifier field is 2).
func shiftOnly(data string) bool {
	body := strings.TrimSuffix(strings.TrimPrefix(data, "\x1b["), "u")
	fields := strings.Split(body, ";")
	if len(fields) < 2 {
		return false
	}
	mod, _, _ := strings.Cut(fields[1], ":")
	return mod == "2"
}

// legacyKeyComponent hands its component Data's bytes.
type legacyKeyComponent struct{ inner sdk.RemoteComponent }

// Wrap wraps a component whose HandleInput compares raw legacy bytes so
// it also answers keys sent in Kitty CSI-u or modifyOtherKeys form.
func Wrap(comp sdk.RemoteComponent) sdk.RemoteComponent {
	return &legacyKeyComponent{inner: comp}
}

func (c *legacyKeyComponent) Render(width int) []string { return c.inner.Render(width) }

func (c *legacyKeyComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	legacy, ok := Data(data)
	if !ok {
		return sdk.RemoteComponentResult{}, nil
	}
	return c.inner.HandleInput(legacy)
}

// The optional component interfaces reach the wrapped component.

func (c *legacyKeyComponent) SetInvalidate(fn func()) {
	if v, ok := c.inner.(sdk.RemoteComponentInvalidator); ok {
		v.SetInvalidate(fn)
	}
}

func (c *legacyKeyComponent) Dispose() {
	if v, ok := c.inner.(sdk.RemoteComponentDisposer); ok {
		v.Dispose()
	}
}

func (c *legacyKeyComponent) Invalidate() {
	if v, ok := c.inner.(sdk.RemoteComponentInvalidateHandler); ok {
		v.Invalidate()
	}
}

func (c *legacyKeyComponent) SetFocused(focused bool) {
	if v, ok := c.inner.(interface{ SetFocused(bool) }); ok {
		v.SetFocused(focused)
	}
}

// Of is Wrap for a component held as any; a value that is not
// a component is returned as it is.
func Of(comp any) any {
	if _, wrapped := comp.(*legacyKeyComponent); wrapped {
		return comp
	}
	if c, ok := comp.(sdk.RemoteComponent); ok {
		return Wrap(c)
	}
	return comp
}
