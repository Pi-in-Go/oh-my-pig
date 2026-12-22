package slashui

import (
	"slices"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestSlashOrderAndSkillCollapse(t *testing.T) {
	// Deliberately scrambled PiG input order with [t] tags and multiple skills.
	raw := []sdk.AutocompleteItem{
		{Value: "settings", Label: "settings", Description: "Open settings menu"},
		{Value: "model", Label: "model", Description: "<provider/model> — Select model (opens selector UI)"},
		{Value: "tree", Label: "tree", Description: "Navigate session tree (switch branches)"},
		{Value: "thinking", Label: "thinking", Description: "<level> — Set thinking level"},
		{Value: "session", Label: "session", Description: "Show session info and stats"},
		{Value: "fork", Label: "fork", Description: "Create a new fork from a previous user message"},
		{Value: "compact", Label: "compact", Description: "Manually compact the session context"},
		{Value: "resume", Label: "resume", Description: "Resume another session"},
		{Value: "context", Label: "context", Description: "[t] Browse context usage and detailed content"},
		{Value: "goal", Label: "goal", Description: "[t] Toggle goal mode (persistent autonomous objective for this session)"},
		{Value: "sprite", Label: "sprite", Description: "Select the PiG login sprite."},
		{Value: "skill:alpha", Label: "skill:alpha", Description: "[u] Alpha skill"},
		{Value: "skill:beta", Label: "skill:beta", Description: "[u] Beta skill"},
	}

	entries := buildCandidates(raw, map[string]string{
		"skill:alpha": "skill",
		"skill:beta":  "skill",
		"context":     "extension",
		"goal":        "extension",
	}, nil)

	got := rankSlashCommands(entries, "")

	wantOrder := []string{
		"skill:",
		"compact",
		"session",
		"tree",
		"context",
		"settings",
		"resume",
		"model",
		"goal",
		"fork",
	}

	gotNames := make([]string, len(got))
	for i, item := range got {
		gotNames[i] = item.Value
	}
	if !slices.Equal(gotNames, wantOrder) {
		t.Fatalf("order mismatch:\n got: %v\nwant: %v", gotNames, wantOrder)
	}

	// PiG-only commands remain discoverable when typing a prefix.
	gotSprite := rankSlashCommands(entries, "sprite")
	if len(gotSprite) != 1 || gotSprite[0].Value != "sprite" {
		t.Fatalf("/sprite got %v, want [sprite]", gotSprite)
	}

	// Verify collapsed skill: row
	if got[0].Description != "2 skills" {
		t.Errorf("skill: description = %q, want %q", got[0].Description, "2 skills")
	}
	if got[0].Icon != "✦" {
		t.Errorf("skill: icon = %q, want %q", got[0].Icon, "✦")
	}

	// Verify omp icons on shared commands
	wantIcons := map[string]string{
		"compact":  "🗜",
		"session":  "🆔",
		"tree":     "🌳",
		"context":  "◫",
		"settings": "🎛",
		"resume":   "🕘",
		"model":    "⬢",
		"goal":     "🎯",
		"fork":     "⑂",
	}
	for _, item := range got {
		if want, ok := wantIcons[item.Value]; ok && item.Icon != want {
			t.Errorf("icon(%q) = %q, want %q", item.Value, item.Icon, want)
		}
	}
}

func TestSlashMoRanking(t *testing.T) {
	// Representative set of commands oh-my-pig has, matching omp's /mo scenario.
	raw := []sdk.AutocompleteItem{
		{Value: "model", Label: "model", Description: "<provider/model> — Select model (opens selector UI)"},
		{Value: "modelpreset", Label: "modelpreset", Description: "[t] Save and switch model presets (role models + thinking level)"},
		{Value: "scoped-models", Label: "scoped-models", Description: "Enable/disable models for Ctrl+P cycling"},
		{Value: "memory", Label: "memory", Description: "[t] Inspect or manage long-term memory backend"},
		{Value: "import", Label: "import", Description: "Import a JSONL session, preserving its ID and working directory"},
		{Value: "goal", Label: "goal", Description: "[t] Toggle goal mode (persistent autonomous objective for this session)"},
		{Value: "plan", Label: "plan", Description: "[t] Toggle plan mode (agent plans before executing)"},
		{Value: "plan-review", Label: "plan-review", Description: "[t] Re-open the plan review for the latest plan (plan mode only)"},
		{Value: "vibe", Label: "vibe", Description: "[t] Toggle vibe mode (direct persistent fast/good worker sessions; read-only toolset)"},
	}

	entries := buildCandidates(raw, nil, nil)
	got := rankSlashCommands(entries, "mo")

	// Prefix matches (score 900) come first in omp order: model, modelpreset.
	// Next are name subsequence matches (memory: m...o? no, "memory" has m-e-m-o -> "mo" subsequence,
	// "scoped-models" has "mo" substring score 60, "import" has m-o? no, i-m-p-o -> subsequence).
	if len(got) < 2 {
		t.Fatalf("expected at least 2 matches for /mo, got %d", len(got))
	}
	if got[0].Value != "model" || got[1].Value != "modelpreset" {
		t.Fatalf("top 2 for /mo = [%q, %q], want [\"model\", \"modelpreset\"]", got[0].Value, got[1].Value)
	}
	// Description matches ("goal", "plan", "plan-review", "vibe" all contain "mode" -> "mo" substring * 0.5 = 30)
	// must appear in omp order after stronger name matches.
	descIdx := map[string]int{}
	for i, item := range got {
		descIdx[item.Value] = i
	}
	for _, pair := range [][2]string{{"goal", "plan"}, {"plan", "plan-review"}, {"plan-review", "vibe"}} {
		a, okA := descIdx[pair[0]]
		b, okB := descIdx[pair[1]]
		if !okA || !okB {
			t.Fatalf("expected %q and %q in /mo results, got %v", pair[0], pair[1], got)
		}
		if a >= b {
			t.Errorf("expected %q (idx %d) before %q (idx %d) in /mo", pair[0], a, pair[1], b)
		}
	}
}

func TestSkillSegmentBreakoutAndExpansion(t *testing.T) {
	raw := []sdk.AutocompleteItem{
		{Value: "jobs", Label: "jobs", Description: "[t] Show async background jobs status"},
		{Value: "skill:research-job-runner", Label: "skill:research-job-runner", Description: "[u] Run research jobs"},
		{Value: "skill:humanizer", Label: "skill:humanizer", Description: "[u] Humanize text"},
	}
	entries := buildCandidates(raw, map[string]string{
		"skill:research-job-runner": "skill",
		"skill:humanizer":           "skill",
	}, nil)

	// `/job` matches ordinary command `jobs` at tier 900, so skill segment tie (900 <= 900) stays hidden.
	gotJob := rankSlashCommands(entries, "job")
	if len(gotJob) != 1 || gotJob[0].Value != "jobs" {
		t.Fatalf("/job got %v, want only [jobs]", gotJob)
	}

	// `/hum` has no competing command (tier 0), so `skill:humanizer` breaks out at tier 900.
	gotHum := rankSlashCommands(entries, "hum")
	if len(gotHum) != 1 || gotHum[0].Value != "skill:humanizer" {
		t.Fatalf("/hum got %v, want [skill:humanizer]", gotHum)
	}

	// `/skill:` expands individual skills without collapsing.
	gotSkills := rankSlashCommands(entries, "skill:")
	if len(gotSkills) != 2 {
		t.Fatalf("/skill: got %d items (%v), want 2", len(gotSkills), gotSkills)
	}
}

func TestStripSourceTag(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"[t] Save and switch model presets", "Save and switch model presets"},
		{"[u] User prompt", "User prompt"},
		{"[p] Project prompt", "Project prompt"},
		{"[u:npm:@scope/pkg@1.0.0] From npm", "From npm"},
		{"[p:git:github.com/a/b] From git", "From git"},
		{"[t]", ""},
		{"[optional] Keep non-tag brackets", "[optional] Keep non-tag brackets"},
		{"Plain description", "Plain description"},
	}
	for _, tc := range cases {
		if got := stripSourceTag(tc.in); got != tc.want {
			t.Errorf("stripSourceTag(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLiveDescriptions(t *testing.T) {
	tokens := 16895
	pct := 1.611
	snap := &snapshot{
		state: &LiveStateProvider{
			Setting: func(_ sdk.Context, key string) any {
				switch key {
				case "goal.enabled", "plan.enabled", "browser.enabled", "browser.headless", "skillful":
					return true
				case "extendedContext", "advisor.enabled":
					return false
				}
				return nil
			},
			ModeState:  func(_ sdk.Context) string { return "" },
			VibeActive: func(_ sdk.Context) bool { return false },
			TodoCounts: func(_ sdk.Context) (int, int, int, int, bool) { return 3, 2, 1, 1, true },
			JobCounts:  func(_ sdk.Context) (int, int, bool) { return 0, 0, true },
			ModelPresetCount: func(_ sdk.Context) (int, bool) {
				return 0, true
			},
		},
		modelLoaded:    true,
		model:          &sdk.ModelInfo{Provider: "github-copilot", ID: "gemini-4-neon-1m"},
		usageLoaded:    true,
		usage:          &sdk.ContextUsage{Tokens: &tokens, ContextWindow: 1048576, Percent: &pct},
		toolsLoaded:    true,
		activeTools:    12,
		allTools:       15,
		thinkingLoaded: true,
		thinkingLevel:  "high",
		idleLoaded:     true,
		isIdle:         true,
	}

	cases := map[string]string{
		"compact":          "Compact: context 2% used",
		"context":          "Context: 2% (16,895/1,048,576)",
		"model":            "Model: github-copilot/gemini-4-neon-1m",
		"switch":           "Model: github-copilot/gemini-4-neon-1m",
		"goal":             "Goal: off",
		"plan":             "Plan: off",
		"plan-review":      "Plan review: plan mode inactive",
		"vibe":             "Vibe: off",
		"precise":          "Precise: off",
		"loop":             "Loop: off",
		"modelpreset":      "Presets: none saved",
		"effort":           "Thinking: high",
		"skillful":         "Skill listing: on",
		"extended-context": "Extended context: off",
		"advisor":          "Advisor: off",
		"browser":          "Browser: headless",
		"todo":             "Todos: 2 open (1 in progress, 1 done)",
		"jobs":             "Jobs: none",
		"tools":            "Tools: 12 active / 15 available",
		"force":            "Force: 12 active tools",
		"clear":            "Clear: drop context, keep session",
		"login":            "Login: choose provider",
	}

	for cmd, want := range cases {
		if got := snap.liveDescription(cmd); got != want {
			t.Errorf("liveDescription(%q) = %q, want %q", cmd, got, want)
		}
	}

	// Precise mode active & mutual-exclusion live descriptions.
	snapPrecise := &snapshot{
		state: &LiveStateProvider{
			ModeState: func(sdk.Context) string { return "precise" },
		},
	}
	for cmd, want := range map[string]string{
		"precise": "Precise: on",
		"plan":    "Plan: blocked by precise mode",
		"vibe":    "Vibe: blocked by precise mode",
		"goal":    "Goal: blocked by precise mode",
	} {
		if got := snapPrecise.liveDescription(cmd); got != want {
			t.Errorf("precise active liveDescription(%q) = %q, want %q", cmd, got, want)
		}
	}
}

func TestApplySkillNamespaceCompletion(t *testing.T) {
	got := applySkillNamespaceCompletion([]string{"/sk"}, 0, 3, "/sk")
	if len(got.Lines) != 1 || got.Lines[0] != "/skill:" {
		t.Fatalf("lines = %v, want [\"/skill:\"]", got.Lines)
	}
	if got.CursorCol != len("/skill:") {
		t.Fatalf("cursorCol = %d, want %d", got.CursorCol, len("/skill:"))
	}
}

func TestNoIconEqualsSelectionMarker(t *testing.T) {
	const marker = "❯"
	for _, spec := range ompSpecs {
		if spec.icon == marker {
			t.Errorf("ompSpecs[%q].icon == %q (collides with selection marker)", spec.name, marker)
		}
	}
	for _, tc := range []struct{ name, source string }{
		{"scoped-models", ""},
		{"import", ""},
		{"clone", ""},
		{"trust", ""},
		{"reload", ""},
		{"dirs", ""},
		{"exit", ""},
		{"custom-ext", "extension"},
		{"custom-prompt", "prompt"},
		{"skill:foo", "skill"},
	} {
		if got := iconForCommand(tc.name, tc.source); got == marker {
			t.Errorf("iconForCommand(%q, %q) == %q (collides with selection marker)", tc.name, tc.source, marker)
		}
	}
	// Extension commands without a dedicated omp icon keep 🧩.
	if got := iconForCommand("custom-ext", "extension"); got != "🧩" {
		t.Errorf("iconForCommand(custom-ext, extension) = %q, want 🧩", got)
	}
	// Built-in commands without a dedicated icon leave the icon slot blank.
	if got := iconForCommand("scoped-models", ""); got != "" {
		t.Errorf("iconForCommand(scoped-models, \"\") = %q, want \"\"", got)
	}
}
