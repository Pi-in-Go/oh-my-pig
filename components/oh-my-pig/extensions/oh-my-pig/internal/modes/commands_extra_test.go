package modes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ompsession"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/surface"
)

func TestPinAndUnpinCommands(t *testing.T) {
	origAgentDir := AgentDirForContext
	tmpDir := t.TempDir()
	AgentDirForContext = func(sdk.Context) string { return tmpDir }
	t.Cleanup(func() { AgentDirForContext = origAgentDir })

	ext := sdk.New("oh-my-pig")
	m := newManager()
	registerWithManager(ext, m)
	h := startHost(t, ext, hostOptions{SessionID: "sess-pin-1"})
	defer h.stop()

	// Pin current session
	if _, errMsg := h.callCommand("pin", ""); errMsg != "" {
		t.Fatalf("/pin error: %s", errMsg)
	}
	if got := h.lastNotify(); got != "Session pinned to the top of the resume list." {
		t.Fatalf("after /pin notify = %q", got)
	}
	pins := ompsession.LoadPins(tmpDir)
	if len(pins) != 1 || !pins["sess-pin-1"] {
		t.Fatalf("pins = %v, want {sess-pin-1:true}", pins)
	}

	// Second /pin toggles off
	if _, errMsg := h.callCommand("pin", ""); errMsg != "" {
		t.Fatalf("second /pin error: %s", errMsg)
	}
	if got := h.lastNotify(); got != "Session unpinned." {
		t.Fatalf("after toggle /pin notify = %q", got)
	}
	if pins := ompsession.LoadPins(tmpDir); len(pins) != 0 {
		t.Fatalf("expected empty pins after toggle, got %v", pins)
	}

	// /pin explicit session ID, then /unpin it, then /unpin again
	_, _ = h.callCommand("pin", "sess-other")
	if pins := ompsession.LoadPins(tmpDir); len(pins) != 1 || !pins["sess-other"] {
		t.Fatalf("pins = %v, want {sess-other:true}", pins)
	}
	_, _ = h.callCommand("unpin", "sess-other")
	if got := h.lastNotify(); got != "Session unpinned." {
		t.Fatalf("after /unpin notify = %q", got)
	}
	_, _ = h.callCommand("unpin", "sess-other")
	if got := h.lastNotify(); got != "Session is not pinned." {
		t.Fatalf("after redundant /unpin notify = %q", got)
	}
}

func TestRetryAndFreshCommands(t *testing.T) {
	t.Run("retry_nothing_when_last_turn_succeeded", func(t *testing.T) {
		ext := sdk.New("oh-my-pig")
		m := newManager()
		registerWithManager(ext, m)
		h := startHost(t, ext, hostOptions{
			SessionID: "sess-retry-ok",
			Branch: []map[string]any{
				{"id": "u1", "type": "message", "message": map[string]any{"role": "user", "content": "hi"}},
				{"id": "a1", "type": "message", "message": map[string]any{"role": "assistant", "content": "hello"}},
			},
		})
		defer h.stop()
		_, _ = h.callCommand("retry", "")
		if got := h.lastNotify(); got != "Nothing to retry" {
			t.Fatalf("/retry on succeeded turn = %q, want %q", got, "Nothing to retry")
		}
	})

	t.Run("retry_resends_unanswered_or_failed_user_turn", func(t *testing.T) {
		ext := sdk.New("oh-my-pig")
		m := newManager()
		registerWithManager(ext, m)
		h := startHost(t, ext, hostOptions{
			SessionID: "sess-retry-fail",
			Branch: []map[string]any{
				{"id": "u1", "type": "message", "message": map[string]any{"role": "user", "content": "first"}},
				{"id": "a1", "type": "message", "message": map[string]any{"role": "assistant", "content": "ok"}},
				{"id": "u2", "type": "message", "message": map[string]any{"role": "user", "content": "fix bug"}},
				{"id": "a2", "type": "message", "message": map[string]any{"role": "assistant", "content": "", "isError": true}},
			},
		})
		defer h.stop()
		_, _ = h.callCommand("retry", "")
		if got := h.lastNotify(); got != "Retrying the last failed turn." {
			t.Fatalf("/retry notify = %q", got)
		}
		var sent string
		for _, c := range h.callsTo("sendUserMessage") {
			sent, _ = c.Args["content"].(string)
		}
		if sent != "fix bug" {
			t.Fatalf("retried prompt = %q, want %q", sent, "fix bug")
		}
	})

	t.Run("fresh_prunes_forced_tool_and_rejects_streaming", func(t *testing.T) {
		ext1 := sdk.New("oh-my-pig")
		m1 := newManager()
		registerWithManager(ext1, m1)
		busy := false
		hBusy := startHost(t, ext1, hostOptions{SessionID: "sess-fresh-busy", Idle: &busy})
		defer hBusy.stop()
		_, _ = hBusy.callCommand("fresh", "")
		if got := hBusy.lastNotify(); !strings.Contains(got, "Wait for the current response") {
			t.Fatalf("/fresh while streaming = %q", got)
		}

		ext2 := sdk.New("oh-my-pig")
		m2 := newManager()
		registerWithManager(ext2, m2)
		hIdle := startHost(t, ext2, hostOptions{SessionID: "sess-fresh-idle"})
		defer hIdle.stop()
		m2.mu.Lock()
		m2.stateLocked("sess-fresh-idle").forcedTool = "bash"
		m2.mu.Unlock()
		_, _ = hIdle.callCommand("fresh", "")
		if got := hIdle.lastNotify(); got != "Fresh provider session started (1 provider state pruned)." {
			t.Fatalf("/fresh idle = %q", got)
		}
	})
}

