package providerwire

import (
	"testing"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

func TestTextToolCallConsentRules(t *testing.T) {
	resetGlobals(t)
	record := map[string]any{}
	global := false
	Setting = func(_ sdk.Context, key string) any {
		switch key {
		case "tools.textToolCallModels":
			return record
		case "tools.textToolCalls":
			return global
		}
		return nil
	}
	OperatorSetting = Setting
	var ctx sdk.Context
	if TextToolCallsAllowed(ctx, "openai", "gpt") {
		t.Fatal("known native host must never allow text tool calls")
	}
	if TextToolCallsAllowed(ctx, "acme", "m1") {
		t.Fatal("default must be off")
	}
	global = true
	if !TextToolCallsAllowed(ctx, "acme", "m1") {
		t.Fatal("global tools.textToolCalls=true must allow")
	}
	record["acme/m1"] = false
	if TextToolCallsAllowed(ctx, "acme", "m1") {
		t.Fatal("per-model false must override global true")
	}
	record["acme/m2"] = true
	global = false
	if !TextToolCallsAllowed(ctx, "acme", "m2") {
		t.Fatal("per-model true must override global false")
	}
	status := TextToolCallConsentStatus(ctx, "acme", "m2")
	if status == "" {
		t.Fatal("status must not be empty")
	}
	if got := TextToolCallConsentStatus(ctx, "openai", "gpt"); got == "" || !contains(got, "cannot be turned on") {
		t.Fatalf("native host status = %q", got)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
