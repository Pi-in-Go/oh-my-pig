package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeIDAndEphemeralID(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"My_API--Key!!", "my_api-key", true},
		{"  ---foo.bar_1--- ", "foo.bar_1", true},
		{"!!!", "", false},
		{strings.Repeat("a", 70), strings.Repeat("a", 64), true},
	}
	for _, tc := range cases {
		got, ok := NormalizeID(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("NormalizeID(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	seen := map[string]bool{}
	for range 20 {
		id := GenerateEphemeralID(seen)
		if !strings.HasPrefix(id, "e-") || len(id) != 8 {
			t.Fatalf("unexpected ephemeral id %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate ephemeral id %q", id)
		}
		seen[id] = true
	}
}

func TestDetectSecretsAllFourStagesAndOverlap(t *testing.T) {
	// 1. Pattern match (AWS + Stripe + GitHub)
	awsKey := "AKIAIOSFODNN7EXAMPLE"
	res := DetectSecrets("export AWS_ACCESS_KEY_ID=" + awsKey)
	if len(res) != 1 || res[0].Kind != KindPattern || res[0].Value != awsKey {
		t.Fatalf("expected pattern match to beat env-assignment overlap, got %+v", res)
	}

	// 2. URL password
	res = DetectSecrets("postgres://admin:supersecretpw123@db.internal:5432/app")
	if len(res) != 1 || res[0].Kind != KindURLPassword || res[0].Value != "supersecretpw123" || res[0].SuggestedName != "postgres-password" {
		t.Fatalf("unexpected url-password detection: %+v", res)
	}

	// 3. Env assignment (skips placeholders like change-me and $VAR)
	res = DetectSecrets("API_TOKEN=change-me\nDB_SECRET=real-secret-value-99")
	if len(res) != 1 || res[0].Kind != KindEnvAssignment || res[0].Value != "real-secret-value-99" || res[0].SuggestedName != "db_secret" {
		t.Fatalf("unexpected env-assignment detection: %+v", res)
	}

	// 4. High-entropy fallback (skips UUIDs and hex hashes)
	if got := DetectSecrets("550e8400-e29b-41d4-a716-446655440000"); len(got) != 0 {
		t.Fatalf("UUID must not trigger high-entropy: %+v", got)
	}
	if got := DetectSecrets("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"); len(got) != 0 {
		t.Fatalf("SHA256 hex must not trigger high-entropy: %+v", got)
	}
	res = DetectSecrets("xK9#mP2$vL7@qR4!nW8^bT5&zJ3*cF6")
	if len(res) != 1 || res[0].Kind != KindHighEntropy {
		t.Fatalf("expected high-entropy match, got %+v", res)
	}

	// LooksLikeSecret
	if !LooksLikeSecret("my-super-secret-value", "mysupersecret") {
		t.Errorf("LooksLikeSecret should detect normalized substring similarity")
	}
}

func TestObfuscatorRoundTripAndWireAliases(t *testing.T) {
	dir := t.TempDir()
	key := LoadOrCreatePlaceholderKey(dir)
	if len(key) != 43 {
		t.Fatalf("placeholder key len = %d, want 43", len(key))
	}
	if key2 := LoadOrCreatePlaceholderKey(dir); key2 != key {
		t.Fatalf("placeholder key not persisted: %q vs %q", key, key2)
	}

	secretVal := "sk-proj-AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	obf := NewObfuscator(key, []Rule{
		{Type: RulePlain, Content: "my-replace-secret-1234", Mode: ModeReplace},
	}, true)

	// Forbid registering the HMAC key itself
	if _, err := obf.RegisterNamedSecret("bad", key, false); err == nil {
		t.Fatal("expected error registering placeholder key itself")
	}

	ph, err := obf.RegisterNamedSecret("openai-key", secretVal, false)
	if err != nil {
		t.Fatalf("RegisterNamedSecret: %v", err)
	}
	if !strings.HasPrefix(ph, "$$OPENAIKEY_") || !strings.HasSuffix(ph, ":M$$") {
		t.Fatalf("unexpected placeholder format: %q", ph)
	}

	text := "using " + secretVal + " and my-replace-secret-1234"
	masked := obf.Obfuscate(text)
	if strings.Contains(masked, secretVal) || strings.Contains(masked, "my-replace-secret-1234") {
		t.Fatalf("secret leaked in obfuscated output: %q", masked)
	}
	if !strings.Contains(masked, ph) {
		t.Fatalf("expected placeholder %q in %q", ph, masked)
	}

	restored := obf.Deobfuscate(masked)
	if !strings.Contains(restored, secretVal) {
		t.Fatalf("deobfuscate did not restore named secret: %q", restored)
	}
	// Replace-mode secret must NOT be reversed
	if strings.Contains(restored, "my-replace-secret-1234") {
		t.Fatalf("replace-mode secret should be irreversible: %q", restored)
	}

	// Wire-alias projection
	proj := NewWireAliasProjector(obf)
	wire := proj.ProjectOutbound("Authorization: Bearer " + ph)
	if wire != "Authorization: Bearer $$SEC1$$" {
		t.Fatalf("ProjectOutbound = %q, want $$SEC1$$", wire)
	}
	back := proj.CanonicalizeInbound(wire)
	if back != "Authorization: Bearer "+ph {
		t.Fatalf("CanonicalizeInbound = %q, want %q", back, "Authorization: Bearer "+ph)
	}
}