func TestDirsAddRemoveAndMoveCommands(t *testing.T) {
	cwd := t.TempDir()
	extra := t.TempDir()

	ext := sdk.New("oh-my-pig")
	m := newManager()
	registerWithManager(ext, m)
	h := startHost(t, ext, hostOptions{SessionID: "sess-dirs-1", Cwd: cwd})
	defer h.stop()

	_, _ = h.callCommand("dirs", "")
	if len(h.callsTo("ui.setWidget")) == 0 && !strings.Contains(h.lastNotify(), "(working directory)") {
		t.Fatalf("/dirs neither set inline report widget nor notified, notify=%q", h.lastNotify())
	}

	_, _ = h.callCommand("add-dir", extra)
	if got := h.lastNotify(); !strings.Contains(got, "Added ") || !strings.Contains(got, filepath.Base(extra)) {
		t.Fatalf("/add-dir = %q", got)
	}

	_, _ = h.callCommand("add-dir", extra)
	if got := h.lastNotify(); !strings.Contains(got, "Already in the workspace:") {
		t.Fatalf("duplicate /add-dir = %q", got)
	}

	_, _ = h.callCommand("remove-dir", cwd)
	if got := h.lastNotify(); !strings.Contains(got, "Cannot remove the working directory") {
		t.Fatalf("/remove-dir cwd = %q", got)
	}

	_, _ = h.callCommand("remove-dir", extra)
	if got := h.lastNotify(); !strings.Contains(got, "Removed ") {
		t.Fatalf("/remove-dir extra = %q", got)
	}
}

