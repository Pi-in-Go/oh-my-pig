package ohmypig

import (
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// A print run has no reader looking at rendered replies, so its prompt leaves
// out the line about LaTeX and colour that an interactive session gets.
// upstream: packages/coding-agent/src/sdk.ts (interactiveChrome)
func TestPromptInteractiveChromeFollowsTheRunMode(t *testing.T) {
	promptFor := func(name, mode string, hasUI bool) string {
		h := startFakeHost(t, Extension(), fakeHostOptions{
			SessionID: "sess-chrome-" + name,
			Cwd:       t.TempDir(),
			Mode:      mode,
			HasUI:     hasUI,
			FakeHome:  t.TempDir(),
		})
		h.emitEvent(sdk.EventSessionStart, nil)
		return h.emitBeforeAgentStart()
	}
	tui := promptFor("tui", "tui", true)
	printed := promptFor("print", "print", false)
	const line = "LaTeX"
	if !strings.Contains(tui, line) {
		t.Fatalf("the interactive prompt has no %q line; the test needs another marker", line)
	}
	if strings.Contains(printed, line) {
		t.Errorf("a print run's prompt still carries the %q line", line)
	}
}
