package providerwire

import (
	"reflect"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// upstream: packages/coding-agent/src/config/settings.ts #sessionPresetValues, #mergeOwnLayers (1a0cab27e2)
func TestSessionModelPresetOverridesConfigRoles(t *testing.T) {
	resetGlobals(t)
	prevSession := SessionPreset
	t.Cleanup(func() { SessionPreset = prevSession })
	SessionPreset = nil

	cfg := map[string]any{
		"modelRoles": map[string]any{"default": "anthropic/claude-sonnet-4-5", "smol": "anthropic/claude-haiku-4-5", "plan": "anthropic/claude-opus-4-8"},
		"modelPresets": map[string]any{
			"cheap": map[string]any{"modelRoles": map[string]any{"default": "openai/gpt-5.4-mini", "plan": nil}},
			"bad":   map[string]any{"modelRoles": "nope"},
		},
	}
	Setting = func(_ sdk.Context, key string) any { return cfg[key] }
	var ctx sdk.Context
	str := func(s string) *string { return &s }

	// No preset: config roles.
	config := map[string]string{"default": "anthropic/claude-sonnet-4-5", "smol": "anthropic/claude-haiku-4-5", "plan": "anthropic/claude-opus-4-8"}
	if got := configuredModelRoles(ctx); !reflect.DeepEqual(got, config) {
		t.Fatalf("no preset: %v", got)
	}

	// `modelPreset` names the preset new sessions start on: its roles win, a
	// null role is unset even though config assigns it, and roles it leaves
	// out come from config.
	cfg["modelPreset"] = "cheap"
	onCheap := map[string]string{"default": "openai/gpt-5.4-mini", "smol": "anthropic/claude-haiku-4-5"}
	if got := configuredModelRoles(ctx); !reflect.DeepEqual(got, onCheap) {
		t.Fatalf("configured preset: %v", got)
	}
	// A configured preset that no longer exists, or is malformed, changes nothing.
	for _, name := range []string{"gone", "bad"} {
		cfg["modelPreset"] = name
		if got := configuredModelRoles(ctx); !reflect.DeepEqual(got, config) {
			t.Fatalf("preset %q: %v", name, got)
		}
	}

	// What the session recorded wins over `modelPreset`.
	cfg["modelPreset"] = "cheap"
	SessionPreset = func(sdk.Context) (*SessionModelPreset, bool) { return nil, true }
	if got := configuredModelRoles(ctx); !reflect.DeepEqual(got, config) {
		t.Fatalf("session left its preset: %v", got)
	}
	// The session's own edits sit over the preset.
	SessionPreset = func(sdk.Context) (*SessionModelPreset, bool) {
		return &SessionModelPreset{Preset: "cheap", Roles: map[string]*string{"smol": nil, "commit": str("openai/gpt-5.4-nano")}}, true
	}
	want := map[string]string{"default": "openai/gpt-5.4-mini", "commit": "openai/gpt-5.4-nano"}
	if got := configuredModelRoles(ctx); !reflect.DeepEqual(got, want) {
		t.Fatalf("session edits: %v", got)
	}
	// Edits with no preset apply over config roles (modelRoleStorage: session).
	SessionPreset = func(sdk.Context) (*SessionModelPreset, bool) {
		return &SessionModelPreset{Roles: map[string]*string{"plan": str("openai/gpt-5.4")}}, true
	}
	want = map[string]string{"default": "anthropic/claude-sonnet-4-5", "smol": "anthropic/claude-haiku-4-5", "plan": "openai/gpt-5.4"}
	if got := configuredModelRoles(ctx); !reflect.DeepEqual(got, want) {
		t.Fatalf("edits on no preset: %v", got)
	}
	// On a deleted preset with no edits the session is on config roles alone.
	SessionPreset = func(sdk.Context) (*SessionModelPreset, bool) { return &SessionModelPreset{Preset: "gone"}, true }
	if got := configuredModelRoles(ctx); !reflect.DeepEqual(got, config) {
		t.Fatalf("deleted preset: %v", got)
	}
	// Nothing recorded: back to `modelPreset`.
	SessionPreset = func(sdk.Context) (*SessionModelPreset, bool) { return nil, false }
	if got := configuredModelRoles(ctx); !reflect.DeepEqual(got, onCheap) {
		t.Fatalf("nothing recorded: %v", got)
	}

	// Layering an already layered map changes nothing.
	presetRoles, _ := presetModelRoles(ctx, "cheap")
	once := EffectiveModelRoles(config, presetRoles, nil)
	if twice := EffectiveModelRoles(once, presetRoles, nil); !reflect.DeepEqual(once, twice) || !reflect.DeepEqual(once, onCheap) {
		t.Fatalf("once %v twice %v", once, twice)
	}
	if _, ok := config["plan"]; !ok {
		t.Fatalf("config map was modified")
	}
}
