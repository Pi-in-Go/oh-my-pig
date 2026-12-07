package ansi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/kit"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

func TestStatusLineAll29SegmentsAndPresets(t *testing.T) {
	theme := sdk.UITheme{}
	pct := 42.5
	tok := 54400
	resetMin := 35
	resetHr := 12
	used := 12000
	budget := 50000
	now := time.Date(2026, 12, 6, 14, 30, 45, 0, time.UTC)

	d := StatusLineData{
		ModelID:            "claude-opus-4-6",
		ModelName:          "Claude Opus 4.6",
		ModelProvider:      "anthropic",
		ModelReasoning:     true,
		ThinkingLevel:      "high",
		AdvisorStatus:      "running",
		FastTier:           "ultrafast",
		SlowModeLabel:      "slow",
		Cwd:                "/Users/test/Projects/demo",
		GitBranch:          "main",
		GitStaged:          2,
		GitUnstaged:        3,
		GitUntracked:       1,
		PRNumber:           42,
		PRURL:              "https://github.com/org/repo/pull/42",
		Hyperlinks:         true,
		SessionID:          "abcdef0123456789",
		SessionName:        "My Session",
		SessionPinned:      true,
		Hostname:           "devbox",
		ActiveMs:           95000,
		TokensIn:           15000,
		TokensOut:          3200,
		TokensCacheRead:    12000,
		TokensCacheWrite:   2000,
		TokensPerSecond:    64.2,
		PromptCacheState:   "warm",
		EstimatedCost:      1.25,
		SubagentCost:       0.40,
		PricingPeriod:      "peak",
		PremiumRequests:    2,
		AIUCredits:         1.5,
		ForkBaselineCost:   0.50,
		AdvisorCost:        0.15,
		ContextPercent:     &pct,
		ContextWindow:      128000,
		ContextTokens:      &tok,
		Compactions:        2,
		Subagents:          3,
		JobsCount:          1,
		JobGlanceText:      "ok",
		JobGlanceSpark:     []float64{1, 3, 2, 5, 4},
		HookStatuses:       []string{"lint:ok", "tests:pass"},
		CollabRole:         "host",
		CollabParticipants: 2,
		StreamLive:         true,
		StreamViewers:      7,
		Recording:          true,
		Vim:                &StatusVim{Mode: "visual-line", Display: "text", SelectedLines: 4, Pending: "d"},
		TreeBranchIndex:    2,
		TreeBranchCount:    3,
		TreeAhead:          1,
		GoalState:          &StatusGoal{Enabled: true, Status: "active", ShowBudget: true, TokensUsed: &used, TokenBudget: &budget},
		Quota: &StatusQuota{
			Tier:     "Pro",
			FiveHour: &StatusQuotaWindow{Percent: 60, Reset: &resetMin},
			SevenDay: &StatusQuotaWindow{Percent: 20, Reset: &resetHr},
		},
		Now: now,
	}

	p := paletteFromTheme(theme)
	spec := resolveStatusPreset(d)
	syms := activeSymbolsFor("unicode")

	all29 := []string{
		"pi", "status", "model", "mode", "path", "git", "pr", "subagents",
		"token_in", "token_out", "token_total", "token_rate", "cost",
		"context_pct", "context_total", "time_spent", "time", "session",
		"hostname", "cache_read", "cache_write", "cache_hit", "cache",
		"session_name", "usage", "collab", "stream", "vim", "tree",
	}
	for _, segID := range all29 {
		got, _ := p.formatStatusSegment(segID, d, spec, syms)
		if strings.TrimSpace(StripANSI(got)) == "" {
			t.Errorf("segment %q rendered empty", segID)
		}
	}

	// Verify all 7 separator presets & 3 symbol presets render within width.
	for _, sep := range []string{"powerline", "powerline-thin", "slash", "pipe", "block", "none", "ascii"} {
		for _, sp := range SymbolPresetNames() {
			dd := d
			dd.Separator = sep
			dd.SymbolPreset = sp
			row := RenderStatusBand(theme, dd, 120)
			if w := tui.VisibleWidth(row); w > 120 {
				t.Errorf("RenderStatusBand(sep=%s, sym=%s) width=%d > 120", sep, sp, w)
			}
			if strings.TrimSpace(StripANSI(row)) == "" {
				t.Errorf("RenderStatusBand(sep=%s, sym=%s) rendered empty", sep, sp)
			}
		}
	}

	// Verify all 6 named presets and compact footer.
	for _, preset := range []string{"default", "minimal", "compact", "full", "nerd", "ascii"} {
		dd := d
		dd.Preset = preset
		rows := RenderStatusLine(theme, dd, 120)
		if len(rows) == 0 {
			t.Errorf("RenderStatusLine(preset=%s) returned 0 rows", preset)
		}
		for _, r := range rows {
			if w := tui.VisibleWidth(r); w > 120 {
				t.Errorf("RenderStatusLine(preset=%s) width=%d > 120", preset, w)
			}
		}
	}

	footer := RenderCompactFooter(theme, d, 80)
	if len(footer) != 2 {
		t.Fatalf("RenderCompactFooter len=%d, want 2", len(footer))
	}
	for i, r := range footer {
		if w := tui.VisibleWidth(r); w > 80 {
			t.Errorf("RenderCompactFooter row %d width=%d > 80", i, w)
		}
	}
}

