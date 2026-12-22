package slashui

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestPigletCommandUsageRecordingDecayAndRanking(t *testing.T) {
	dir := t.TempDir()
	origDir := PigletUsageAgentDir
	t.Cleanup(func() { PigletUsageAgentDir = origDir })
	PigletUsageAgentDir = func() string { return dir }

	t0 := int64(1_700_000_000)
	RecordCommandUsage("/plan", t0)
	RecordCommandUsage("plan", t0)
	RecordCommandUsage("compact", t0)

	// Verify file persisted in piglet's own agent dir.
	usagePath := filepath.Join(dir, pigletUsageFileName)
	if _, err := os.Stat(usagePath); err != nil {
		t.Fatalf("expected %s to exist: %v", usagePath, err)
	}

	// At t0: plan=2.0, compact=1.0.
	scoresNow := loadPigletUsageScores(dir, t0)
	if math.Abs(scoresNow["plan"]-2.0) > 1e-9 {
		t.Fatalf("plan score at t0 = %v, want 2.0", scoresNow["plan"])
	}
	if math.Abs(scoresNow["compact"]-1.0) > 1e-9 {
		t.Fatalf("compact score at t0 = %v, want 1.0", scoresNow["compact"])
	}

	// After one 7-day half-life: plan=1.0, compact=0.5.
	tHalf := t0 + frecencyHalfLifeSec
	scoresHalf := loadPigletUsageScores(dir, tHalf)
	if math.Abs(scoresHalf["plan"]-1.0) > 1e-6 {
		t.Fatalf("plan score after 7d = %v, want 1.0", scoresHalf["plan"])
	}
	if math.Abs(scoresHalf["compact"]-0.5) > 1e-6 {
		t.Fatalf("compact score after 7d = %v, want 0.5", scoresHalf["compact"])
	}

	// Recording another use after 7d adds 1.0 to the decayed score (0.5 + 1.0 = 1.5).
	RecordCommandUsage("compact", tHalf)
	scoresAfter := loadPigletUsageScores(dir, tHalf)
	if math.Abs(scoresAfter["compact"]-1.5) > 1e-6 {
		t.Fatalf("compact score after reuse = %v, want 1.5", scoresAfter["compact"])
	}

	// Ranking reflects piglet usage: compact (1.5) ranks above plan (1.0) and unused commands (0).
	baseItems := []sdk.AutocompleteItem{
		{Value: "model", Label: "model", Description: "Select model"},
		{Value: "plan", Label: "plan", Description: "Toggle plan mode"},
		{Value: "compact", Label: "compact", Description: "Compact session"},
	}
	entries := buildCandidates(baseItems, nil, nil)
	ranked := rankSlashCommandsWithUsage(entries, "", scoresAfter)
	if len(ranked) != 3 {
		t.Fatalf("len(ranked) = %d, want 3", len(ranked))
	}
	if ranked[0].Value != "compact" || ranked[1].Value != "plan" || ranked[2].Value != "model" {
		t.Fatalf("ranked order = [%s, %s, %s], want [compact, plan, model]",
			ranked[0].Value, ranked[1].Value, ranked[2].Value)
	}
}
