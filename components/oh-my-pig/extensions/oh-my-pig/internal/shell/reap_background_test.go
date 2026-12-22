package shell

import (
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// v19.8.8 removed `bash.reapBackground`: an interactive session always stops
// the shell children it left, and the setting can no longer turn that off.
func TestBashReapBackgroundIgnoresTheRemovedSetting(t *testing.T) {
	origSetting := Setting
	t.Cleanup(func() { Setting = origSetting })

	var ctx sdk.Context
	Setting = func(_ sdk.Context, _ string) any { return nil }
	if !shouldReapBackground(ctx, false) {
		t.Fatal("an interactive session must reap its background children")
	}
	Setting = func(_ sdk.Context, key string) any {
		if key == "bash.reapBackground" {
			return false
		}
		return nil
	}
	if !shouldReapBackground(ctx, false) {
		t.Fatal("bash.reapBackground=false still disables reaping")
	}
}