func TestMCPRendererTerminalAndNative(t *testing.T) {
	if !isMCPToolName("mcp__github__list_issues") {
		t.Fatal("expected mcp__github__list_issues to match isMCPToolName")
	}
	if RenderersForTool("mcp__github__list_issues") == nil {
		t.Fatal("expected RenderersForTool to return renderer for mcp__* tool")
	}
	theme := sdk.UITheme{}
	p := paletteFromTheme(theme)

	// Call state
	callNode := p.renderMCPCard("mcp__github__list_issues", map[string]any{"repo": "omp"}, nil, false, false, false, 80)
	callLines := callNode.(*kit.Lines).Lines
	joinedCall := StripANSI(strings.Join(callLines, "\n"))
	if !strings.Contains(joinedCall, "github/list_issues") || !strings.Contains(joinedCall, "repo=") {
		t.Errorf("unexpected MCP call card:\n%s", joinedCall)
	}

	// JSON result state
	res := sdk.ToolRenderResult{
		Content: []map[string]any{{"type": "text", "text": `{"count": 3, "items": ["a", "b"]}`}},
		Details: map[string]any{"serverName": "github", "mcpToolName": "list_issues"},
	}
	resNode := p.renderMCPCard("mcp__github__list_issues", map[string]any{"repo": "omp"}, &res, false, true, false, 80)
	resLines := resNode.(*kit.Lines).Lines
	joinedRes := StripANSI(strings.Join(resLines, "\n"))
	if !strings.Contains(joinedRes, "github/list_issues") || !strings.Contains(joinedRes, "Args") || !strings.Contains(joinedRes, "count") {
		t.Errorf("unexpected MCP expanded JSON card:\n%s", joinedRes)
	}
}

func TestBashEnvPrefixAndSoleCommand(t *testing.T) {
	args := map[string]any{
		"command":       "go test ./...",
		"env":           map[string]any{"Z_VAR": "2", "A_VAR": "1"},
		"__partialJson": `{"env":{"B_VAR":"mid"}}`,
	}
	got := extractBashEnvPrefix(args)
	want := `A_VAR="1" B_VAR="mid" Z_VAR="2"`
	if got != want {
		t.Errorf("extractBashEnvPrefix = %q, want %q", got, want)
	}
	if !isSoleToolCommand("resolve --apply", "resolve") {
		t.Error("expected simple resolve command to be sole")
	}
	if isSoleToolCommand("resolve && echo done", "resolve") {
		t.Error("expected compound command not to be sole")
	}
}

