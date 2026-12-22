package relay

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// upstream: packages/coding-agent/test/tools/browser-relay-server.test.ts
// "lets only a registered omp install connect from an extension origin" (v19.8.8).
//
// Before this rule /ext admitted any Origin that began with "chrome-extension://", so
// any other extension in the user's browser that reached the socket could announce
// itself as the relay extension and receive the agent's CDP traffic.
func TestRelayExtAdmitsOnlyRegisteredExtensionIDs(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("PIG_CODING_AGENT_DIR", tmp)
	t.Setenv("HOME", tmp)

	installDir := filepath.Join(tmp, "extension-copy")
	registryFile := filepath.Join(tmp, "registry", "installs.json")
	if err := os.MkdirAll(filepath.Dir(registryFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeInstallRegistry(registryFile, InstallRegistry{Installs: []InstallRecord{{Dir: installDir, WrittenAt: 1}}}); err != nil {
		t.Fatal(err)
	}
	srv := startPublishedRelayServer(t, RelayServerOptions{Port: 0, InstallRegistryFile: registryFile})

	// opens reports the upgrade outcome for one Origin: "" when the socket opened, else the error text.
	opens := func(origin string) string {
		t.Helper()
		h := http.Header{"Authorization": []string{"Bearer " + srv.AuthToken}}
		if origin != "" {
			h.Set("Origin", origin)
		}
		ws, err := DialWS(context.Background(), fmt.Sprintf("ws://127.0.0.1:%d/ext", srv.Port), &WSDialOptions{Headers: h})
		if err != nil {
			return err.Error()
		}
		_ = ws.Close()
		return ""
	}
	registered := ExtensionIDForPath(installDir, runtime.GOOS)

	refused := []struct{ name, origin string }{
		{"well-formed id of another extension", "chrome-extension://" + strings.Repeat("a", 32)},
		{"not an id", "chrome-extension://not-an-id"},
		{"registered id with a path", "chrome-extension://" + registered + "/"},
		{"registered id as a prefix", "chrome-extension://" + registered + "a"},
		{"registered id in upper case", "chrome-extension://" + strings.ToUpper(registered)},
		{"registered id under another scheme", "moz-extension://" + registered},
		{"web origin", "https://evil.example"},
		{"null origin", "null"},
	}
	for _, c := range refused {
		if got := opens(c.origin); !strings.Contains(got, "403") {
			t.Errorf("%s (%q): want 403, got %q", c.name, c.origin, got)
		}
	}
	if srv.Bridge.Ready() {
		t.Fatal("a refused upgrade must not reach the bridge")
	}
	if got := opens("chrome-extension://" + registered); got != "" {
		t.Fatalf("registered install refused: %s", got)
	}

	// The registry is read at each upgrade: a later install is admitted without a restart,
	// and an id dropped from the registry is refused again.
	later := registerTestExtensionIDs(t, registryFile, 1)[0]
	if got := opens("chrome-extension://" + later); got != "" {
		t.Fatalf("install registered after start refused: %s", got)
	}
	if err := writeInstallRegistry(registryFile, InstallRegistry{}); err != nil {
		t.Fatal(err)
	}
	if got := opens("chrome-extension://" + registered); !strings.Contains(got, "403") {
		t.Fatalf("id removed from the registry: want 403, got %q", got)
	}

	// A registry that cannot be read admits no extension.
	if err := os.WriteFile(registryFile, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := opens("chrome-extension://" + registered); !strings.Contains(got, "403") {
		t.Fatalf("unreadable registry: want 403, got %q", got)
	}
}

// The bearer token still comes first: a registered extension id without it gets 401.
func TestRelayExtRegisteredIDStillNeedsToken(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("PIG_CODING_AGENT_DIR", tmp)
	t.Setenv("HOME", tmp)
	srv := startPublishedRelayServer(t, RelayServerOptions{Port: 0})
	id := registerTestExtensionIDs(t, "", 1)[0]
	h := http.Header{"Origin": []string{"chrome-extension://" + id}}
	ws, err := DialWS(context.Background(), fmt.Sprintf("ws://127.0.0.1:%d/ext", srv.Port), &WSDialOptions{Headers: h})
	if err == nil {
		_ = ws.Close()
		t.Fatal("registered id without the bearer token was admitted")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Fatalf("want 401, got %v", err)
	}
}
