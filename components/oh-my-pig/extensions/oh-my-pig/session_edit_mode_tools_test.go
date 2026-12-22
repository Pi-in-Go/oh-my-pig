package ohmypig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/files"
)

// The model must be shown the `edit` and `read` definitions of the edit.mode
// its calls are executed under: per session, after a change, after a change
// back, and never from the settings of a project that is not trusted.
func TestEditAndReadDefinitionsFollowTheSessionEditMode(t *testing.T) {
	other := "hashline"
	if files.DefaultEditMode == "hashline" {
		other = "sloppy"
	}
	start := func(t *testing.T, name, userYAML, projectYAML string, trusted bool) (*fakeHost, func(string)) {
		fakeHome := t.TempDir()
		agentDir := filepath.Join(fakeHome, ".pig", "agent")
		t.Setenv("HOME", fakeHome)
		t.Setenv("USERPROFILE", fakeHome)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))
		t.Setenv("PIG_CODING_AGENT_DIR", agentDir)
		t.Setenv("PI_CODING_AGENT_DIR", agentDir)
		if err := os.MkdirAll(agentDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeUser := func(body string) {
			if err := os.WriteFile(filepath.Join(agentDir, "config.yml"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		writeUser(userYAML)
		cwd := t.TempDir()
		if projectYAML != "" {
			if err := os.MkdirAll(filepath.Join(cwd, ".pig"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(cwd, ".pig", "config.yml"), []byte(projectYAML), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		h := startFakeHost(t, Extension(), fakeHostOptions{
			SessionID:      "sess-edit-mode-" + name,
			Cwd:            cwd,
			Mode:           "tui",
			HasUI:          true,
			FakeHome:       fakeHome,
			ProjectTrusted: trusted,
		})
		h.emitEvent(sdk.EventSessionStart, nil)
		h.emitBeforeAgentStart()
		return h, writeUser
	}
	check := func(t *testing.T, h *fakeHost, mode, when string) {
		t.Helper()
		edit := h.tool("edit")
		if want := files.EditDescriptionForMode(mode); !strings.Contains(edit.Description, want) {
			t.Errorf("%s: the edit description is not the %s one:\n%.200s", when, mode, edit.Description)
		}
		params := string(edit.Parameters)
		if hasPath := strings.Contains(params, `"old_string"`); hasPath != (mode == "replace") {
			t.Errorf("%s: edit schema for %s: %s", when, mode, params)
		}
		if wantSloppy := mode == "sloppy" || mode == "magic"; strings.Contains(params, "@@:open") != wantSloppy {
			t.Errorf("%s: edit schema for %s: %s", when, mode, params)
		}
		read := h.tool("read")
		if want := files.ReadDescriptionForMode(files.FileDisplayMode{HashLines: mode == "hashline"}); !strings.Contains(read.Description, want) {
			t.Errorf("%s: the read description is not the one for %s:\n%.200s", when, mode, read.Description)
		}
	}

	t.Run("default", func(t *testing.T) {
		h, _ := start(t, "default", "", "", false)
		check(t, h, files.DefaultEditMode, "no setting")
	})
	t.Run("set in user settings", func(t *testing.T) {
		h, _ := start(t, "user", "edit:\n  mode: "+other+"\n", "", false)
		check(t, h, other, "at session start")
	})
	t.Run("replace mode gets its own schema", func(t *testing.T) {
		h, _ := start(t, "replace", "edit:\n  mode: replace\n", "", false)
		check(t, h, "replace", "at session start")
	})
	t.Run("changed and changed back", func(t *testing.T) {
		h, writeUser := start(t, "change", "", "", false)
		check(t, h, files.DefaultEditMode, "before the change")
		rewrite := func(body string) {
			// The settings store notices an edited file by its stat signature.
			time.Sleep(20 * time.Millisecond)
			writeUser(body)
			h.emitBeforeAgentStart()
		}
		rewrite("edit:\n  mode: " + other + "\n")
		check(t, h, other, "after the change")
		rewrite("edit:\n  mode: replace\n")
		check(t, h, "replace", "after a second change")
		rewrite("edit:\n  mode: " + files.DefaultEditMode + "\n")
		check(t, h, files.DefaultEditMode, "after changing back to the default")
		rewrite("")
		check(t, h, files.DefaultEditMode, "after removing the setting")
	})
	t.Run("an untrusted project cannot choose the format", func(t *testing.T) {
		h, _ := start(t, "untrusted", "", "edit:\n  mode: replace\n", false)
		check(t, h, files.DefaultEditMode, "untrusted project")
	})
	t.Run("a trusted project can", func(t *testing.T) {
		h, _ := start(t, "trusted", "", "edit:\n  mode: replace\n", true)
		check(t, h, "replace", "trusted project")
	})
	t.Run("read line numbers", func(t *testing.T) {
		h, _ := start(t, "linenumbers", "readLineNumbers: true\nedit:\n  mode: sloppy\n", "", false)
		read := h.tool("read")
		if want := files.ReadDescriptionForMode(files.FileDisplayMode{LineNumbers: true}); !strings.Contains(read.Description, want) {
			t.Errorf("the read description does not describe numbered rows:\n%.300s", read.Description)
		}
	})
}