func TestWorkingShimmerRetryAndAll8ComposerShapes(t *testing.T) {
	theme := sdk.UITheme{}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	shimmer := RenderWorkingRowShimmer(theme, "Thinking deeply…", now, "Demo", false, 80)
	if !strings.Contains(StripANSI(shimmer), "Thinking deeply…") {
		t.Errorf("shimmer row missing message: %q", StripANSI(shimmer))
	}
	retry := RenderRetryWorkingRow(theme, 2, 5, "rate limit", 4*time.Second, 10*time.Second, 80)
	plainRetry := StripANSI(retry)
	if !strings.Contains(plainRetry, "Retrying") || !strings.Contains(plainRetry, "attempt 2 of 5") || !strings.Contains(plainRetry, "Cancel") {
		t.Errorf("unexpected retry row: %q", plainRetry)
	}
	hint := RenderRetryHintRow(theme, "F5", 80)
	if !strings.Contains(StripANSI(hint), "F5 to retry") {
		t.Errorf("unexpected retry hint: %q", StripANSI(hint))
	}

	d := StatusLineData{ModelName: "Opus 4.6", Cwd: "/tmp/demo", ContextWindow: 128000}
	for _, shape := range ComposerShapeIDs() {
		rows := RenderComposerShape(theme, shape, []string{"hello world"}, nil, d, 80)
		if len(rows) == 0 {
			t.Errorf("shape %q rendered 0 rows", shape)
		}
		for i, r := range rows {
			if w := tui.VisibleWidth(r); w > 80 {
				t.Errorf("shape %q row %d width=%d > 80", shape, i, w)
			}
		}
	}
	if tok := ompGutterColorToken([]string{"$ print(1)"}, "high"); tok != "pythonMode" {
		t.Errorf("expected pythonMode for $ prefix, got %q", tok)
	}
}

func TestTranscriptCardsAndThemes(t *testing.T) {
	theme := sdk.UITheme{}
	adv := RenderAdvisorCard(theme, []AdvisorNote{
		{Severity: "blocker", Advisor: "sec", Note: "Fix SQL injection"},
		{Severity: "concern", Advisor: "perf", Note: "Avoid O(n^2) loop"},
		{Severity: "nit", Advisor: "style", Note: "Rename variable"},
		{Severity: "note", Advisor: "docs", Note: "Add comment"},
	}, false, 80)
	plainAdv := StripANSI(strings.Join(adv, "\n"))
	if !strings.Contains(plainAdv, "1 blocker") || !strings.Contains(plainAdv, "1 more note") {
		t.Errorf("unexpected advisor card:\n%s", plainAdv)
	}

	skill := RenderSkillCard(theme, "deploy", "prod", "Run deploy steps", 42, false, 80)
	if !strings.Contains(StripANSI(strings.Join(skill, "\n")), "/skill:deploy") {
		t.Errorf("unexpected skill card")
	}

	handoff := RenderHandoffSummary(theme, "before <handoff-context>Key context here</handoff-context> after", true, 80)
	if !strings.Contains(StripANSI(strings.Join(handoff, "\n")), "Key context here") {
		t.Errorf("unexpected handoff summary")
	}

	if !strings.Contains(StripANSI(strings.Join(RenderTTSRNotice(theme, []string{"no-force-push"}, false, 80), "\n")), "no-force-push") {
		t.Error("missing TTSR rule name")
	}
	if !strings.Contains(StripANSI(strings.Join(RenderTodoReminderNotice(theme, 1, 3, []string{"finish tests"}, 80), "\n")), "reminder 1/3") {
		t.Error("missing todo reminder")
	}
	if !strings.Contains(StripANSI(RenderElidedToolsMarker(theme, 2, 80)), "2 tool calls elided") {
		t.Error("missing elided tools marker")
	}
	if !strings.Contains(StripANSI(RenderCacheMissMarker(theme, 12000, 80)), "cache miss") {
		t.Error("missing cache miss marker")
	}
	if !strings.Contains(StripANSI(RenderServedModelMarker(theme, "opus", "sonnet", 80)), "served sonnet") {
		t.Error("missing served model marker")
	}

	// Verify all 100 built-in themes exist and are valid JSON.
	themesDir := filepath.Join("..", "..", "..", "..", "..", "..", "piglets", "oh-my-pig", "themes")
	entries, err := os.ReadDir(themesDir)
	if err != nil {
		t.Fatalf("ReadDir themes: %v", err)
	}
	jsonCount := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(themesDir, e.Name()))
		if err != nil {
			t.Fatalf("read theme %s: %v", e.Name(), err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("invalid json in theme %s: %v", e.Name(), err)
		}
		jsonCount++
	}
	if jsonCount < 100 {
		t.Errorf("expected 100 built-in themes, found %d", jsonCount)
	}
}
