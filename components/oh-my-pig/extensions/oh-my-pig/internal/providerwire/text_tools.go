package providerwire

import (
	"fmt"
	"strings"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

// Plain-text tool call consent (omp v19.8.12):
// upstream: packages/coding-agent/src/session/text-tool-call-consent.ts,
//           packages/coding-agent/src/slash-commands/builtin-modes.ts /text-tools.

// toolCallRecord returns a mutable copy of the tools.textToolCallModels record.
func toolCallRecord(ctx sdk.Context) map[string]any {
	out := map[string]any{}
	reader := OperatorSetting
	if reader == nil {
		reader = Setting
	}
	if reader == nil {
		return out
	}
	if raw, ok := reader(ctx, "tools.textToolCallModels").(map[string]any); ok {
		for k, v := range raw {
			out[k] = v
		}
	}
	return out
}

// modelKey is the key of a model in tools.textToolCallModels.
func modelKey(provider, id string) string {
	return strings.TrimSpace(provider) + "/" + strings.TrimSpace(id)
}

// knownNativeToolCallProviders are hosts known to support regular tool calls,
// where a plain-text call can never stand in for one.
// upstream: packages/catalog/src/compat/native-tool-calls.ts
var knownNativeToolCallProviders = map[string]bool{
	"openai":          true,
	"anthropic":       true,
	"google":          true,
	"deepseek":        true,
	"moonshot":        true,
	"kimi":            true,
	"kimi-code":       true,
	"kimi-code-oauth": true,
	"xai":             true,
}

// HasKnownNativeToolCalls reports whether provider is a host known to support
// native tool calls.
func HasKnownNativeToolCalls(provider string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	return knownNativeToolCallProviders[p]
}

// TextToolCallsAllowed reports whether calls a model writes as text run.
// Never on a host known to support native ones; otherwise its own entry in
// tools.textToolCallModels decides; otherwise tools.textToolCalls (default off).
func TextToolCallsAllowed(ctx sdk.Context, provider, id string) bool {
	if HasKnownNativeToolCalls(provider) {
		return false
	}
	reader := OperatorSetting
	if reader == nil {
		reader = Setting
	}
	if reader != nil {
		if entry, ok := toolCallRecord(ctx)[modelKey(provider, id)].(bool); ok {
			return entry
		}
		if b, ok := reader(ctx, "tools.textToolCalls").(bool); ok {
			return b
		}
	}
	return false
}

// TextToolCallConsentStatus is the one-line /text-tools status for a model.
func TextToolCallConsentStatus(ctx sdk.Context, provider, id string) string {
	key := modelKey(provider, id)
	if HasKnownNativeToolCalls(provider) {
		return fmt.Sprintf("Text tool calls for %s: off. This host supports regular tool calls, so they cannot be turned on.", key)
	}
	state := fmt.Sprintf("Text tool calls for %s: off", key)
	if TextToolCallsAllowed(ctx, provider, id) {
		state = fmt.Sprintf("Text tool calls for %s: on (dangerous)", key)
	}
	_, own := toolCallRecord(ctx)[key]
	if own {
		return state + ", set for this model."
	}
	return state + "."
}

func (m *manager) setTextToolCallConsent(ctx sdk.Context, provider, id string, allowed bool) error {
	if SetSetting == nil {
		return fmt.Errorf("settings are unavailable")
	}
	rec := toolCallRecord(ctx)
	rec[modelKey(provider, id)] = allowed
	return SetSetting(ctx, "tools.textToolCallModels", rec, true)
}

func (m *manager) resetTextToolCallConsent(ctx sdk.Context, provider, id string) error {
	if SetSetting == nil {
		return fmt.Errorf("settings are unavailable")
	}
	rec := toolCallRecord(ctx)
	delete(rec, modelKey(provider, id))
	return SetSetting(ctx, "tools.textToolCallModels", rec, true)
}

func (m *manager) currentModel(ctx sdk.Context) (provider, id string, ok bool) {
	var info *sdk.ModelInfo
	if m != nil {
		info, _ = ctx.GetModelInfo()
	}
	if info == nil || strings.TrimSpace(info.ID) == "" {
		return "", "", false
	}
	return info.Provider, info.ID, true
}

func (m *manager) handleTextToolsCommand(ctx sdk.Context, args string) error {
	arg := strings.ToLower(strings.TrimSpace(args))
	provider, id, ok := m.currentModel(ctx)
	if !ok {
		notify(ctx, "No model selected.", "error")
		return nil
	}
	if arg == "on" && HasKnownNativeToolCalls(provider) {
		notify(ctx, TextToolCallConsentStatus(ctx, provider, id), "error")
		return nil
	}
	switch arg {
	case "on":
		if err := m.setTextToolCallConsent(ctx, provider, id, true); err != nil {
			notify(ctx, err.Error(), "error")
			return nil
		}
	case "off":
		if err := m.setTextToolCallConsent(ctx, provider, id, false); err != nil {
			notify(ctx, err.Error(), "error")
			return nil
		}
	case "reset":
		if err := m.resetTextToolCallConsent(ctx, provider, id); err != nil {
			notify(ctx, err.Error(), "error")
			return nil
		}
	case "", "status", "toggle":
		if arg == "toggle" {
			if err := m.setTextToolCallConsent(ctx, provider, id, !TextToolCallsAllowed(ctx, provider, id)); err != nil {
				notify(ctx, err.Error(), "error")
				return nil
			}
		}
	default:
		notify(ctx, "Usage: /text-tools [on|off|reset|status]", "info")
		return nil
	}
	notify(ctx, TextToolCallConsentStatus(ctx, provider, id), "info")
	return nil
}
