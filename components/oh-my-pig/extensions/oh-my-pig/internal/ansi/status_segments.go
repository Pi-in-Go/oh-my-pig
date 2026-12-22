package ansi

import (
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// ═══════════════════════════════════════════════════════════════════════════
// Status line segments, presets, separator styles, priority overflow, and
// top-band / top-border / top-rule-chip chrome.
//
// upstream:
//   packages/coding-agent/src/ui/status/segments.ts
//   packages/coding-agent/src/ui/status/format.ts
//   packages/coding-agent/src/ui/status/status-line.tsx
//   packages/coding-agent/src/ui/styles/status/top.ts
//   packages/coding-agent/src/ui/styles/status/status-line.ts
//   packages/coding-agent/src/ui/styles/status/footer.ts
//   packages/coding-agent/src/modes/view-model/status-line/presets.ts
//   packages/tui/src/term/painters/status.ts
// ═══════════════════════════════════════════════════════════════════════════

// StatusPresetSpec mirrors packages/coding-agent/src/modes/view-model/status-line/presets.ts.
type StatusPresetSpec struct {
	LeftSegments  []string
	RightSegments []string
	Separator     string
	// Segment defaults
	ShowThinkingLevel bool
	PathMaxLength     int
	PathAbbreviate    bool
	PathStripWork     bool
	GitShowBranch     bool
	GitShowStaged     bool
	GitShowUnstaged   bool
	GitShowUntracked  bool
	TimeFormat        string // "24h" | "12h"
	TimeShowSeconds   bool
}

var statusPresets = map[string]StatusPresetSpec{
	"default": {
		LeftSegments:      []string{"pi", "vim", "model", "mode", "collab", "stream", "path", "git", "pr", "context_pct", "cost"},
		RightSegments:     []string{"session_name"},
		Separator:         "powerline-thin",
		ShowThinkingLevel: true,
		PathMaxLength:     40,
		PathAbbreviate:    true,
		PathStripWork:     true,
		GitShowBranch:     true,
		GitShowStaged:     true,
		GitShowUnstaged:   true,
		GitShowUntracked:  true,
		TimeFormat:        "24h",
	},
	"minimal": {
		LeftSegments:      []string{"vim", "path", "git"},
		RightSegments:     []string{"session_name", "mode", "context_pct"},
		Separator:         "slash",
		ShowThinkingLevel: true,
		PathMaxLength:     30,
		PathAbbreviate:    true,
		PathStripWork:     true,
		GitShowBranch:     true,
		GitShowStaged:     false,
		GitShowUnstaged:   false,
		GitShowUntracked:  false,
		TimeFormat:        "24h",
	},
	"compact": {
		LeftSegments:      []string{"vim", "model", "mode", "git", "pr"},
		RightSegments:     []string{"session_name", "cost", "context_pct"},
		Separator:         "powerline-thin",
		ShowThinkingLevel: false,
		PathMaxLength:     40,
		PathAbbreviate:    true,
		PathStripWork:     true,
		GitShowBranch:     true,
		GitShowStaged:     true,
		GitShowUnstaged:   true,
		GitShowUntracked:  false,
		TimeFormat:        "24h",
	},
	"full": {
		LeftSegments: []string{"pi", "vim", "hostname", "model", "mode", "path", "git", "pr", "subagents"},
		RightSegments: []string{
			"session_name", "cache_hit", "token_in", "token_out", "token_rate",
			"cache_read", "cache", "usage", "cost", "context_pct", "time_spent", "time",
		},
		Separator:         "powerline",
		ShowThinkingLevel: true,
		PathMaxLength:     50,
		PathAbbreviate:    true,
		PathStripWork:     true,
		GitShowBranch:     true,
		GitShowStaged:     true,
		GitShowUnstaged:   true,
		GitShowUntracked:  true,
		TimeFormat:        "24h",
		TimeShowSeconds:   false,
	},
	"nerd": {
		LeftSegments: []string{"pi", "vim", "hostname", "model", "mode", "path", "git", "pr", "session", "subagents"},
		RightSegments: []string{
			"session_name", "token_in", "token_out", "cache_read", "cache_write",
			"token_rate", "cache", "usage", "cost", "context_pct", "context_total",
			"time_spent", "time",
		},
		Separator:         "powerline",
		ShowThinkingLevel: true,
		PathMaxLength:     60,
		PathAbbreviate:    true,
		PathStripWork:     true,
		GitShowBranch:     true,
		GitShowStaged:     true,
		GitShowUnstaged:   true,
		GitShowUntracked:  true,
		TimeFormat:        "24h",
		TimeShowSeconds:   true,
	},
	"ascii": {
		LeftSegments:      []string{"vim", "model", "mode", "path", "git", "pr"},
		RightSegments:     []string{"session_name", "token_total", "cost", "context_pct"},
		Separator:         "ascii",
		ShowThinkingLevel: true,
		PathMaxLength:     40,
		PathAbbreviate:    true,
		PathStripWork:     true,
		GitShowBranch:     true,
		GitShowStaged:     true,
		GitShowUnstaged:   true,
		GitShowUntracked:  true,
		TimeFormat:        "24h",
	},
}

// resolveStatusPreset merges preset defaults with custom overrides on d.
func resolveStatusPreset(d StatusLineData) StatusPresetSpec {
	name := strings.ToLower(strings.TrimSpace(d.Preset))
	if name == "" {
		name = "default"
	}
	spec, ok := statusPresets[name]
	if !ok {
		spec = statusPresets["default"]
	}
	if name == "custom" {
		if len(d.LeftSegments) > 0 {
			spec.LeftSegments = d.LeftSegments
		}
		if len(d.RightSegments) > 0 {
			spec.RightSegments = d.RightSegments
		}
	}
	if sep := strings.TrimSpace(d.Separator); sep != "" {
		spec.Separator = sep
	}
	if d.ModelShowThinking != nil {
		spec.ShowThinkingLevel = *d.ModelShowThinking
	}
	if d.PathMaxLength > 0 {
		spec.PathMaxLength = d.PathMaxLength
	}
	if d.PathAbbreviate != nil {
		spec.PathAbbreviate = *d.PathAbbreviate
	}
	if d.PathStripWork != nil {
		spec.PathStripWork = *d.PathStripWork
	}
	if d.GitShowBranch != nil {
		spec.GitShowBranch = *d.GitShowBranch
	}
	if d.GitShowStaged != nil {
		spec.GitShowStaged = *d.GitShowStaged
	}
	if d.GitShowUnstaged != nil {
		spec.GitShowUnstaged = *d.GitShowUnstaged
	}
	if d.GitShowUntracked != nil {
		spec.GitShowUntracked = *d.GitShowUntracked
	}
	if d.TimeFormat != "" {
		spec.TimeFormat = d.TimeFormat
	}
	if d.TimeShowSeconds != nil {
		spec.TimeShowSeconds = *d.TimeShowSeconds
	}
	return spec
}

// statusSepPair holds left/right separator glyphs and optional powerline end caps.
type statusSepPair struct {
	left     string
	right    string
	hasCaps  bool
	capLeft  string // right-pointing glyph placed on left edge of right group (`sep.powerlineRight` / ◀)
	capRight string // right-pointing glyph placed on right edge of left group (`sep.powerlineLeft` / ▶)
}

// resolveTopBandSeparators mirrors packages/coding-agent/src/ui/styles/status/top.ts `rt`.
func resolveTopBandSeparators(sep string, syms symbolSet) statusSepPair {
	caps := statusSepPair{
		hasCaps:  true,
		capLeft:  syms.sepPowerlineRight,
		capRight: syms.sepPowerlineLeft,
	}
	switch strings.ToLower(strings.TrimSpace(sep)) {
	case "powerline":
		caps.left = syms.sepPowerlineLeft
		caps.right = syms.sepPowerlineRight
		return caps
	case "slash":
		s := strings.TrimSpace(syms.sepSlash)
		return statusSepPair{left: s, right: s}
	case "pipe":
		s := strings.TrimSpace(syms.sepPipe)
		return statusSepPair{left: s, right: s}
	case "block":
		return statusSepPair{left: syms.sepBlock, right: syms.sepBlock}
	case "none":
		return statusSepPair{left: syms.sepSpace, right: syms.sepSpace}
	case "ascii":
		return statusSepPair{left: syms.sepAsciiLeft, right: syms.sepAsciiRight}
	default: // "powerline-thin"
		caps.left = syms.sepPowerlineThinL
		caps.right = syms.sepPowerlineThinR
		return caps
	}
}

// resolvePlainSeparators mirrors packages/coding-agent/src/ui/styles/status/status-line.ts `F`.
func resolvePlainSeparators(sep string, syms symbolSet) (left, right string) {
	switch strings.ToLower(strings.TrimSpace(sep)) {
	case "slash":
		s := strings.TrimSpace(syms.sepSlash)
		return s, s
	case "pipe":
		s := strings.TrimSpace(syms.sepPipe)
		return s, s
	case "block":
		s := strings.TrimSpace(syms.sepBlock)
		return s, s
	case "none":
		return "", ""
	case "ascii":
		return strings.TrimSpace(syms.sepAsciiLeft), strings.TrimSpace(syms.sepAsciiRight)
	case "powerline":
		return syms.sepPowerlineLeft, syms.sepPowerlineRight
	case "powerline-thin":
		return syms.sepPowerlineThinL, syms.sepPowerlineThinR
	default:
		s := strings.TrimSpace(syms.sepDot)
		if s == "" {
			s = "·"
		}
		return s, s
	}
}

// osc8Link wraps text in an OSC 8 terminal hyperlink when href is non-empty
// and hyperlinks are enabled.
func osc8Link(text, href string, enabled bool) string {
	if !enabled || href == "" || text == "" {
		return text
	}
	return "\x1b]8;;" + href + "\x07" + text + "\x1b]8;;\x07"
}

// filePathToURI converts an absolute filesystem path to a file:// URI.
func filePathToURI(p string) string {
	if p == "" {
		return ""
	}
	abs := p
	if !filepath.IsAbs(abs) {
		if a, err := filepath.Abs(abs); err == nil {
			abs = a
		}
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	return u.String()
}

// renderedSegment is a single painted status-line segment with layout priority.
type renderedSegment struct {
	key      string
	side     string // "left" | "right"
	priority float64
	index    int
	minWidth int // 0 = non-shrinkable; >0 = min visible width (8ch for path/session_name)
	text     string
	width    int
	rerender func(maxW int) string // optional shrink callback for start-truncated segments
}

// statusSegmentLowerPriority mirrors packages/tui/src/term/painters/status.ts `F(a, b)`:
// returns true if a should be dropped/shrunk before b.
func statusSegmentLowerPriority(a, b renderedSegment) bool {
	if a.priority != b.priority {
		return a.priority < b.priority
	}
	if a.side != b.side {
		return a.side == "right"
	}
	if a.side == "left" {
		return a.index > b.index
	}
	return a.index < b.index
}

// layoutStatusSegments ports packages/tui/src/term/painters/status.ts `Cut`:
// drops or shrinks lowest-priority segments until left + right + minGap <= width.
func layoutStatusSegments(
	segs []renderedSegment,
	width int,
	sepWidth int,
	groups string, // "both" | "left" | "right"
	extraLeft, extraRight int,
	minGapFn func(totalSegs, leftW, rightW int) int,
) (left, right []renderedSegment, leftW, rightW int) {
	for _, s := range segs {
		if s.text == "" {
			continue
		}
		if groups != "both" && s.side != groups {
			continue
		}
		s.width = tui.VisibleWidth(s.text)
		if s.side == "right" {
			s.index = len(right)
			right = append(right, s)
		} else {
			s.index = len(left)
			left = append(left, s)
		}
	}
	groupW := func(list []renderedSegment, extra int) int {
		if len(list) == 0 {
			return 0
		}
		total := 2 + (len(list)-1)*(sepWidth+2) + extra
		for _, s := range list {
			total += s.width
		}
		return total
	}
	calcLeftW := func() int { return groupW(left, extraLeft) }
	calcRightW := func() int { return groupW(right, extraRight) }
	totalW := func() int {
		lw, rw := calcLeftW(), calcRightW()
		gap := 0
		if minGapFn != nil {
			gap = minGapFn(len(left)+len(right), lw, rw)
		} else if len(left) > 0 && len(right) > 0 {
			gap = 1
		}
		return lw + rw + gap
	}

	for width > 0 && totalW() > width {
		// Pick overall lowest-priority candidate across both sides.
		bestSide := ""
		bestIdx := -1
		var best renderedSegment
		for i, s := range left {
			if bestIdx < 0 || statusSegmentLowerPriority(s, best) {
				best = s
				bestSide = "left"
				bestIdx = i
			}
		}
		for i, s := range right {
			if bestIdx < 0 || statusSegmentLowerPriority(s, best) {
				best = s
				bestSide = "right"
				bestIdx = i
			}
		}
		if bestIdx < 0 {
			break
		}
		// On best's side, try shrinking any shrinkable segment (minWidth > 0) before dropping.
		sideSlice := &left
		if bestSide == "right" {
			sideSlice = &right
		}
		shrinkIdx := -1
		for i, s := range *sideSlice {
			if s.minWidth <= 0 || s.width <= s.minWidth || s.rerender == nil {
				continue
			}
			if shrinkIdx < 0 || statusSegmentLowerPriority(s, (*sideSlice)[shrinkIdx]) {
				shrinkIdx = i
			}
		}
		if shrinkIdx >= 0 {
			cand := &(*sideSlice)[shrinkIdx]
			overflow := totalW() - width
			targetW := cand.width - min(cand.width-cand.minWidth, overflow)
			shrunk := cand.rerender(targetW)
			newW := tui.VisibleWidth(shrunk)
			if newW >= cand.width {
				cand.minWidth = 0
			} else {
				cand.text = shrunk
				cand.width = newW
			}
			continue
		}
		// Drop bestIdx from its side.
		sl := *sideSlice
		*sideSlice = append(sl[:bestIdx], sl[bestIdx+1:]...)
	}
	return left, right, calcLeftW(), calcRightW()
}

// formatStatusSegment renders any of omp's 29 status-line segments by id.
// Returns (styledText, shrinkFn) where shrinkFn is non-nil for start-truncated
// segments (`path`, `session_name`).
// upstream: packages/coding-agent/src/ui/status/segments.ts:542-686
func (p palette) formatStatusSegment(id string, d StatusLineData, spec StatusPresetSpec, syms symbolSet) (string, func(int) string) {
	sessAccent := func(fallback string) string {
		if d.DisableSessionAccent {
			return p.fg(fallback, "")
		}
		return ""
	}
	_ = sessAccent
	fgAccent := func(fallback, text string) string {
		if d.DisableSessionAccent {
			return p.fg(fallback, text)
		}
		return p.sessionAccentFg(d.SessionName, fallback, text)
	}
	tokOr := func(primary, fallback string) string {
		if p.fgAnsi(primary) != "" {
			return primary
		}
		return fallback
	}
	now := d.Now
	if now.IsZero() {
		now = time.Now()
	}

	switch id {
	case "pi":
		if d.FocusedAgentID != "" {
			return p.fg("warning", syms.iconGhost+" "+sanitizeDisplayText(d.FocusedAgentID)), nil
		}
		if d.Draft != nil {
			return p.formatDraftMode(*d.Draft, syms), nil
		}
		profileSuffix := func(s string) string {
			prof := flattenLine(d.Profile)
			if prof == "" {
				return s
			}
			if s == "" {
				return prof
			}
			return s + "-" + prof
		}
		if d.Working {
			glyph := d.SpinnerGlyph
			if d.AwaitingAnswer {
				glyph = syms.cmdQuestion
				if glyph == "" {
					glyph = "?"
				}
			} else if glyph == "" {
				glyph = syms.activityFrames[0]
			}
			var elapsed time.Duration
			if !d.WorkingStartedAt.IsZero() {
				elapsed = now.Sub(d.WorkingStartedAt)
			}
			return fgAccent("accent", profileSuffix(glyph)+" "+formatBrandTimer(elapsed)), nil
		}
		return p.fg("dim", profileSuffix(syms.iconOmp)), nil

	case "status":
		var clean []string
		for _, h := range d.HookStatuses {
			if t := flattenLine(h); t != "" {
				clean = append(clean, t)
			}
		}
		if len(clean) == 0 {
			return "", nil
		}
		sep := p.fg("dim", syms.sepDot)
		styled := make([]string, len(clean))
		for i, h := range clean {
			styled[i] = fgAccent("accent", h)
		}
		return strings.Join(styled, sep), nil

	case "model":
		modelID := sanitizeDisplayText(d.ModelID)
		modelName := sanitizeDisplayText(d.ModelName)
		if modelID == "" {
			modelID = modelName
		}
		if modelID == "" {
			modelID = "no-model"
		}
		if modelName == "" {
			modelName = modelID
		}
		shortName := strings.TrimPrefix(modelName, "Claude ")
		shown := shortName
		switch strings.ToLower(d.ModelDisplay) {
		case "id":
			shown = modelID
		case "full":
			if shortName != modelID {
				shown = fmt.Sprintf("%s (%s)", modelID, shortName)
			} else {
				shown = modelID
			}
		}
		if d.ModelShowProvider && d.ModelProvider != "" {
			shown = sanitizeDisplayText(d.ModelProvider) + "/" + shown
		}
		if d.ModelMaxLength > 0 {
			shown = truncateWidth(shown, d.ModelMaxLength)
		}

		thinkingDisplay := ""
		if spec.ShowThinkingLevel && d.ModelReasoning {
			if d.AutoThinking {
				resolved := d.AutoResolvedLevel
				if resolved == "" {
					resolved = "auto"
				}
				thinkingDisplay = syms.thinkingAutoPending + " " + resolved
			} else if d.ThinkingLevel != "" {
				thinkingDisplay = formatThinkingDisplayFor(syms, d.ThinkingLevel)
			}
		}
		compactThinking := true
		if d.CompactThinkingLevel != nil {
			compactThinking = *d.CompactThinkingLevel
		}
		compact := compactThinking && thinkingDisplay != ""
		modelIcon := syms.iconModel
		if compact {
			if d.AutoThinking && d.AutoResolvedLevel != "" {
				modelIcon = syms.thinkingAutoPending + leadingGlyph(formatThinkingDisplayFor(syms, d.AutoResolvedLevel))
			} else {
				modelIcon = leadingGlyph(thinkingDisplay)
			}
		}
		modelTok := tokOr("statusLineModel", "accent")
		var sb strings.Builder
		sb.WriteString(fgAccent(modelTok, modelIcon+" "+shown))
		if d.AdvisorStatus != "" {
			advColor := "dim"
			switch d.AdvisorStatus {
			case "error":
				advColor = "error"
			case "quota_exhausted":
				advColor = "warning"
			case "running":
				advColor = "success"
			}
			advIcon := syms.iconAdvisor
			if d.AdvisorYielded && syms.iconAdvisorClosed != "" {
				advIcon = syms.iconAdvisorClosed
			}
			sb.WriteString(p.fg(advColor, " "+advIcon))
		}
		if d.FastTier != "" {
			fastIcon := syms.iconFast
			if d.FastTier == "ultrafast" && syms.cmdRocket != "" {
				fastIcon = syms.cmdRocket
			}
			sb.WriteString(fgAccent(modelTok, " "+fastIcon))
		}
		if !compact && thinkingDisplay != "" {
			sb.WriteString(fgAccent(modelTok, syms.sepDot+thinkingDisplay))
		}
		if d.SlowModeLabel != "" {
			sb.WriteString(p.fg("warning", syms.sepDot+sanitizeDisplayText(d.SlowModeLabel)))
		}
		return sb.String(), nil

	case "mode":
		if text, col := formatModeSegmentFull(syms, d, now); text != "" {
			if col == "accent" {
				return fgAccent("accent", text), nil
			}
			return p.fg(col, text), nil
		}
		return "", nil

	case "path":
		if d.Cwd == "" && d.WorktreeProject == "" {
			return "", nil
		}
		maxLen := spec.PathMaxLength
		if maxLen <= 0 {
			maxLen = 40
		}
		tok := tokOr("statusLinePath", "muted")
		href := filePathToURI(d.Cwd)
		renderPath := func(limit int) string {
			if spec.PathStripWork && d.WorktreeProject != "" {
				label := d.WorktreeProject
				if d.WorktreeName != "" && d.WorktreeName != d.GitBranch {
					label = d.WorktreeProject + "/" + d.WorktreeName
				}
				clamped := clampLeftPath(sanitizeDisplayText(label), limit)
				icon := p.fg(tok, syms.iconWorktree+" ")
				body := osc8Link(p.fg(tok, clamped), href, d.Hyperlinks)
				return icon + body
			}
			scratch, displayPath := false, d.Cwd
			if spec.PathStripWork {
				scratch, displayPath = getProjectDirDisplay(d.Cwd)
			}
			if spec.PathAbbreviate {
				displayPath = shortenPath(displayPath)
			}
			pwd := clampLeftPath(sanitizeDisplayText(displayPath), limit)
			iconGlyph := syms.iconFolder
			if scratch && spec.PathStripWork {
				iconGlyph = syms.iconScratchFolder
			}
			repoSuffix := ""
			if d.ActiveRepoRoot != "" {
				repoSuffix = " ↳ " + sanitizeDisplayText(d.ActiveRepoRoot)
			}
			if d.Hyperlinks && href != "" {
				return p.fg(tok, iconGlyph+" ") + osc8Link(p.fg(tok, pwd), href, true) + p.fg(tok, repoSuffix)
			}
			return p.fg(tok, iconGlyph+" "+pwd+repoSuffix)
		}
		text := renderPath(maxLen)
		shrink := func(targetW int) string {
			// Reserve space for icon + space (~3 cols)
			iconW := tui.VisibleWidth(syms.iconFolder) + 1
			return renderPath(max(4, targetW-iconW))
		}
		return text, shrink

	case "git":
		br := flattenLine(d.GitBranch)
		hasCounts := d.GitStaged > 0 || d.GitUnstaged > 0 || d.GitUntracked > 0
		if br == "" && !hasCounts {
			return "", nil
		}
		dirty := hasCounts
		gitTok := tokOr("statusLineGitClean", "success")
		if dirty {
			gitTok = tokOr("statusLineGitDirty", "warning")
		}
		var countParts []string
		if spec.GitShowUnstaged && d.GitUnstaged > 0 {
			countParts = append(countParts, p.fg(tokOr("statusLineDirty", "warning"), fmt.Sprintf("*%d", d.GitUnstaged)))
		}
		if spec.GitShowStaged && d.GitStaged > 0 {
			countParts = append(countParts, p.fg(tokOr("statusLineStaged", "success"), fmt.Sprintf("+%d", d.GitStaged)))
		}
		if spec.GitShowUntracked && d.GitUntracked > 0 {
			countParts = append(countParts, p.fg(tokOr("statusLineUntracked", "muted"), fmt.Sprintf("?%d", d.GitUntracked)))
		}
		showBranch := spec.GitShowBranch && br != ""
		if !showBranch && len(countParts) == 0 {
			return "", nil
		}
		var sb strings.Builder
		if showBranch {
			sb.WriteString(p.fg(gitTok, syms.iconBranch+" "+br))
		} else {
			sb.WriteString(p.fg(gitTok, syms.iconGit))
		}
		for i, cp := range countParts {
			if i > 0 || showBranch {
				sb.WriteByte(' ')
			} else if !showBranch {
				sb.WriteByte(' ')
			}
			sb.WriteString(cp)
		}
		return sb.String(), nil

	case "pr":
		if d.PRNumber <= 0 {
			return "", nil
		}
		txt := fgAccent("accent", fmt.Sprintf("%s #%d", syms.iconPR, d.PRNumber))
		return osc8Link(txt, d.PRURL, d.Hyperlinks), nil

	case "subagents":
		if d.Subagents <= 0 {
			return "", nil
		}
		tok := tokOr("statusLineSubagents", "accent")
		return p.fg(tok, syms.iconAgents+" "+formatNumber(d.Subagents)), nil

	case "token_in":
		if d.TokensIn <= 0 {
			return "", nil
		}
		tok := tokOr("statusLineSpend", "muted")
		return p.fg(tok, syms.iconInput+" "+formatNumber(d.TokensIn)), nil

	case "token_out":
		if d.TokensOut <= 0 {
			return "", nil
		}
		tok := tokOr("statusLineOutput", "muted")
		return p.fg(tok, syms.iconOutput+" "+formatNumber(d.TokensOut)), nil

	case "token_total":
		total := d.TokensIn + d.TokensOut + d.TokensCacheWrite + d.TokensOrchIn + d.TokensOrchOut
		if total <= 0 {
			return "", nil
		}
		tok := tokOr("statusLineSpend", "muted")
		return p.fg(tok, syms.iconTokens+" "+formatNumber(total)), nil

	case "token_rate":
		if d.TokensPerSecond <= 0 {
			return "", nil
		}
		tok := tokOr("statusLineOutput", "muted")
		return p.fg(tok, fmt.Sprintf("%s %.1f tok/s", syms.iconThroughput, d.TokensPerSecond)), nil

	case "cost":
		costStr := formatStatusCost(d, syms)
		if costStr == "" {
			return "", nil
		}
		tok := tokOr("statusLineCost", "muted")
		return p.fg(tok, costStr), nil

	case "context_pct":
		if d.ContextWindow <= 0 && d.ContextPercent == nil {
			return "", nil
		}
		pctVal := 0.0
		if d.ContextPercent != nil {
			pctVal = *d.ContextPercent
		}
		ctxColor := contextUsageColor(pctVal, d.ContextWindow)
		ctxText := formatContextUsage(d.ContextPercent, d.ContextWindow, d.ContextTokens)
		out := syms.iconContext + " " + p.fg(ctxColor, ctxText)
		if !d.AutoCompactDisabled && d.ShowAutoCompactIcon {
			autoCol := ctxColor
			if d.SpeculationState != "" && d.SpeculationState != "idle" {
				out += " " + fgAccent("accent", syms.iconAuto)
			} else {
				out += " " + p.fg(autoCol, syms.iconAuto)
			}
		}
		return out, nil

	case "context_total":
		if d.ContextWindow <= 0 {
			return "", nil
		}
		tok := tokOr("statusLineContext", "muted")
		out := p.fg(tok, syms.iconContext+" "+formatNumber(d.ContextWindow))
		if d.Compactions > 0 {
			out += p.fg("dim", fmt.Sprintf(" ×%d", d.Compactions))
		}
		return out, nil

	case "time_spent":
		if d.ActiveMs < 1000 {
			return "", nil
		}
		return syms.iconTime + " " + formatDurationMs(d.ActiveMs), nil

	case "time":
		return syms.iconTime + " " + formatWallClock(now, spec.TimeFormat, spec.TimeShowSeconds), nil

	case "session":
		sid := d.SessionID
		if len(sid) > 13 {
			sid = sid[:13]
		}
		if sid == "" {
			sid = "new"
		}
		return syms.iconSession + " " + sid, nil

	case "hostname":
		host := d.Hostname
		if host == "" {
			host, _ = os.Hostname()
		}
		if host == "" {
			return "", nil
		}
		if !d.DisableSessionAccent && d.SessionName != "" {
			return fgAccent("accent", syms.iconHost+" "+host), nil
		}
		return syms.iconHost + " " + host, nil

	case "cache_read":
		if d.TokensCacheRead <= 0 {
			return "", nil
		}
		tok := tokOr("statusLineSpend", "muted")
		return p.fg(tok, syms.iconCache+" "+formatNumber(d.TokensCacheRead)), nil

	case "cache_write":
		if d.TokensCacheWrite <= 0 {
			return "", nil
		}
		tok := tokOr("statusLineOutput", "muted")
		return p.fg(tok, syms.iconCache+" "+formatNumber(d.TokensCacheWrite)), nil

	case "cache_hit":
		if d.TokensCacheRead <= 0 {
			return "", nil
		}
		denom := d.TokensCacheRead + d.TokensCacheWrite + d.TokensIn
		if denom <= 0 {
			return "", nil
		}
		ratio := float64(d.TokensCacheRead) / float64(denom) * 100.0
		tok := tokOr("statusLineSpend", "muted")
		return syms.iconCache + " " + p.fg(tok, fmt.Sprintf("%.2f%%", ratio)), nil

	case "cache":
		if d.PromptCacheState == "" {
			return "", nil
		}
		if d.PromptCacheState == "warm" {
			return p.fg("dim", syms.iconCacheWarm), nil
		}
		return p.fg("warning", syms.iconCacheCold), nil

	case "session_name":
		sn := flattenLine(d.SessionName)
		if sn == "" {
			return "", nil
		}
		renderSN := func(limit int) string {
			shown := sn
			if limit > 0 {
				shown = truncateWidth(sn, limit)
			}
			prefix := ""
			if d.SessionPinned {
				prefix = p.fg("accent", syms.iconPin) + " "
			}
			return prefix + fgAccent("accent", shown)
		}
		return renderSN(0), func(targetW int) string {
			pinW := 0
			if d.SessionPinned {
				pinW = tui.VisibleWidth(syms.iconPin) + 1
			}
			return renderSN(max(4, targetW-pinW))
		}

	case "usage":
		return p.formatUsageQuotaSegment(d, syms, fgAccent), nil

	case "collab":
		if d.CollabParticipants <= 0 {
			return "", nil
		}
		roleSuffix := ""
		if d.CollabRole != "" && d.CollabRole != "host" {
			roleSuffix = " guest"
		}
		return fgAccent("accent", fmt.Sprintf("⇄ collab%s:%d", roleSuffix, d.CollabParticipants)), nil

	case "stream":
		var parts []string
		if d.StreamLive && d.StreamViewers > 0 {
			parts = append(parts, fmt.Sprintf("● LIVE %d", d.StreamViewers))
		}
		if d.Recording {
			parts = append(parts, "● REC")
		}
		if len(parts) == 0 {
			return "", nil
		}
		return p.fg("thinkingHigh", strings.Join(parts, " ")), nil
	case "vim":
		return p.formatVimSegment(d, syms), nil

	case "tree":
		return p.formatTreeSegment(d, syms), nil
	}
	return "", nil
}

// formatStatusCost ports packages/coding-agent/src/ui/status/format.ts `_tn`.
func formatStatusCost(d StatusLineData, syms symbolSet) string {
	own := d.EstimatedCost
	sub := d.SubagentCost
	adv := d.AdvisorCost
	prem := d.PremiumRequests
	aiu := d.AIUCredits
	if own == 0 && sub == 0 && adv == 0 && !d.UsingSub && prem == 0 && aiu == 0 && d.PricingPeriod == "" && d.ForkBaselineCost == 0 && d.ForkBaselineAIU == 0 {
		return ""
	}
	subUnit := "S"
	if syms.preset == "nerd" && syms.iconSubscription != "" {
		subUnit = syms.iconSubscription + " "
	}
	unit := "$"
	if d.UsingSub {
		unit = subUnit
	}
	var parts []string
	var mainWasSub *bool
	if own > 0 || d.PricingPeriod != "" || sub > 0 || d.ForkBaselineCost > 0 || d.ForkBaselineAIU > 0 {
		parts = append(parts, fmt.Sprintf("%s%.2f", unit, own))
		v := d.UsingSub
		mainWasSub = &v
	} else if d.UsingSub {
		subLabel := syms.iconSubscription
		if subLabel == "" {
			subLabel = "(sub)"
		}
		parts = append(parts, subLabel)
		v := true
		mainWasSub = &v
	}
	if sub > 0 {
		parts = append(parts, fmt.Sprintf("(+%.2f)", sub))
	}
	if d.PricingPeriod == "peak" {
		parts = append(parts, "↑")
	} else if d.PricingPeriod == "off-peak" {
		parts = append(parts, "↓")
	}
	if prem > 0 {
		parts = append(parts, fmt.Sprintf("★ %s", formatCompactFloat(prem)))
	}
	if aiu > 0 {
		parts = append(parts, fmt.Sprintf("%.2f cr", aiu))
	}
	if d.ForkBaselineCost > 0 || d.ForkBaselineAIU > 0 {
		var fp []string
		if d.ForkBaselineCost > 0 {
			fp = append(fp, fmt.Sprintf("%s%.2f", unit, d.ForkBaselineCost))
		}
		if d.ForkBaselineAIU > 0 {
			fp = append(fp, fmt.Sprintf("%.2f cr", d.ForkBaselineAIU))
		}
		if len(fp) > 0 {
			parts = append(parts, "["+strings.Join(fp, " ")+"]")
		}
	}
	if adv > 0 {
		advPrefix := ""
		if mainWasSub == nil || *mainWasSub != d.AdvisorSub {
			if d.AdvisorSub {
				advPrefix = subUnit
			} else {
				advPrefix = "$"
			}
		}
		advAmt := fmt.Sprintf("%s%.2f", advPrefix, adv)
		advIcon := syms.iconAdvisor
		if advIcon == "" {
			advIcon = "(adv)"
		}
		var advStr string
		if advIcon == "(adv)" {
			advStr = advAmt + " " + advIcon
		} else {
			advStr = advIcon + " " + advAmt
		}
		if len(parts) > 0 {
			parts = append(parts, "+ "+advStr)
		} else {
			parts = append(parts, advStr)
		}
	}
	return strings.Join(parts, " ")
}

func formatCompactFloat(v float64) string {
	if v == math.Trunc(v) {
		return formatNumber(int(v))
	}
	return fmt.Sprintf("%.1f", v)
}

func formatWallClock(t time.Time, format string, showSeconds bool) string {
	h := t.Hour()
	suffix := ""
	if format == "12h" {
		if h >= 12 {
			suffix = "pm"
		} else {
			suffix = "am"
		}
		h = h % 12
		if h == 0 {
			h = 12
		}
	}
	out := fmt.Sprintf("%d:%02d", h, t.Minute())
	if showSeconds {
		out += fmt.Sprintf(":%02d", t.Second())
	}
	return out + suffix
}

func formatDurationMs(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	sec := ms / 1000
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	min := sec / 60
	remSec := sec % 60
	if min < 60 {
		if remSec > 0 {
			return fmt.Sprintf("%dm%ds", min, remSec)
		}
		return fmt.Sprintf("%dm", min)
	}
	hr := min / 60
	remMin := min % 60
	if remMin > 0 {
		return fmt.Sprintf("%dh%dm", hr, remMin)
	}
	return fmt.Sprintf("%dh", hr)
}

func formatQuotaReset(val int, unit string) string {
	if unit == "m" {
		if val < 60 {
			return fmt.Sprintf("%dm", val)
		}
		rem := val % 60
		if rem > 0 {
			return fmt.Sprintf("%dh %dm", val/60, rem)
		}
		return fmt.Sprintf("%dh", val/60)
	}
	if val < 24 {
		return fmt.Sprintf("%dh", val)
	}
	rem := val % 24
	if rem > 0 {
		return fmt.Sprintf("%dd %dh", val/24, rem)
	}
	return fmt.Sprintf("%dd", val/24)
}

func quotaPctTone(pct float64) string {
	if pct >= 80 {
		return "error"
	}
	if pct >= 50 {
		return "warning"
	}
	return "muted"
}

func (p palette) formatUsageQuotaSegment(d StatusLineData, syms symbolSet, fgAccent func(string, string) string) string {
	q := d.Quota
	if q == nil {
		return ""
	}
	if q.FiveHour == nil && q.Daily == nil && q.SevenDay == nil && q.Monthly == nil && q.LimitedAccounts == nil && q.ResetCredits == nil {
		return ""
	}
	var chunks []string
	if tier := flattenLine(q.Tier); tier != "" {
		if len([]rune(tier)) > 40 {
			tier = truncateWidth(tier, 40)
		}
		chunks = append(chunks, fgAccent("accent", tier))
	}
	addWin := func(label string, w *StatusQuotaWindow, unit string, floor bool) {
		if w == nil {
			return
		}
		var n int
		if floor {
			n = int(math.Floor(w.Percent))
		} else {
			n = int(math.Round(w.Percent))
		}
		s := label + " " + p.fg(quotaPctTone(w.Percent), fmt.Sprintf("%d%%", n))
		if w.Reset != nil {
			s += p.fg("muted", " ("+formatQuotaReset(*w.Reset, unit)+")")
		}
		chunks = append(chunks, s)
	}
	addWin("5h", q.FiveHour, "m", false)
	addWin("1d", q.Daily, "m", false)
	addWin("7d", q.SevenDay, "h", false)
	addWin("mo", q.Monthly, "h", true)
	if q.LimitedAccounts != nil {
		la := q.LimitedAccounts
		tone := "warning"
		if la.Count >= la.Total {
			tone = "error"
		}
		s := "limited " + p.fg(tone, fmt.Sprintf("%d/%d", la.Count, la.Total))
		if la.ResetMinutes != nil {
			s += p.fg("muted", " ("+formatQuotaReset(*la.ResetMinutes, "m")+")")
		}
		chunks = append(chunks, s)
	}
	if q.ResetCredits != nil {
		rc := q.ResetCredits
		txt := fmt.Sprintf("✦ %d", rc.BankedCount)
		if rc.RedeemableCount != rc.BankedCount {
			txt += fmt.Sprintf(" (%d usable)", rc.RedeemableCount)
		}
		if rc.ExpiryHours != nil {
			expPrefix := ""
			if rc.ExpiringCount > 0 {
				expPrefix = fmt.Sprintf("▲ %d ", rc.ExpiringCount)
			}
			txt += " " + expPrefix + "exp " + formatQuotaReset(*rc.ExpiryHours, "h")
		} else if rc.Expired {
			txt += " expired"
		}
		if rc.RedeemableCount == 0 && rc.UnavailableReason != "" {
			txt += " " + flattenLine(rc.UnavailableReason)
		}
		tone := "warning"
		if rc.ExpiringTier == "imminent" {
			tone = "error"
		} else if rc.ExpiringCount > 0 {
			tone = "warning"
		} else if rc.RedeemableCount > 0 {
			tone = "success"
		}
		chunks = append(chunks, p.fg(tone, txt))
	}
	if len(chunks) == 0 {
		return ""
	}
	return syms.iconTime + " " + strings.Join(chunks, syms.sepDot)
}

func (p palette) formatVimSegment(d StatusLineData, syms symbolSet) string {
	v := d.Vim
	if v == nil {
		return ""
	}
	if v.Display == "none" {
		if v.Pending != "" {
			return p.fg("muted", v.Pending)
		}
		return ""
	}
	label := "NORMAL"
	icon := syms.iconVimNormal
	tone := "accent"
	switch v.Mode {
	case "insert":
		label, icon, tone = "INSERT", syms.iconVimInsert, "success"
	case "normal":
		label, icon, tone = "NORMAL", syms.iconVimNormal, "accent"
	case "visual":
		label, icon, tone = "VISUAL", syms.iconVimVisual, "warning"
	case "visual-line":
		label, icon, tone = "V-LINE", syms.iconVimVisualLine, "warning"
	case "replace":
		label, icon, tone = "REPLACE", syms.iconVimReplace, "accent"
	}
	sel := ""
	if v.SelectedLines > 1 {
		sel = fmt.Sprintf("%dL", v.SelectedLines)
	}
	var out string
	if v.Display == "icon" {
		out = p.fg(tone, icon)
		if sel != "" {
			out += p.fg(tone, " "+sel)
		}
	} else {
		if sel != "" {
			label += " " + sel
		}
		out = p.fg(tone, label)
	}
	if v.Pending != "" {
		out += p.fg("muted", " "+v.Pending)
	}
	return out
}

func (p palette) formatTreeSegment(d StatusLineData, syms symbolSet) string {
	var parts []string
	if d.TreeBranchCount > 0 && d.TreeBranchIndex > 0 {
		parts = append(parts, fmt.Sprintf("%d/%d", d.TreeBranchIndex, d.TreeBranchCount))
	}
	if d.TreeAhead > 0 {
		parts = append(parts, fmt.Sprintf("%d ahead", d.TreeAhead))
	}
	if len(parts) == 0 {
		return ""
	}
	body := strings.Join(parts, " · ")
	return p.fg("accent", syms.iconWorktree+" "+body) + " " + p.fg("dim", "/tree")
}

// formatModeSegmentFull ports packages/coding-agent/src/ui/status/segments.ts `H`
// including Plan, Prewalk, Goal (with budget & 5 statuses), Vibe, and Loop.
func formatModeSegmentFull(syms symbolSet, d StatusLineData, now time.Time) (string, string) {
	if d.ModePrewalk {
		return syms.iconPrewalk + " Prewalk", "accent"
	}
	if d.ModeVibe {
		return syms.iconAgents + " Vibe", "accent"
	}
	if d.ModePrecise {
		return strings.TrimSpace(syms.iconPrecise + " Precise"), "accent"
	}
	if d.GoalState != nil && (d.GoalState.Enabled || d.GoalState.Paused) {
		g := d.GoalState
		status := g.Status
		if status == "" {
			if g.Paused {
				status = "paused"
			} else {
				status = "active"
			}
		}
		icon := syms.iconGoal
		col := "accent"
		switch status {
		case "paused":
			icon, col = syms.iconPause, "warning"
		case "complete":
			icon, col = syms.statusSuccess, "success"
		case "budget-limited":
			icon, col = syms.statusWarning, "warning"
		case "dropped":
			icon, col = syms.statusAborted, "dim"
		}
		label := "Goal"
		if g.ShowBudget && g.TokensUsed != nil {
			label += " " + formatNumber(*g.TokensUsed)
			if g.TokenBudget != nil {
				label += "/" + formatNumber(*g.TokenBudget)
			}
		}
		return icon + " " + label, col
	}
	if d.LoopState != nil {
		l := d.LoopState
		paused := l.State == "paused"
		col := "customMessageLabel"
		icon := syms.iconLoop
		if paused {
			col = "warning"
			icon = syms.iconPause
		}
		stateText := l.State
		colon := ""
		if stateText == "waiting" {
			stateText = "next prompt repeats"
			colon = ":"
		}
		parts := []string{fmt.Sprintf("Loop%s %s", colon, stateText)}
		if l.IterInitial > 0 {
			parts = append(parts, fmt.Sprintf("%d/%d", l.IterRemaining, l.IterInitial))
		} else if !l.Deadline.IsZero() {
			rem := max(0, int(math.Ceil(l.Deadline.Sub(now).Seconds())))
			h := rem / 3600
			m := (rem % 3600) / 60
			s := rem % 60
			switch {
			case h > 0:
				if m > 0 {
					parts = append(parts, fmt.Sprintf("%dh%dm left", h, m))
				} else {
					parts = append(parts, fmt.Sprintf("%dh left", h))
				}
			case m > 0:
				if s > 0 {
					parts = append(parts, fmt.Sprintf("%dm%ds left", m, s))
				} else {
					parts = append(parts, fmt.Sprintf("%dm left", m))
				}
			default:
				parts = append(parts, fmt.Sprintf("%ds left", s))
			}
		}
		if l.ConditionCmd != "" {
			kw := "while"
			if l.ConditionUntil {
				kw = "until"
			}
			cmd := flattenLine(l.ConditionCmd)
			maxCmd := max(1, 40-len(kw)-2)
			if len([]rune(cmd)) > maxCmd {
				cmd = truncateWidth(cmd, maxCmd)
			}
			parts = append(parts, kw+": "+cmd)
		}
		return icon + " " + strings.Join(parts, " "), col
	}
	return formatModeSegmentFor(syms, d.ModeLabel)
}

func formatModeSegmentFor(syms symbolSet, raw string) (string, string) {
	m := flattenLine(raw)
	if m == "" {
		return "", ""
	}
	upper := strings.ToUpper(m)
	switch {
	case upper == "PLAN":
		return syms.iconPlan + " Plan", "accent"
	case upper == "PLAN (PAUSED)":
		return syms.iconPlan + " Plan " + syms.iconPause, "warning"
	case upper == "PREWALK":
		return syms.iconPrewalk + " Prewalk", "accent"
	case upper == "VIBE":
		return syms.iconAgents + " Vibe", "accent"
	case upper == "PRECISE":
		return strings.TrimSpace(syms.iconPrecise + " Precise"), "accent"
	case upper == "GOAL (PAUSED)":
		return syms.iconPause + " Goal", "warning"
	case upper == "GOAL" || strings.HasPrefix(upper, "GOAL "):
		rest := strings.TrimSpace(m[len("GOAL"):])
		if rest != "" {
			return syms.iconGoal + " Goal " + rest, "accent"
		}
		return syms.iconGoal + " Goal", "accent"
	default:
		return m, "accent"
	}
}

// buildStatusSegmentsWithPriority builds all left, auto-badge, and right
// segments with upstream's exact priority table (status-line.tsx:50-73).
func (p palette) buildStatusSegmentsWithPriority(d StatusLineData, spec StatusPresetSpec, syms symbolSet, omitSessionName, omitContext bool) []renderedSegment {
	hasSubagents := d.Subagents > 0
	var leftRaw []struct {
		id     string
		text   string
		shrink func(int) string
	}
	for _, id := range spec.LeftSegments {
		if hasSubagents && id == "subagents" {
			continue
		}
		if omitSessionName && id == "session_name" {
			continue
		}
		if omitContext && (id == "context_pct" || id == "context_total") {
			continue
		}
		txt, shrink := p.formatStatusSegment(id, d, spec, syms)
		if txt != "" {
			leftRaw = append(leftRaw, struct {
				id     string
				text   string
				shrink func(int) string
			}{id, txt, shrink})
		}
	}

	var rightRaw []struct {
		id     string
		text   string
		shrink func(int) string
	}
	for _, id := range spec.RightSegments {
		if hasSubagents && id == "subagents" {
			continue
		}
		if omitSessionName && id == "session_name" {
			continue
		}
		if omitContext && (id == "context_pct" || id == "context_total") {
			continue
		}
		txt, shrink := p.formatStatusSegment(id, d, spec, syms)
		if txt != "" {
			rightRaw = append(rightRaw, struct {
				id     string
				text   string
				shrink func(int) string
			}{id, txt, shrink})
		}
	}

	// The draft's mode takes the brand's place; a bar without the brand leads
	// with it (status-line.tsx).
	if d.Draft != nil && !slices.Contains(spec.LeftSegments, "pi") && !slices.Contains(spec.RightSegments, "pi") {
		leftRaw = append([]struct {
			id     string
			text   string
			shrink func(int) string
		}{{id: "draft", text: p.formatDraftMode(*d.Draft, syms)}}, leftRaw...)
	}

	// Auto-injected right-side badges (status-line.tsx:15-47).
	var autoBadges []renderedSegment
	if hasSubagents {
		tok := "statusLineSubagents"
		if p.fgAnsi(tok) == "" {
			tok = "accent"
		}
		autoBadges = append(autoBadges, renderedSegment{
			key:  "subagent-badge",
			side: "right",
			text: p.fg(tok, fmt.Sprintf("%s %d", syms.iconAgents, d.Subagents)),
		})
	}
	if d.JobsCount > 0 {
		tok := "statusLineSubagents"
		if p.fgAnsi(tok) == "" {
			tok = "accent"
		}
		body := p.fg(tok, fmt.Sprintf("%s %d", syms.iconJob, d.JobsCount))
		if d.JobGlanceText != "" {
			body += " " + p.bold(sanitizeDisplayText(d.JobGlanceText))
		}
		if len(d.JobGlanceSpark) > 0 {
			body += " " + p.fg("accent", renderSparkline(d.JobGlanceSpark, 8))
		}
		autoBadges = append(autoBadges, renderedSegment{
			key:  "jobs",
			side: "right",
			text: body,
		})
	}

	rightTotal := len(autoBadges) + len(rightRaw)
	out := make([]renderedSegment, 0, len(leftRaw)+rightTotal)
	for idx, item := range leftRaw {
		prio := float64(rightTotal + 1 + (len(leftRaw) - idx))
		minW := 0
		if item.id == "path" {
			prio = float64(rightTotal + len(leftRaw) + 2)
			minW = 8
		}
		out = append(out, renderedSegment{
			key:      item.id,
			side:     "left",
			priority: prio,
			minWidth: minW,
			text:     item.text,
			rerender: item.shrink,
		})
	}
	for idx, badge := range autoBadges {
		badge.priority = float64(rightTotal - idx)
		out = append(out, badge)
	}
	for idx, item := range rightRaw {
		prio := float64(len(rightRaw) - idx)
		minW := 0
		if item.id == "session_name" {
			prio = float64(len(rightRaw)) + 0.5
			minW = 8
		}
		out = append(out, renderedSegment{
			key:      item.id,
			side:     "right",
			priority: prio,
			minWidth: minW,
			text:     item.text,
			rerender: item.shrink,
		})
	}
	return out
}

// RenderCompactFooter renders omp's compact 2-row footer (`omp.footer`):
// row 1: middle-truncated dim path, row 2: dim left stats + right-aligned dim model.
// upstream: packages/coding-agent/src/ui/styles/status/footer.ts:15-55
func RenderCompactFooter(theme sdk.UITheme, d StatusLineData, width int) []string {
	if width <= 0 {
		return nil
	}
	p := paletteFromTheme(theme)
	syms := activeSymbolsFor(d.SymbolPreset)
	_, disp := getProjectDirDisplay(d.Cwd)
	pathStr := shortenPath(sanitizeDisplayText(disp))
	if br := flattenLine(d.GitBranch); br != "" {
		pathStr += " (" + br + ")"
	}
	row1 := p.fg("dim", truncateMiddleToWidth(pathStr, width))

	var stats []string
	if d.TokensIn > 0 {
		stats = append(stats, p.fg("dim", "↑"+formatNumber(d.TokensIn)))
	}
	if d.TokensOut > 0 {
		stats = append(stats, p.fg("dim", "↓"+formatNumber(d.TokensOut)))
	}
	if d.TokensCacheRead > 0 {
		stats = append(stats, p.fg("dim", "R"+formatNumber(d.TokensCacheRead)))
	}
	if d.TokensCacheWrite > 0 {
		stats = append(stats, p.fg("dim", "W"+formatNumber(d.TokensCacheWrite)))
	}
	if cost := formatStatusCost(d, syms); cost != "" {
		stats = append(stats, p.fg("dim", cost))
	}
	if d.ContextWindow > 0 || d.ContextPercent != nil {
		pctVal := 0.0
		if d.ContextPercent != nil {
			pctVal = *d.ContextPercent
		}
		ctxColor := contextUsageColor(pctVal, d.ContextWindow)
		if ctxColor == "statusLineContext" {
			ctxColor = "dim"
		}
		stats = append(stats, p.fg(ctxColor, formatContextUsage(d.ContextPercent, d.ContextWindow, d.ContextTokens)))
	}
	leftStr := strings.Join(stats, " ")
	modelStr := ""
	if d.ModelName != "" {
		m := sanitizeDisplayText(d.ModelName)
		if d.ModelReasoning && d.ThinkingLevel != "" && d.ThinkingLevel != "off" {
			m += " • " + d.ThinkingLevel
		}
		modelStr = p.fg("dim", m)
	}
	row2 := joinLeftRightMinGap(leftStr, modelStr, width, 2)
	return clampRows([]string{row1, row2}, width)
}

func joinLeftRightMinGap(left, right string, width, minGap int) string {
	if right == "" {
		return truncateWidth(left, width)
	}
	if left == "" {
		r := truncateWidth(right, width)
		pad := max(0, width-tui.VisibleWidth(r))
		return strings.Repeat(" ", pad) + r
	}
	lw := tui.VisibleWidth(left)
	rw := tui.VisibleWidth(right)
	if lw+minGap+rw <= width {
		return left + strings.Repeat(" ", width-lw-rw) + right
	}
	availLeft := max(0, width-rw-minGap)
	if availLeft == 0 {
		return truncateWidth(right, width)
	}
	tl := truncateWidth(left, availLeft)
	gap := max(minGap, width-tui.VisibleWidth(tl)-rw)
	return clampRow(tl+strings.Repeat(" ", gap)+right, width)
}

// renderSparkline draws an 8-level Unicode block sparkline (`▁▂▃▄▅▆▇█`).
// upstream: packages/coding-agent/src/ui/styles/tools/jobs/widget.ts & status-line.tsx
func renderSparkline(values []float64, maxPoints int) string {
	if len(values) == 0 {
		return ""
	}
	if maxPoints > 0 && len(values) > maxPoints {
		values = values[len(values)-maxPoints:]
	}
	blocks := []rune("▁▂▃▄▅▆▇█")
	minV, maxV := values[0], values[0]
	for _, v := range values[1:] {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	span := maxV - minV
	var sb strings.Builder
	for _, v := range values {
		idx := len(blocks) / 2
		if span > 0 {
			idx = int(math.Round((v - minV) / span * float64(len(blocks)-1)))
			if idx < 0 {
				idx = 0
			}
			if idx >= len(blocks) {
				idx = len(blocks) - 1
			}
		}
		sb.WriteRune(blocks[idx])
	}
	return sb.String()
}

// SegmentPaletteColors mirrors packages/coding-agent/src/ui/styles/segment-palette.ts:
// picks up to N distinct colour tokens from omp's 12-token ordered cycle,
// deduplicating identical resolved SGR sequences and falling back to `accent`.
var segmentPaletteOrder = []string{
	"accent", "success", "warning", "customMessageLabel",
	"mdLinkUrl", "thinkingHigh", "error", "thinkingLow",
	"syntaxFunction", "syntaxString", "syntaxNumber", "syntaxKeyword",
}

func (p palette) segmentPalette(count int) []string {
	if count <= 0 {
		return nil
	}
	seen := map[string]bool{}
	var distinct []string
	for _, tok := range segmentPaletteOrder {
		sgr := p.fgAnsi(tok)
		if sgr == "" || seen[sgr] {
			continue
		}
		seen[sgr] = true
		distinct = append(distinct, tok)
	}
	if len(distinct) == 0 {
		distinct = []string{"accent"}
	}
	out := make([]string, count)
	for i := range count {
		out[i] = distinct[i%len(distinct)]
	}
	return out
}

// StatusDraftMode is the mode of a draft that is not a plain prompt.
// upstream: packages/coding-agent/src/ui/composer/composer.tsx (ComposerDraftMode)
type StatusDraftMode struct {
	// Kind is "bash", "python", "btw" or "tangent".
	Kind string
	// ID names the tangent the draft goes to (Kind "tangent").
	ID string
	// Excluded says a `!!` or `$$` run is kept from the model.
	Excluded bool
}

// DraftModeFromText reads a draft's mode from its sigil: `!` runs in the
// shell, `$` in Python, and a doubled sigil keeps the run from the model. It
// returns nil for a draft that is sent as a prompt.
// upstream: packages/coding-agent/src/ui/composer/composer.tsx (ComposerState.shell)
func DraftModeFromText(text string) *StatusDraftMode {
	plain := strings.TrimLeft(text, " \t")
	switch {
	case strings.HasPrefix(plain, "!!"):
		return &StatusDraftMode{Kind: "bash", Excluded: true}
	case strings.HasPrefix(plain, "!"):
		return &StatusDraftMode{Kind: "bash"}
	case strings.HasPrefix(plain, "$$"):
		return &StatusDraftMode{Kind: "python", Excluded: true}
	case strings.HasPrefix(plain, "$"):
		return &StatusDraftMode{Kind: "python"}
	}
	return nil
}

// formatDraftMode draws the draft's mode in its colour, in the brand's place:
// a shell's language icon (faint for a run kept from the model), `btw`, or a
// tangent's branch and id.
// upstream: packages/coding-agent/src/ui/status/segments.ts (draftModeView)
func (p palette) formatDraftMode(draft StatusDraftMode, syms symbolSet) string {
	switch draft.Kind {
	case "tangent":
		return p.fg("accent", strings.TrimSpace(syms.iconBranch+" "+sanitizeDisplayText(draft.ID)))
	case "btw":
		return p.fg("btwMode", "btw")
	}
	icon, tok := syms.langShell, "bashMode"
	if draft.Kind == "python" {
		icon, tok = syms.langPython, "pythonMode"
	}
	if icon == "" {
		icon = draft.Kind
	}
	out := p.fg(tok, icon)
	if draft.Excluded && !noColorActive() {
		out = p.faint(out)
	}
	return out
}
