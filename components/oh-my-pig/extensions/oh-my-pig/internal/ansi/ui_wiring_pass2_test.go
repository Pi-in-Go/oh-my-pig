package ansi

import (
	"strings"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestRegisterTranscriptCardRenderersAndAllTenCards(t *testing.T) {
	ext := sdk.New("test-ansi-cards")
	RegisterTranscriptCardRenderers(ext)

	theme := sdk.UITheme{}

	// Verify parser & card output for advisor notes with both structured details and plain fallback.
	notes := parseAdvisorNotesFromMessage(map[string]any{
		"details": map[string]any{
			"notes": []any{
				map[string]any{"severity": "blocker", "advisor": "security", "note": "Do not log secrets"},
				map[string]any{"severity": "concern", "advisor": "perf", "note": "Avoid O(n^2) scan"},
			},
		},
	})
	if len(notes) != 2 || notes[0].Severity != "blocker" || notes[0].Advisor != "security" {
		t.Fatalf("unexpected parsed advisor notes: %+v", notes)
	}
	fallbackNotes := parseAdvisorNotesFromMessage(map[string]any{
		"content": "- [blocker] Fix race condition\n- concern: Check nil pointer",
	})
	if len(fallbackNotes) != 2 || fallbackNotes[0].Severity != "blocker" || fallbackNotes[1].Severity != "concern" {
		t.Fatalf("unexpected fallback advisor notes: %+v", fallbackNotes)
	}
	advLines := RenderAdvisorCard(theme, notes, false, 80)
	if !strings.Contains(StripANSI(strings.Join(advLines, "\n")), "Do not log secrets") {
		t.Fatalf("expected advisor note in rendered card")
	}

	// Verify IRC card rendering.
	ircLines := RenderIRCCard(theme, "incoming", "Scout", "Main", "Line 1\nLine 2\nLine 3\nLine 4", "2s ago", []string{"auto"}, false, 80)
	ircPlain := StripANSI(strings.Join(ircLines, "\n"))
	if !strings.Contains(ircPlain, "Scout") || !strings.Contains(ircPlain, "Main") || !strings.Contains(ircPlain, "+1 more lines") {
		t.Fatalf("unexpected IRC card: %q", ircPlain)
	}
}

func TestLiveStatusFeedsRetryHeaderStreamAndShimmer(t *testing.T) {
	theme := sdk.UITheme{}
	st := newChromeState()

	// 1. Auto-retry via EditorStatusEmbedder -> RenderRetryWorkingRow
	st.onEditorWorkingStatus(&sdk.EditorStatus{
		Kind:    "retry",
		Message: "Rate limited, retry 2/5 in 12s",
	})
	if st.data.RetryAttempt != 2 || st.data.RetryMaxAttempts != 5 || st.data.RetryTotalSeconds != 12 {
		t.Fatalf("unexpected retry state: attempt=%d max=%d total=%d", st.data.RetryAttempt, st.data.RetryMaxAttempts, st.data.RetryTotalSeconds)
	}
	bandRows := RenderStatusBandWidget(theme, st.data, 100)
	bandPlain := StripANSI(strings.Join(bandRows, "\n"))
	if !strings.Contains(bandPlain, "Retrying") || !strings.Contains(bandPlain, "attempt 2 of 5") {
		t.Fatalf("expected retry working row in status band widget, got: %q", bandPlain)
	}
	st.onEditorWorkingStatus(nil)
	if st.data.RetryAttempt != 0 {
		t.Fatalf("expected retry state cleared on nil status")
	}

	// 2. Working shimmer wired into RenderStatusBandWidget
	d := StatusLineData{
		Working:        true,
		WorkingMessage: "Analyzing files…",
		Now:            time.UnixMilli(123456),
		ModelName:      "Test",
	}
	shimmerRows := RenderStatusBandWidget(theme, d, 100)
	if !strings.Contains(StripANSI(strings.Join(shimmerRows, "\n")), "Analyzing files…") {
		t.Fatalf("expected shimmer working row in status band widget")
	}

	// 3. Idle retry hint row wired into RenderStatusBandWidget
	dHint := StatusLineData{
		ShowRetryHint: true,
		ModelName:     "Test",
	}
	hintRows := RenderStatusBandWidget(theme, dHint, 100)
	if !strings.Contains(StripANSI(strings.Join(hintRows, "\n")), "to retry") {
		t.Fatalf("expected retry hint row in status band widget, got: %q", StripANSI(strings.Join(hintRows, "\n")))
	}

	// 4. Provider response headers -> Quota & PromptCacheState
	st.onAfterProviderResponse(sdk.Context{}, map[string]any{
		"headers": map[string]any{
			"anthropic-ratelimit-unified-5h-utilization": "0.62",
			"x-cache": "HIT",
		},
	})
	if st.data.Quota == nil || st.data.Quota.FiveHour == nil || int(st.data.Quota.FiveHour.Percent) != 62 {
		t.Fatalf("expected 5h quota 62%%, got %+v", st.data.Quota)
	}
	if st.data.PromptCacheState != "warm" {
		t.Fatalf("expected warm prompt cache state, got %q", st.data.PromptCacheState)
	}

	// 5. Provider stream event -> StreamLive
	st.onProviderStreamEvent(map[string]any{"type": "content_block_delta"})
	if !st.data.StreamLive {
		t.Fatalf("expected StreamLive=true on provider stream event")
	}
}

func TestAutoresearchAndDockPanelsPickers(t *testing.T) {
	theme := sdk.UITheme{}
	for _, tool := range []string{"init_experiment", "update_notes", "log_experiment", "run_experiment"} {
		if RenderersForTool(tool) == nil {
			t.Fatalf("expected RenderersForTool(%q) to be registered", tool)
		}
	}

	tray := RenderDockTray(theme, []TrayItem{
		{Kind: "agent", ID: "a1", Name: "Scout", Status: "running", Model: "sonnet", ToolCount: 3, Doing: "grepping"},
		{Kind: "job", ID: "j1", Name: "pytest", Status: "running", Glance: "12/20", Spark: []float64{1, 3, 5, 4}},
		{Kind: "done", ID: "done", DoneNames: []string{"Worker1", "lint"}},
	}, "a1", 90)
	trayPlain := StripANSI(strings.Join(tray, "\n"))
	if !strings.Contains(trayPlain, "Scout") || !strings.Contains(trayPlain, "pytest") || !strings.Contains(trayPlain, "Done (2)") || !strings.Contains(trayPlain, "Peek · Scout") {
		t.Fatalf("unexpected dock tray output: %q", trayPlain)
	}

	subHUD := RenderSubagentsHUD(theme, []TrayItem{
		{Name: "A", Status: "running"},
		{Name: "B", Status: "running"},
		{Name: "C", Status: "running"},
		{Name: "D", Status: "running"},
	}, false, 80)
	if !strings.Contains(StripANSI(strings.Join(subHUD, "\n")), "+1 more subagents") {
		t.Fatalf("expected subagents HUD overflow line")
	}

	defHUD := RenderDeferredOutputsHUD(theme, []string{"hello\nworld"}, 6, "Esc", 80)
	if !strings.Contains(StripANSI(strings.Join(defHUD, "\n")), "1 command output") {
		t.Fatalf("expected deferred outputs HUD footer")
	}

	appr := RenderApprovalDialog(theme, "Approve bash", []string{"rm -rf /tmp/foo"}, []string{"Allow", "Deny"}, 1, true, 80)
	if !strings.Contains(StripANSI(strings.Join(appr, "\n")), "Deny and send message") {
		t.Fatalf("expected drafting deny relabel in approval dialog")
	}

	btw := RenderBTWInjectCallout(theme, "Check logs too", true, "Sent", 70)
	if !strings.Contains(StripANSI(strings.Join(btw, "\n")), "➤") {
		t.Fatalf("expected sent arrow in BTW inject callout")
	}

	btwOv := RenderBTWOverlay(theme, "BTW", true, []string{"Answer body"}, "success", "Done", "Esc close", 70)
	if !strings.Contains(StripANSI(strings.Join(btwOv, "\n")), "✓ Copied") {
		t.Fatalf("expected copied badge in BTW overlay")
	}

	pause := RenderPauseScreen(theme, "My Session", true, 0, 0, "12s", 80, 24)
	if !strings.Contains(StripANSI(strings.Join(pause, "\n")), "P A U S E D") {
		t.Fatalf("expected full pause banner")
	}

	hist := RenderHistoryPicker(theme, "git", []HistoryRow{{Text: "git status", When: "2m ago"}}, 0, 80)
	if !strings.Contains(StripANSI(strings.Join(hist, "\n")), "git status") {
		t.Fatalf("expected history row")
	}

	copyP := RenderCopyPicker(theme, []string{"Code block 1", "Code block 2"}, 0, 80)
	if !strings.Contains(StripANSI(strings.Join(copyP, "\n")), "╭┄") {
		t.Fatalf("expected dashed selection box in copy picker")
	}

	wiz := RenderSetupWizardStep(theme, 2, 5, "Choose Theme", "Pick a palette", []string{"Titanium", "Onyx"}, 0, 80)
	if !strings.Contains(StripANSI(strings.Join(wiz, "\n")), "Step 2/5") {
		t.Fatalf("expected step progress in setup wizard")
	}

	form := RenderFormView(theme, "Config", []FormField{{Label: "API Base", Value: "https://example.com", Focused: true, Required: true}}, 80)
	if !strings.Contains(StripANSI(strings.Join(form, "\n")), "API Base *") {
		t.Fatalf("expected required form label")
	}

	mp := RenderMentionPicker(theme, []string{"All", "Files"}, 0, "Files", []MentionPickerRow{{Label: "main.go", Detail: "cmd/main.go"}}, 0, []string{"low", "high"}, 1, 90)
	if !strings.Contains(StripANSI(strings.Join(mp, "\n")), "main.go") {
		t.Fatalf("expected mention picker row")
	}
	chips := RenderAttachmentChips(theme, []AttachmentChip{{Title: "paste.txt", Meta: "12L", Preview: []string{"hello"}}}, 80)
	if len(chips) != 6 {
		t.Fatalf("expected 6-row attachment chip, got %d", len(chips))
	}
	er := RenderExecRunCard(theme, "bash", "echo hi", "hi", "done", 0, false, 80)
	if !strings.Contains(StripANSI(strings.Join(er, "\n")), "$ echo hi") {
		t.Fatalf("expected exec-run command header")
	}
	mv := RenderMoveOverlay(theme, "/tmp", []string{"/tmp/a", "/tmp/b"}, 0, 80)
	if !strings.Contains(StripANSI(strings.Join(mv, "\n")), "▶ /tmp/a") {
		t.Fatalf("expected move overlay selected dir")
	}
	cl := RenderCleanseLive(theme, "Repairing", 2, 4, []string{"lane-1"}, "3s", 80)
	if !strings.Contains(StripANSI(strings.Join(cl, "\n")), "2/4") {
		t.Fatalf("expected cleanse live progress")
	}
	if fg := RenderForkGraphLane(theme, 3, 1, true); !strings.Contains(StripANSI(fg), "◇") {
		t.Fatalf("expected split glyph in fork graph lane")
	}
	lb := RenderLinkBrowserOverlay(theme, []struct{ Tag, Label, URL string }{{"aa", "Docs", "https://example.com"}}, "a", 80)
	if !strings.Contains(StripANSI(strings.Join(lb, "\n")), "Docs") {
		t.Fatalf("expected link browser row")
	}
}

func TestTerminalTitleAndEmbeddedPercentParity(t *testing.T) {
	// Terminal title rules (upstream title-generator.ts:501-518)
	if got := FormatTerminalTitle("", "/home/user/tmp", false, 0, true, "centered", ""); got != "π > tmp" {
		t.Fatalf("idle title = %q, want %q", got, "π > tmp")
	}
	if got := FormatTerminalTitle("My Session", "/home/user/tmp", false, 0, true, "centered", "work"); got != "work π > My Session" {
		t.Fatalf("prefixed session title = %q, want %q", got, "work π > My Session")
	}
	if got := FormatTerminalTitle("", "/home/user/tmp", false, 0, false, "centered", ""); got != "π: tmp" {
		t.Fatalf("no-spinner title = %q, want %q", got, "π: tmp")
	}
	if got := FormatTerminalTitle("", "/home/user/tmp", true, 0, true, "centered", ""); got != "π \u2819 tmp" {
		t.Fatalf("working spinner title = %q, want %q", got, "π \u2819 tmp")
	}

	// Embedded context percent formatting for every range including zero (upstream ui/styles/status/top.ts:31)
	cases := []struct {
		pct  float64
		want string
	}{
		{0, "0%"},
		{0.04, "0.0%"},
		{0.4, "0.4%"},
		{0.7, "0.7%"},
		{0.96, "1.0%"},
		{1.0, "1%"},
		{1.61, "2%"},
		{1.78, "2%"},
		{100, "100%"},
		{105.4, "105%"},
	}
	for _, tc := range cases {
		if got := formatEmbeddedContextPercent(tc.pct); got != tc.want {
			t.Errorf("formatEmbeddedContextPercent(%v) = %q, want %q", tc.pct, got, tc.want)
		}
	}
}
