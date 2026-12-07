package snapcompact

import "testing"

func TestResolveCompactionThresholdAndBudgets(t *testing.T) {
	// 1. Default 200k window: reserve = max(30000, 16384) = 30000 -> threshold = 170000
	opts := ThresholdOptions{Enabled: true, Strategy: "context-full"}
	if got := ResolveCompactionThreshold(200000, opts); got != 170000 {
		t.Fatalf("200k default threshold = %d, want 170000", got)
	}
	// 2. 1M extended window without baseWindowTokens clamps to DefaultThresholdCeiling (690000)
	if got := ResolveCompactionThreshold(1000000, opts); got != DefaultThresholdCeiling {
		t.Fatalf("1M default threshold = %d, want %d", got, DefaultThresholdCeiling)
	}
	// 3. Explicit thresholdTokens takes priority over thresholdPercent
	optsTok := ThresholdOptions{Enabled: true, ThresholdTokens: 120000, ThresholdPercent: 50}
	if got := ResolveCompactionThreshold(200000, optsTok); got != 120000 {
		t.Fatalf("explicit thresholdTokens = %d, want 120000", got)
	}
	// 4. thresholdPercent clamped to [1..99]
	optsPct := ThresholdOptions{Enabled: true, ThresholdPercent: 120}
	if got := ResolveCompactionThreshold(200000, optsPct); got != 198000 {
		t.Fatalf("clamped thresholdPercent = %d, want 198000", got)
	}
	// 5. Strategy "off" disables compaction
	if ShouldCompact(199999, 200000, ThresholdOptions{Enabled: true, Strategy: "off"}) {
		t.Fatal("strategy=off must disable ShouldCompact")
	}
	// 6. Speculation lead window clamps to [8192..32000]
	if got := SpeculationLeadTokens(40000); got != 8192 {
		t.Fatalf("SpeculationLeadTokens(40k) = %d, want 8192", got)
	}
	if got := SpeculationLeadTokens(160000); got != 20000 {
		t.Fatalf("SpeculationLeadTokens(160k) = %d, want 20000", got)
	}
	if got := SpeculationLeadTokens(400000); got != 32000 {
		t.Fatalf("SpeculationLeadTokens(400k) = %d, want 32000", got)
	}
	// 7. Summary output budgets
	b := ResolveSummaryOutputBudgets(16384, 0, 0)
	if b.MainSummary != 13107 || b.TurnPrefix != 8192 || b.ShortSummary != 512 || b.Handoff != 16384 {
		t.Fatalf("unexpected default budgets: %+v", b)
	}
	bCustom := ResolveSummaryOutputBudgets(16384, 24000, 20000)
	if bCustom.MainSummary != 20000 {
		t.Fatalf("custom summaryMaxTokens capped by modelMaxTokens = %d, want 20000", bCustom.MainSummary)
	}
}