func TestHubMCPAndSkillsCommands(t *testing.T) {
	cwd := t.TempDir()
	agentDir := t.TempDir()
	origAgentDir := AgentDirForContext
	AgentDirForContext = func(sdk.Context) string { return agentDir }
	t.Cleanup(func() { AgentDirForContext = origAgentDir })

	ext := sdk.New("oh-my-pig")
	m := newManager()
	registerWithManager(ext, m)
	hasUI := false
	h := startHost(t, ext, hostOptions{SessionID: "sess-hub-mcp", Cwd: cwd, HasUI: &hasUI})
	defer h.stop()

	// /hub with empty snapshot
	surface.SetAgentHubSnapshot(surface.AgentHubSnapshot{})
	_, _ = h.callCommand("hub", "")
	if got := h.lastNotify(); got != "No subagents in this session." {
		t.Fatalf("/hub empty = %q", got)
	}

	// /hub with active subagent
	surface.SetAgentHubSnapshot(surface.AgentHubSnapshot{
		RunningCount:     1,
		InspectableCount: 1,
		Agents: []surface.AgentHubItem{
			{ID: "ag-1", DisplayName: "Scout", AgentType: "scout", Status: "running", Model: "claude-haiku"},
		},
	})
	t.Cleanup(func() { surface.SetAgentHubSnapshot(surface.AgentHubSnapshot{}) })
	_, _ = h.callCommand("subagents", "")
	if got := h.lastNotify(); !strings.Contains(got, "Scout") || !strings.Contains(got, "1 running") {
		t.Fatalf("/subagents = %q", got)
	}

	// /skills learned & forget
	learnedPath := filepath.Join(agentDir, "managed-skills", "my-skill")
	if err := os.MkdirAll(learnedPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(learnedPath, "SKILL.md"), []byte("---\nname: my-skill\ndescription: My learned skill\n---\n# My Skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = h.callCommand("skills", "learned")
	if got := h.lastNotify(); !strings.Contains(got, "my-skill") {
		t.Fatalf("/skills learned = %q", got)
	}
	_, _ = h.callCommand("skills", "forget my-skill")
	if got := h.lastNotify(); !strings.Contains(got, `Forgot learned skill "my-skill".`) {
		t.Fatalf("/skills forget = %q", got)
	}
}

func TestQueueInputSyntaxAndCopyCandidatesAndEscapeChain(t *testing.T) {
	// splitQueuedMessages
	msgs := splitQueuedMessages("first step\n-> second step\n=> third step")
	if len(msgs) != 3 || msgs[0] != "first step" || msgs[1] != "second step" || msgs[2] != "third step" {
		t.Fatalf("splitQueuedMessages = %#v", msgs)
	}

	// ExtractCopyCandidates
	branch := []sdk.BranchEntry{
		{
			ID:      "a1",
			Type:    "message",
			Role:    "assistant",
			Content: "Here is code:\n```go\nfmt.Println(\"hi\")\n```\nSee https://example.com/docs",
			ToolCalls: []sdk.ToolCallInfo{
				{Name: "bash", Args: `{"command":"go test ./..."}`},
			},
		},
	}
	cands := ExtractCopyCandidates(branch)
	if len(cands) < 4 {
		t.Fatalf("expected >=4 copy candidates (message, code, cmd, link), got %d: %#v", len(cands), cands)
	}

	// Escape priority chain: cleanse > loop
	ext := sdk.New("oh-my-pig")
	m := newManager()
	registerWithManager(ext, m)
	h := startHost(t, ext, hostOptions{SessionID: "sess-esc-1"})
	defer h.stop()

	// Fire -> queue syntax through EventInput
	rawRes := h.fireEvent(sdk.EventInput, map[string]any{"type": "input", "text": "-> follow up one\n-> follow up two", "source": "interactive"})
	var res map[string]any
	_ = json.Unmarshal(rawRes, &res)
	if act, _ := res["action"].(string); act != "handled" {
		t.Fatalf("-> queue action = %q, want handled", act)
	}
	var queued []string
	for _, c := range h.callsTo("sendUserMessage") {
		if txt, ok := c.Args["content"].(string); ok {
			queued = append(queued, txt)
		}
	}
	if len(queued) != 2 || queued[0] != "follow up one" || queued[1] != "follow up two" {
		t.Fatalf("queued messages = %#v", queued)
	}
}

// Ported from packages/coding-agent/test/slash-commands/add-dir-path.test.ts (v19.8.8).
func TestShellPathArg(t *testing.T) {
	if got, want := shellPathArg(`/Users/me/Library/Mobile\ Documents/iCloud\~md\~obsidian/Documents/notes`, false),
		"/Users/me/Library/Mobile Documents/iCloud~md~obsidian/Documents/notes"; got != want {
		t.Fatalf("escaped path = %q, want %q", got, want)
	}
	if got := shellPathArg(` '/tmp/a\b c' `, false); got != `/tmp/a\b c` {
		t.Fatalf("single-quoted path = %q", got)
	}
	if got := shellPathArg(`"/tmp/x y"`, false); got != "/tmp/x y" {
		t.Fatalf("double-quoted path = %q", got)
	}
	// On Windows the backslash separates, so it stays.
	if got := shellPathArg(`C:\Users\me\My\ Dir`, true); got != `C:\Users\me\My\ Dir` {
		t.Fatalf("windows path = %q", got)
	}
	if got := shellPathArg(`/tmp/trailing\`, false); got != `/tmp/trailing\` {
		t.Fatalf("trailing backslash = %q", got)
	}
}

func TestAddDirAcceptsEscapedPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("backslash separates on Windows")
	}
	cwd := t.TempDir()
	extra := filepath.Join(t.TempDir(), "My Notes")
	if err := os.Mkdir(extra, 0o755); err != nil {
		t.Fatal(err)
	}
	ext := sdk.New("oh-my-pig")
	m := newManager()
	registerWithManager(ext, m)
	h := startHost(t, ext, hostOptions{SessionID: "sess-dirs-escaped", Cwd: cwd})
	defer h.stop()

	_, _ = h.callCommand("add-dir", strings.ReplaceAll(extra, " ", `\ `))
	if got := h.lastNotify(); !strings.Contains(got, "Added ") || !strings.Contains(got, "My Notes") {
		t.Fatalf("/add-dir with an escaped space = %q", got)
	}
	_, _ = h.callCommand("add-dir", `"`+extra+`"`)
	if got := h.lastNotify(); !strings.Contains(got, "Already in the workspace:") {
		t.Fatalf("/add-dir with a quoted path = %q", got)
	}
}
