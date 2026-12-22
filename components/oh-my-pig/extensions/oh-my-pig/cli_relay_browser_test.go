package ohmypig

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/extensions/sdk/clihook"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/secrets"
)

// `browser.relayBrowser` names the one browser `browser-relay install` looks
// in. It is read from the user's settings only, never from the project.
func TestBrowserRelayInstallHonoursRelayBrowser(t *testing.T) {
	home := isolateCLIRelayEnv(t)
	agentDir, _ := secrets.DefaultCLIDirs()
	if !strings.HasPrefix(agentDir, home) {
		t.Fatalf("agent dir %q is outside the test home %q", agentDir, home)
	}
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeUser := func(body string) {
		if err := os.WriteFile(filepath.Join(agentDir, "config.yml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if got := cliRelayBrowserPreference(); got != "auto" {
		t.Fatalf("no config: preference = %q", got)
	}
	writeUser("browser:\n  relayBrowser: netscape\n")
	if got := cliRelayBrowserPreference(); got != "auto" {
		t.Fatalf("unknown browser: preference = %q, want auto", got)
	}
	// A project config in the working directory is not consulted.
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".pig"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".pig", "config.yml"), []byte("browser:\n  relayBrowser: edge\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	writeUser("browser:\n  relayBrowser: auto\n")
	if got := cliRelayBrowserPreference(); got != "auto" {
		t.Fatalf("project config changed the preference to %q", got)
	}
	writeUser("browser:\n  relayBrowser: brave\n")
	if got := cliRelayBrowserPreference(); got != "brave" {
		t.Fatalf("preference = %q, want brave", got)
	}

	var stdout, stderr bytes.Buffer
	res := clihook.Registered()(clihook.Env{
		Args:   []string{"browser-relay", "install", "--no-chrome"},
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: os.Getenv,
	})
	if !res.Handled || res.Exit != 0 {
		t.Fatalf("install: Handled=%v Exit=%d stderr=%q", res.Handled, res.Exit, stderr.String())
	}
	if want := `Brave is not installed (browser.relayBrowser is "brave").`; !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
	if !strings.Contains(stdout.String(), "No Brave profile has it loaded yet.") {
		t.Fatalf("stdout does not name the browser:\n%s", stdout.String())
	}
}
