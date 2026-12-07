package snapcompact

// Default compaction threshold & budget constants matching omp 19.4.7.
// upstream: packages/agent/src/compaction/compaction.ts:19-126,
//
//	packages/coding-agent/src/session/speculation-lead.ts:2-7,
//	packages/coding-agent/src/session/session-maintenance.ts:21
const (
	DefaultReserveTokens         = 16384
	DefaultThresholdCeiling      = 690000 // sft in compaction.ts
	DefaultKeepRecentTokens      = 20000
	DefaultSummaryMaxTokens      = 16384
	DefaultShortSummaryMaxTokens = 512
	DefaultHandoffMaxTokens      = 16384
	DefaultV2RetainedBudget      = 64000
	SpeculationLeadFraction      = 0.125
	SpeculationLeadMinTokens     = 8192
	SpeculationLeadMaxTokens     = 32000
	HeadroomPauseMaxZeroCount    = 3 // Hrn in session-maintenance.ts
)

// ThresholdOptions configures omp's compaction threshold resolution.
type ThresholdOptions struct {
	Enabled          bool
	Strategy         string // "context-full", "off", etc.
	ThresholdTokens  int    // <= 0 means unset
	ThresholdPercent int    // <= 0 means unset; clamped to [1..99]
	BaseWindowTokens int    // <= 0 means unset (non-extended window clamp)
	ReserveTokens    int    // <= 0 uses DefaultReserveTokens
	HasReserveTokens bool
}

// EffectiveReserveTokens computes omp's effective reserve (`B5` in compaction.ts:85-95).
func EffectiveReserveTokens(window int, opts ThresholdOptions) int {
	if window <= 0 {
		return 0
	}
	res := opts.ReserveTokens
	if !opts.HasReserveTokens || res <= 0 {
		res = DefaultReserveTokens
	}
	fifteenPct := max(1, (window*15)/100)
	cand := max(fifteenPct, res)
	if (!opts.HasReserveTokens && cand >= window-fifteenPct) || cand >= window {
		return fifteenPct
	}
	return cand
}

// DefaultThresholdTokens computes `CP(window, opts)` = `clamp(window - B5(window, opts), 0, window-1)`.
func DefaultThresholdTokens(window int, opts ThresholdOptions) int {
	if window <= 0 {
		return 0
	}
	return max(0, min(window-1, window-EffectiveReserveTokens(window, opts)))
}

// ResolveCompactionThreshold computes omp's compaction threshold (`vs` in compaction.ts:108-126):
//  1. Explicit `ThresholdTokens > 0` takes priority (if >= window, falls back to CP).
//  2. `BaseWindowTokens > 0` clamps window to min(window, BaseWindowTokens).
//  3. `ThresholdPercent > 0` computes floor(window * clamp(pct, 1, 99) / 100).
//  4. Default: `CP(window, opts)`, capped at DefaultThresholdCeiling (690000) unless BaseWindowTokens is set.
func ResolveCompactionThreshold(window int, opts ThresholdOptions) int {
	if window <= 0 {
		return 0
	}
	if opts.ThresholdTokens > 0 {
		if opts.ThresholdTokens >= window {
			return DefaultThresholdTokens(window, opts)
		}
		return min(window-1, max(1, opts.ThresholdTokens))
	}
	hasBase := opts.BaseWindowTokens > 0
	effWindow := window
	if hasBase {
		effWindow = min(effWindow, opts.BaseWindowTokens)
	}
	if opts.ThresholdPercent <= 0 {
		m := DefaultThresholdTokens(effWindow, opts)
		if hasBase {
			return m
		}
		return min(m, DefaultThresholdCeiling)
	}
	pct := min(99, max(1, opts.ThresholdPercent))
	return (effWindow * pct) / 100
}

// ShouldCompact reports whether contextTokens exceeds the resolved compaction threshold.
// upstream: packages/agent/src/compaction/compaction.ts:96-101 (`BC`)
func ShouldCompact(contextTokens, window int, opts ThresholdOptions) bool {
	if !opts.Enabled || opts.Strategy == "off" || window <= 0 {
		return false
	}
	return contextTokens > ResolveCompactionThreshold(window, opts)
}

// SpeculationLeadTokens computes the speculative compaction lead window before threshold:
// `clamp(floor(threshold * 0.125), 8192, 32000)`.
// upstream: packages/coding-agent/src/session/speculation-lead.ts:5-7 (`e9`)
func SpeculationLeadTokens(threshold int) int {
	if threshold <= 0 {
		return SpeculationLeadMinTokens
	}
	lead := int(float64(threshold) * SpeculationLeadFraction)
	return min(SpeculationLeadMaxTokens, max(SpeculationLeadMinTokens, lead))
}

// SummaryOutputBudgets holds omp's summarization output token caps.
// upstream: packages/agent/src/compaction/compaction.ts:19 (`Ct`)
type SummaryOutputBudgets struct {
	MainSummary  int
	TurnPrefix   int
	ShortSummary int
	Handoff      int
}

// ResolveSummaryOutputBudgets computes main/turn-prefix/short/handoff max token budgets.
func ResolveSummaryOutputBudgets(reserveTokens, summaryMaxTokens, modelMaxTokens int) SummaryOutputBudgets {
	if reserveTokens <= 0 {
		reserveTokens = DefaultReserveTokens
	}
	mainMax := min((reserveTokens*8)/10, DefaultSummaryMaxTokens)
	if summaryMaxTokens > 0 {
		mainMax = summaryMaxTokens
		if modelMaxTokens > 0 && mainMax > modelMaxTokens {
			mainMax = modelMaxTokens
		}
	}
	return SummaryOutputBudgets{
		MainSummary:  max(1, mainMax),
		TurnPrefix:   max(1, min((reserveTokens*5)/10, DefaultSummaryMaxTokens)),
		ShortSummary: max(1, min(DefaultShortSummaryMaxTokens, (reserveTokens*2)/10)),
		Handoff:      DefaultHandoffMaxTokens,
	}
}
