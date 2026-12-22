package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestWiredSecretsEventHandlersAndCommand(t *testing.T) {
	dir := t.TempDir()
	origAgentDir := AgentDir
	origSetting := Setting
	t.Cleanup(func() {
		AgentDir = origAgentDir
		Setting = origSetting
	})
	AgentDir = func() string { return dir }

	mode := "on"
	Setting = func(_ sdk.Context, key string) any {
		if key == "secrets.enabled" {
			return mode
		}
		return nil
	}

	// Write a secrets.yml rule so session_start loads it under mode="on".
	if err := os.WriteFile(filepath.Join(dir, "secrets.yml"), []byte("- type: plain\n  content: yml-secret-token-99\n  mode: obfuscate\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Pre-populate vault with a named secret to test @s:<id> activation in onInput.
	v, err := OpenVault(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Assembled at run time: a literal vendor-prefixed key trips secret scanners even as a placeholder.
	if _, err := v.Set("stripe-key", "sk_"+"live_"+"AbCdEfGhIjKlMnOpQrStUvWx"); err != nil {
		t.Fatal(err)
	}

	m := newManager()
	var ctx sdk.Context

	// 1. session_start loads secrets.yml and initializes obfuscator.
	if _, err := m.onSessionStart(ctx, nil); err != nil {
		t.Fatalf("onSessionStart: %v", err)
	}

	// 2. EventInput activates @s:stripe-key and paste-detects AWS key + yml secret.
	awsKey := "AKIAIOSFODNN7EXAMPLE"
	inRes, err := m.onInput(ctx, map[string]any{
		"text": "use @s:stripe-key and " + awsKey + " and yml-secret-token-99",
	})
	if err != nil {
		t.Fatalf("onInput: %v", err)
	}
	resMap, ok := inRes.(map[string]any)
	if !ok || resMap["action"] != "transform" {
		t.Fatalf("expected transform result from onInput, got %#v", inRes)
	}
	transformed, _ := resMap["text"].(string)
	if strings.Contains(transformed, awsKey) || strings.Contains(transformed, "yml-secret-token-99") || strings.Contains(transformed, "@s:stripe-key") {
		t.Fatalf("onInput leaked raw secret or unexpanded @s: mention: %q", transformed)
	}

	// 3. EventContext obfuscates outbound messages.
	ctxRes, err := m.onContext(ctx, map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "secret=" + awsKey}},
	})
	if err != nil {
		t.Fatalf("onContext: %v", err)
	}
	ctxMsgs := ctxRes.(map[string]any)["messages"].([]any)
	obfMsg := ctxMsgs[0].(map[string]any)["content"].(string)
	if strings.Contains(obfMsg, awsKey) || !strings.Contains(obfMsg, "$$") {
		t.Fatalf("onContext did not obfuscate secret: %q", obfMsg)
	}

	// 4. EventBeforeProviderRequest projects placeholders to $$SEC<n>$$ wire aliases.
	reqRes, err := m.onBeforeProviderRequest(ctx, map[string]any{
		"payload": map[string]any{"prompt": obfMsg},
	})
	if err != nil {
		t.Fatalf("onBeforeProviderRequest: %v", err)
	}
	wirePrompt := reqRes.(map[string]any)["prompt"].(string)
	if !strings.Contains(wirePrompt, "$$SEC") || strings.Contains(wirePrompt, awsKey) {
		t.Fatalf("onBeforeProviderRequest did not project wire alias: %q", wirePrompt)
	}

	// 5. EventToolCall canonicalizes $$SEC<n>$$ and deobfuscates back to real secret for tool execution.
	toolIn := map[string]any{"command": "echo " + wirePrompt}
	if _, err := m.onToolCall(ctx, map[string]any{"toolName": "bash", "input": toolIn}); err != nil {
		t.Fatalf("onToolCall: %v", err)
	}
	if !strings.Contains(toolIn["command"].(string), awsKey) {
		t.Fatalf("onToolCall did not deobfuscate wire alias back to real secret: %q", toolIn["command"])
	}

	// 6. EventToolResult obfuscates secret returned by tool before entering model context.
	trRes, err := m.onToolResult(ctx, map[string]any{
		"content": "output: " + awsKey,
	})
	if err != nil {
		t.Fatalf("onToolResult: %v", err)
	}
	trContent := trRes.(map[string]any)["content"].(string)
	if strings.Contains(trContent, awsKey) || !strings.Contains(trContent, "$$") {
		t.Fatalf("onToolResult leaked secret: %q", trContent)
	}

	// 7. secrets.enabled = "off" disables obfuscation.
	mode = "off"
	if offRes, err := m.onInput(ctx, map[string]any{"text": "key=" + awsKey}); err != nil || offRes != nil {
		t.Fatalf("secrets.enabled=off must not transform input, got %#v, err=%v", offRes, err)
	}
}

func TestSecretsSlashCommandRename(t *testing.T) {
	dir := t.TempDir()
	origAgentDir := AgentDir
	origSetting := Setting
	origNotify := notifyHook
	var notifications []string
	t.Cleanup(func() {
		AgentDir = origAgentDir
		Setting = origSetting
		notifyHook = origNotify
	})
	notifyHook = func(msg, level string) {
		notifications = append(notifications, level+":"+msg)
	}
	AgentDir = func() string { return dir }
	Setting = func(_ sdk.Context, key string) any {
		if key == "secrets.enabled" {
			return "auto"
		}
		return nil
	}

	m := newManager()
	var ctx sdk.Context
	st := m.ensureSession(ctx)
	if _, err := st.vault.Set("old-key", "super-secret-token-value"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.vault.Set("existing-key", "other-value-123456"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.obf.RegisterNamedSecret("old-key", "super-secret-token-value", false); err != nil {
		t.Fatal(err)
	}

	// Collision must leave old-key intact.
	if err := m.handleSecretsCommand(ctx, "rename old-key existing-key"); err != nil {
		t.Fatal(err)
	}
	if !st.vault.Has("old-key") {
		t.Fatal("collision rename should not remove old-key")
	}

	// Successful rename updates vault + obfuscator.
	if err := m.handleSecretsCommand(ctx, "rename old-key new-key"); err != nil {
		t.Fatal(err)
	}
	if st.vault.Has("old-key") || !st.vault.Has("new-key") {
		t.Fatalf("vault state after rename: old=%v new=%v", st.vault.Has("old-key"), st.vault.Has("new-key"))
	}
	if got, ok := st.vault.Get("new-key"); !ok || got != "super-secret-token-value" {
		t.Fatalf("renamed value = (%q, %v)", got, ok)
	}
	if _, ok := st.obf.PlaceholderForNamedSecret("old-key"); ok {
		t.Fatal("old-key should be removed from obfuscator")
	}
	if _, ok := st.obf.PlaceholderForNamedSecret("new-key"); !ok {
		t.Fatal("new-key should be registered in obfuscator")
	}
	if len(notifications) != 2 ||
		!strings.Contains(notifications[0], "already exists") ||
		notifications[1] != "info:Renamed @s:old-key to @s:new-key" {
		t.Fatalf("unexpected notifications: %#v", notifications)
	}
}
