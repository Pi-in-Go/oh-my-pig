package shell

import (
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestBashReapBackgroundSetting(t *testing.T) {
	origSetting := Setting
	t.Cleanup(func() { Setting = origSetting })

	var ctx sdk.Context
	// Default (unset) -> true.
	Setting = func(_ sdk.Context, _ string) any { return nil }
	if !shouldReapBackground(ctx, false) {
		t.Fatal("expected bash.reapBackground default true")
	}

	// Explicit false -> false (disables PGID tracking/reap on EndSession).
	Setting = func(_ sdk.Context, key string) any {
		if key == "bash.reapBackground" {
			return false
		}
		return nil
	}
	if shouldReapBackground(ctx, false) {
		t.Fatal("expected bash.reapBackground=false to disable reaping")
	}

	// Explicit true -> true.
	Setting = func(_ sdk.Context, key string) any {
		if key == "bash.reapBackground" {
			return true
		}
		return nil
	}
	if !shouldReapBackground(ctx, false) {
		t.Fatal("expected bash.reapBackground=true to enable reaping")
	}
}