func TestVaultCRUDAndEncryptionAndSecretsYML(t *testing.T) {
	dir := t.TempDir()
	c := NewAESGCMCipher([]byte("test-keychain-master-secret"))
	v, err := OpenVault(dir, c)
	if err != nil {
		t.Fatalf("OpenVault: %v", err)
	}
	if !v.Encrypted() {
		t.Fatal("expected encrypted vault")
	}
	meta, err := v.Set("My Token!", "super-secret-value-123")
	if err != nil {
		t.Fatalf("Set: %v", err)
	}
	if meta.ID != "my-token" {
		t.Fatalf("normalized ID = %q, want my-token", meta.ID)
	}
	if got, ok := v.Get("my-token"); !ok || got != "super-secret-value-123" {
		t.Fatalf("Get = (%q, %v)", got, ok)
	}
	if id, ok := v.FindIDByValue("super-secret-value-123"); !ok || id != "my-token" {
		t.Fatalf("FindIDByValue = (%q, %v)", id, ok)
	}
	if err := v.Rename("my-token", "renamed-token"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if v.Has("my-token") || !v.Has("renamed-token") {
		t.Fatal("Rename did not move key")
	}
	// Reload from disk and verify decryption
	v2, err := OpenVault(dir, c)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if got, ok := v2.Get("renamed-token"); !ok || got != "super-secret-value-123" {
		t.Fatalf("reopened Get = (%q, %v)", got, ok)
	}
	// Fail closed when cipher unavailable
	vNoCipher, err := OpenVault(dir, nil)
	if err != nil {
		t.Fatalf("reopen nil cipher: %v", err)
	}
	if _, ok := vNoCipher.Get("renamed-token"); ok {
		t.Fatal("encrypted row must fail closed without cipher")
	}

	// secrets.yml merge (project overrides user by content)
	cwd := t.TempDir()
	_ = os.MkdirAll(filepath.Join(cwd, ".omp"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "secrets.yml"), []byte("- type: plain\n  content: shared-secret-1234\n  mode: obfuscate\n- type: plain\n  content: user-only-secret-1\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cwd, ".omp", "secrets.yml"), []byte("- type: plain\n  content: shared-secret-1234\n  mode: replace\n"), 0o600)
	merged := LoadSecretsYML(cwd, dir)
	if len(merged) != 2 {
		t.Fatalf("merged secrets.yml len = %d, want 2: %+v", len(merged), merged)
	}
	for _, r := range merged {
		if r.Content == "shared-secret-1234" && r.Mode != ModeReplace {
			t.Fatalf("project secrets.yml should override user mode, got %+v", r)
		}
	}
}
