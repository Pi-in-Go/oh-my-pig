package ohmypig

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// `ssh.multiplexing: false` in the user's settings must reach the ssh
// connection through the extension's wiring: no ControlMaster, ControlPath or
// ControlPersist option is passed to ssh. A stand-in `ssh` on PATH records
// what it is started with.
func TestSSHMultiplexingSettingReachesTheSSHCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in ssh is a shell script")
	}
	run := func(t *testing.T, name, yamlBody string) string {
		fakeHome := t.TempDir()
		agentDir := filepath.Join(fakeHome, ".pig", "agent")
		t.Setenv("HOME", fakeHome)
		t.Setenv("USERPROFILE", fakeHome)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))
		t.Setenv("PIG_CODING_AGENT_DIR", agentDir)
		t.Setenv("PI_CODING_AGENT_DIR", agentDir)
		t.Setenv("PI_SSH_MULTIPLEXING", "")
		bin := t.TempDir()
		log := filepath.Join(t.TempDir(), "ssh-args.log")
		script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> '" + log + "'; done\nprintf -- '---\\n' >> '" + log + "'\nexit 255\n"
		if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		if err := os.MkdirAll(agentDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(agentDir, "config.yml"), []byte("tools:\n  approvalMode: yolo\n"+yamlBody), 0o644); err != nil {
			t.Fatal(err)
		}
		h := startFakeHost(t, Extension(), fakeHostOptions{
			SessionID: "sess-ssh-mux-" + name,
			Cwd:       t.TempDir(),
			Mode:      "tui",
			HasUI:     true,
			FakeHome:  fakeHome,
		})
		h.emitEvent(sdk.EventSessionStart, nil)
		h.emitBeforeAgentStart()
		_, _ = h.callTool("read", "ssh-read-"+name, map[string]any{"path": "ssh://wiring-test-host.invalid/etc/hostname"})
		h.emitEvent(sdk.EventSessionShutdown, nil)
		data, _ := os.ReadFile(log)
		return string(data)
	}

	on := run(t, "on", "")
	if !strings.Contains(on, "ControlMaster") {
		t.Fatalf("with multiplexing on (the default) ssh was not started with ControlMaster; the test proves nothing.\nssh arguments:\n%s", on)
	}
	off := run(t, "off", "ssh:\n  multiplexing: false\n")
	if off == "" {
		t.Fatal("ssh was never started with multiplexing off")
	}
	for _, option := range []string{"ControlMaster", "ControlPath", "ControlPersist"} {
		if strings.Contains(off, option) {
			t.Errorf("ssh.multiplexing: false, but ssh was started with %s:\n%s", option, off)
		}
	}
}
