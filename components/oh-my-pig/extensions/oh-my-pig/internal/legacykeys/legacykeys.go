// Package legacykeys lets components that compare raw key bytes answer keys
// a terminal reports in Kitty CSI-u or modifyOtherKeys form.
package legacykeys

import (
	"strings"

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

// Data turns one key event in Kitty CSI-u or modifyOtherKeys form
// into the bytes the same key sends without those protocols, so a component
// that compares raw bytes ("\x1b" for Escape) sees the key a terminal with the
// Kitty protocol on reports as "\x1b[27u". Key releases are dropped (ok
// false). Anything else, legacy input included, passes through unchanged.
func Data(data string) (out string, ok bool) {
	if !strings.HasPrefix(data, "\x1b[") {
		return data, true
	}
	if tui.IsKeyRelease(data) {
		return "", false
	}
	id, parsed := tui.ParseKey(data)
	if !parsed {
		return data, true
	}
	key := string(id)
	if legacy, has := legacyKeyBytes[key]; has {
		return legacy, true
	}
	if rest, isCtrl := strings.CutPrefix(key, "ctrl+"); isCtrl && len(rest) == 1 && rest[0] >= 'a' && rest[0] <= 'z' {
		return string(rune(rest[0] - 'a' + 1)), true
	}
	if rest, isShift := strings.CutPrefix(key, "shift+"); isShift && len(rest) == 1 && rest[0] >= 'a' && rest[0] <= 'z' {
		return strings.ToUpper(rest), true
	}
	if ch, printable := tui.DecodePrintableKey(data); printable {
		return ch, true
	}
	return data, true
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
