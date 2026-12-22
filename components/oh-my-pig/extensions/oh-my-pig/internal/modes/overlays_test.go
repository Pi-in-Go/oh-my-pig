package modes

import (
	"fmt"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/surface"
)

func stripANSI(s string) string {
	var b strings.Builder
	inEsc := false
	for i := 0; i < len(s); i++ {
		if s[i] == '\x1b' {
			inEsc = true
			continue
		}
		if inEsc {
			if (s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= 'a' && s[i] <= 'z') {
				inEsc = false
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func TestHotkeysOverlayRenderAndScroll(t *testing.T) {
	ov := newHotkeysOverlay(sdk.UITheme{})
	rows := ov.Render(122)
	if len(rows) != 40 {
		t.Fatalf("expected 40 rows, got %d", len(rows))
	}
	first := stripANSI(rows[0])
	if !strings.HasPrefix(first, "╭─ Keyboard Shortcuts ─") || !strings.HasSuffix(first, "╮") {
		t.Fatalf("unexpected top border: %q", first)
	}
	joined := stripANSI(strings.Join(rows, "\n"))
	for _, want := range []string{"Navigation", "Editing", "PgUp/PgDn scroll · ⎋ to close"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in hotkeys overlay", want)
		}
	}
	// Scroll down to End, then Home, then Esc closes.
	if _, err := ov.HandleInput("\x1b[F"); err != nil {
		t.Fatal(err)
	}
	endView := stripANSI(strings.Join(ov.Render(122), "\n"))
	if !strings.Contains(endView, "Run Python (excluded from context)") {
		t.Fatalf("End key did not scroll to bottom of hotkeys:\n%s", endView)
	}
	res, err := ov.HandleInput("\x1b")
	if err != nil || !res.Done {
		t.Fatalf("Escape did not close hotkeys: done=%v err=%v", res.Done, err)
	}
}

func TestThinkingLevelAndDebugOverlays(t *testing.T) {
	items := effortLevelItems([]string{"low", "medium", "high", "xhigh"})
	ov := newSelectSheetOverlay(sdk.UITheme{}, "Thinking Level", items, 4, 32, 10, "", false)
	rendered := stripANSI(strings.Join(ov.Render(122), "\n"))
	if !strings.Contains(rendered, "╭─ Thinking Level ") || !strings.Contains(rendered, "❯ high") {
		t.Fatalf("unexpected thinking level render:\n%s", rendered)
	}
	// Down moves to xhigh, Enter selects it.
	_, _ = ov.HandleInput("\x1b[B")
	res, _ := ov.HandleInput("\r")
	if !res.Done || res.Value != "xhigh" {
		t.Fatalf("expected xhigh selection, got done=%v val=%v", res.Done, res.Value)
	}

	dbg := newDebugToolsOverlay(sdk.UITheme{})
	dbgOut := stripANSI(strings.Join(dbg.Render(122), "\n"))
	if !strings.Contains(dbgOut, "╭─ Debug Tools ") || !strings.Contains(dbgOut, "Open: artifact folder") || !strings.Contains(dbgOut, "⏎ select · ⎋ close") {
		t.Fatalf("unexpected debug tools render:\n%s", dbgOut)
	}
	for range 3 {
		_, _ = dbg.HandleInput("\x1b[B")
	}
	res, _ = dbg.HandleInput("\r")
	if !res.Done || res.Value != "dump" {
		t.Fatalf("expected 4th debug item (dump), got done=%v val=%v", res.Done, res.Value)
	}
}

func TestGoalAndMCPOverlays(t *testing.T) {
	g := newGoalInputOverlay(sdk.UITheme{}, "Goal objective", "")
	out := stripANSI(strings.Join(g.Render(122), "\n"))
	if !strings.Contains(out, "╭─ Goal objective ") || !strings.Contains(out, "⏎ or ⌃Q submit  ⎋ cancel  ⌃G external editor") {
		t.Fatalf("unexpected goal input render:\n%s", out)
	}
	_, _ = g.HandleInput("f")
	_, _ = g.HandleInput("o")
	_, _ = g.HandleInput("o")
	res, _ := g.HandleInput("\r")
	if !res.Done || res.Value != "foo" {
		t.Fatalf("expected goal value 'foo', got done=%v val=%v", res.Done, res.Value)
	}

	mcp := newMCPHelpOverlay(sdk.UITheme{})
	mcpOut := stripANSI(strings.Join(mcp.Render(122), "\n"))
	if !strings.Contains(mcpOut, "╭─ MCP Server Management ") || !strings.Contains(mcpOut, "/mcp add") || !strings.Contains(mcpOut, "⎋ to close") {
		t.Fatalf("unexpected mcp overlay render:\n%s", mcpOut)
	}
}

func TestContextSessionUsageTreeHubOverlays(t *testing.T) {
	ctxOv := newContextOverlay(sdk.UITheme{}, "Gemini 4 Neon (1M)", 17000, 1000000, 11000, 0, 5200, 800, 0, 0, 0, 0, 0, 0, 340000)
	ctxOut := stripANSI(strings.Join(ctxOv.Render(122), "\n"))
	if !strings.Contains(ctxOut, "╭─ Context · Gemini 4 Neon (1M)") || !strings.Contains(ctxOut, "System Prompt") || !strings.Contains(ctxOut, "Auto-Compact Buffer") {
		t.Fatalf("unexpected context overlay:\n%s", ctxOut)
	}
	_, _ = ctxOv.HandleInput("\x1b[B")
	_, _ = ctxOv.HandleInput("\r")
	if ctxOv.state != "category" {
		t.Fatalf("expected Enter to open category view, got %q", ctxOv.state)
	}
	res, _ := ctxOv.HandleInput("\x1b")
	if res.Done || ctxOv.state != "overview" {
		t.Fatalf("expected Esc from category to return to overview")
	}

	sessOv := newSessionInfoOverlay(sdk.UITheme{}, []string{"File: /tmp/a.jsonl", "ID: 123", "", "Provider", "Name: github-copilot"})
	sessOut := stripANSI(strings.Join(sessOv.Render(122), "\n"))
	if !strings.Contains(sessOut, "╭─ Session Info ") || !strings.Contains(sessOut, "↑/↓ scroll · ⎋ close") {
		t.Fatalf("unexpected session info overlay:\n%s", sessOut)
	}

	usageOv := newUsageOverlay(sdk.UITheme{}, "github-copilot", "gemini-4-neon-1m", 100, 200, 0, 0, 1, 0.01)
	if !strings.Contains(stripANSI(strings.Join(usageOv.Render(122), "\n")), "╭─ Usage ") {
		t.Fatalf("missing Usage header")
	}
	_, _ = usageOv.HandleInput("\r")
	if !strings.Contains(stripANSI(strings.Join(usageOv.Render(122), "\n")), "╭─ Usage · Details ") {
		t.Fatalf("Enter did not toggle Usage Details tab")
	}

	treeOv := newTreeOverlay(sdk.UITheme{}, []sdk.BranchEntry{{ID: "1", Type: "model_change"}})
	treeOut := stripANSI(strings.Join(treeOv.Render(122), "\n"))
	if !strings.Contains(treeOut, "╭─ Session Tree ") || !strings.Contains(treeOut, "1 entries hidden by the current filter [default]") {
		t.Fatalf("unexpected tree overlay:\n%s", treeOut)
	}
}

func TestModelSettingsExtensionsGitOverlays(t *testing.T) {
	mOv := newModelHubOverlay(sdk.UITheme{}, []map[string]any{
		{"id": "gpt-6.1-sol", "provider": "github-copilot", "contextWindow": float64(272000)},
		{"id": "claude-opus-5.5", "provider": "github-copilot", "contextWindow": float64(328000)},
	}, []map[string]any{
		{"id": "gpt-6.1-sol", "provider": "github-copilot"},
		{"id": "claude-opus-5.5", "provider": "anthropic"},
	}, "github-copilot", "gpt-6.1-sol")
	mOut := stripANSI(strings.Join(mOv.Render(122), "\n"))
	if !strings.Contains(mOut, "╭─ Models ") || !strings.Contains(mOut, "All models") || !strings.Contains(mOut, "github-copilot/gpt-6.1-sol") || !strings.Contains(mOut, "anthropic") {
		t.Fatalf("unexpected model hub render:\n%s", mOut)
	}
	_, _ = mOv.HandleInput("o")
	_, _ = mOv.HandleInput("p")
	_, _ = mOv.HandleInput("u")
	if got := len(mOv.visibleModels()); got != 1 {
		t.Fatalf("expected search 'opu' to filter to 1 model, got %d", got)
	}
	var toggledTool string
	eOv := newExtensionsOverlay(
		sdk.UITheme{},
		[]sdk.CommandInfo{{Name: "skill:demo", Source: "skill", Description: "Demo skill"}},
		[]sdk.ToolInfo{{Name: "read", Description: "Read file"}},
		[]string{"read"},
		func(it extDashItem) (bool, error) {
			toggledTool = it.name
			return !it.active, nil
		},
	)
	if !strings.Contains(stripANSI(strings.Join(eOv.Render(122), "\n")), "╭─ Extension Control Center ") {
		t.Fatalf("unexpected extensions render")
	}
	_, _ = eOv.HandleInput("\x1b[B") // move to tool "read"
	_, _ = eOv.HandleInput(" ")      // Space toggles tool
	if toggledTool != "read" {
		t.Fatalf("Space did not toggle tool 'read', got %q", toggledTool)
	}

	var stagedPath string
	gOv := newGitOverlay(sdk.UITheme{}, "abc12345", "init", []gitFileEntry{{status: "M", path: "README.md", diff: []string{"+# hello"}}}, func(f gitFileEntry) ([]gitFileEntry, string) {
		stagedPath = f.path
		return nil, "Staged " + f.path
	})
	if !strings.Contains(stripANSI(strings.Join(gOv.Render(122), "\n")), "README.md") {
		t.Fatalf("unexpected git overlay render")
	}
	_, _ = gOv.HandleInput("s")
	if stagedPath != "README.md" {
		t.Fatalf("'s' did not trigger stage toggle for README.md, got %q", stagedPath)
	}
	for _, r := range gOv.Render(122) {
		if tui.VisibleWidth(r) > 122 {
			t.Fatalf("git overlay row exceeds 122 cols: %d", tui.VisibleWidth(r))
		}
	}
}
func TestRegisteredCommandsEndToEnd(t *testing.T) {
	var switchedModel string
	var persistedKey string
	var persistedVal any
	var navigatedTarget string
	var switchedSession string
	prevSet := SetSetting
	SetSetting = func(_ sdk.Context, key string, value any, persist bool) error {
		if persist {
			persistedKey = key
			persistedVal = value
		}
		return nil
	}
	defer func() { SetSetting = prevSet }()

	_, h := newTestExtension(t, hostOptions{
		OnCall: func(method string, args map[string]any) (map[string]any, string) {
			switch method {
			case "ui.custom":
				title, _ := args["title"].(string)
				switch title {
				case "Models":
					return map[string]any{"ok": true, "result": "github-copilot/claude-opus-5.5"}, ""
				case "Session Tree":
					return map[string]any{"ok": true, "result": "entry-42"}, ""
				case "Resume Session":
					return map[string]any{"ok": true, "result": "/tmp/resumed.jsonl"}, ""
				}
				return map[string]any{"ok": false}, ""
			case "resolveModel":
				spec, _ := args["spec"].(string)
				return map[string]any{"model": map[string]any{"id": spec}}, ""
			case "setModel":
				if mObj, ok := args["model"].(map[string]any); ok {
					switchedModel, _ = mObj["id"].(string)
				}
				return map[string]any{"ok": true}, ""
			case "navigateTree":
				navigatedTarget, _ = args["targetId"].(string)
				return map[string]any{"cancelled": false}, ""
			case "switchSession":
				switchedSession, _ = args["sessionPath"].(string)
				return map[string]any{"cancelled": false}, ""
			}
			return nil, ""
		},
	})

	// /model: selects model, persists default, switches session model
	if _, errMsg := h.callCommand("model", ""); errMsg != "" {
		t.Fatalf("/model failed: %s", errMsg)
	}
	if switchedModel != "github-copilot/claude-opus-5.5" || persistedKey != "modelRoles.default" || persistedVal != "github-copilot/claude-opus-5.5" {
		t.Fatalf("/model did not switch+persist: model=%q key=%q val=%v", switchedModel, persistedKey, persistedVal)
	}

	// /tree: opens overlay and navigates to chosen entry
	if _, errMsg := h.callCommand("tree", ""); errMsg != "" {
		t.Fatalf("/tree failed: %s", errMsg)
	}
	if navigatedTarget != "entry-42" {
		t.Fatalf("/tree did not navigate to entry-42: got %q", navigatedTarget)
	}

	// /resume: opens overlay and switches to chosen session
	if _, errMsg := h.callCommand("resume", ""); errMsg != "" {
		t.Fatalf("/resume failed: %s", errMsg)
	}
	if switchedSession != "/tmp/resumed.jsonl" {
		t.Fatalf("/resume did not switch session: got %q", switchedSession)
	}

	// /hotkeys, /session, /changelog, /debug all open overlays cleanly
	for _, cmd := range []string{"hotkeys", "session", "changelog", "debug"} {
		if _, errMsg := h.callCommand(cmd, ""); errMsg != "" {
			t.Fatalf("/%s failed: %s", cmd, errMsg)
		}
	}
}

func TestRewindOverlayOpensAtBottomWithLatestSelected(t *testing.T) {
	items := make([]pickerItemSpec, 15)
	for i := range items {
		items[i] = pickerItemSpec{
			id:    "u" + string(rune('a'+i)),
			label: fmt.Sprintf("%d. prompt %d", i+1, i+1),
		}
	}
	ov := newRewindOverlay(sdk.UITheme{}, items)
	if ov.selected != 14 {
		t.Fatalf("initial selected = %d, want 14 (latest item)", ov.selected)
	}
	rendered := stripANSI(strings.Join(ov.Render(100), "\n"))
	if !strings.Contains(rendered, "╭─ Rewind to message ") {
		t.Fatalf("missing rewind header:\n%s", rendered)
	}
	if !strings.Contains(rendered, "❯ 15. prompt 15") {
		t.Fatalf("latest item not selected at bottom:\n%s", rendered)
	}
	if strings.Contains(rendered, "  1. prompt 1") {
		t.Fatalf("expected scrolled-to-bottom window without first item:\n%s", rendered)
	}

	// Up moves to item 14, Enter confirms item 14.
	_, _ = ov.HandleInput("\x1b[A")
	if ov.selected != 13 {
		t.Fatalf("after Up selected = %d, want 13", ov.selected)
	}
	res, err := ov.HandleInput("\r")
	if err != nil || !res.Done || res.Value != items[13].id {
		t.Fatalf("Enter returned done=%v val=%v err=%v, want %q", res.Done, res.Value, err, items[13].id)
	}

	// Fresh overlay: Enter immediately picks latest item; Esc cancels.
	ov2 := newRewindOverlay(sdk.UITheme{}, items)
	res2, err := ov2.HandleInput("\r")
	if err != nil || !res2.Done || res2.Value != items[14].id {
		t.Fatalf("immediate Enter returned done=%v val=%v err=%v, want %q", res2.Done, res2.Value, err, items[14].id)
	}
	ov3 := newRewindOverlay(sdk.UITheme{}, items)
	res3, err := ov3.HandleInput("\x1b")
	if err != nil || !res3.Done || res3.Value != nil {
		t.Fatalf("Esc returned done=%v val=%v err=%v, want cancelled", res3.Done, res3.Value, err)
	}
}

// omp 19.8.x: the Agent Hub `/` filter also searches the task summary on the row.
func TestAgentHubOverlaySearchMatchesTaskSummary(t *testing.T) {
	o := newAgentHubOverlay(sdk.UITheme{}, surface.AgentHubSnapshot{
		Agents: []surface.AgentHubItem{
			{ID: "Alpha", Task: "Check cache expiry"},
			{ID: "Beta", DisplayName: "startup", Task: "Review startup time"},
		},
	})
	ids := func() []string {
		var out []string
		for _, ag := range o.agents() {
			out = append(out, ag.ID)
		}
		return out
	}
	for _, key := range []string{"/", "c", "a", "c", "h", "e", " ", "e", "x", "p"} {
		if res, err := o.HandleInput(key); err != nil || res.Done {
			t.Fatalf("HandleInput(%q) = %+v, %v", key, res, err)
		}
	}
	if got := ids(); len(got) != 1 || got[0] != "Alpha" {
		t.Fatalf("task summary search kept %v, want [Alpha]", got)
	}
	if out := strings.Join(o.Render(100), "\n"); !strings.Contains(out, "/cache exp") || strings.Contains(out, "Beta") {
		t.Fatalf("render does not show the filtered roster:\n%s", out)
	}
	// Escape leaves the search first; the overlay stays open with the full roster.
	if res, _ := o.HandleInput("\x1b"); res.Done {
		t.Fatalf("Escape in search closed the overlay")
	}
	if got := ids(); len(got) != 2 {
		t.Fatalf("roster after Escape = %v, want both agents", got)
	}
	for _, key := range []string{"/", "z", "z"} {
		_, _ = o.HandleInput(key)
	}
	if got := ids(); len(got) != 0 {
		t.Fatalf("unmatched query kept %v", got)
	}
	if out := strings.Join(o.Render(100), "\n"); !strings.Contains(out, "No agents match the search") {
		t.Fatalf("empty result row missing:\n%s", out)
	}
	_, _ = o.HandleInput("\x1b")
	if res, _ := o.HandleInput("\x1b"); !res.Done {
		t.Fatalf("Escape outside search must close the overlay")
	}
}
