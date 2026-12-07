package slashui

import (
	"fmt"
	"sort"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

const skillNamespace = "skill:"

// candidateEntry is a normalized command entry prepared for omp-style ranking.
type candidateEntry struct {
	name       string
	label      string
	staticDesc string
	liveDesc   string
	icon       string
	aliases    []string
	order      int
	isShared   bool
	origIdx    int
}

// subsequenceMatch reports whether query is a subsequence of target.
// upstream: packages/coding-agent/src/autocomplete/tokens.ts:196-205
func subsequenceMatch(query, target string) bool {
	if len(query) == 0 {
		return true
	}
	if len(query) > len(target) {
		return false
	}
	qi := 0
	for ti := 0; ti < len(target) && qi < len(query); ti++ {
		if query[qi] == target[ti] {
			qi++
		}
	}
	return qi == len(query)
}

// subsequenceScore computes omp's ranked-tier subsequence score:
// 100 exact, 80 prefix, 60 substring, max(1, 40 - gaps*5) subsequence, 0 no match.
// upstream: packages/coding-agent/src/autocomplete/autocomplete.ts:96-118
func subsequenceScore(query, target string) float64 {
	if len(query) == 0 {
		return 1
	}
	if target == query {
		return 100
	}
	if strings.HasPrefix(target, query) {
		return 80
	}
	if strings.Contains(target, query) {
		return 60
	}
	qi := 0
	gaps := 0
	lastMatchIdx := -1
	for ti := 0; ti < len(target) && qi < len(query); ti++ {
		if query[qi] == target[ti] {
			if lastMatchIdx >= 0 && ti-lastMatchIdx > 1 {
				gaps++
			}
			lastMatchIdx = ti
			qi++
		}
	}
	if qi != len(query) {
		return 0
	}
	s := 40 - gaps*5
	if s < 1 {
		return 1
	}
	return float64(s)
}

// scoreCommandTextMatch ports omp's scoreCommandTextMatch:
// 1000 exact, 900 prefix (flat so registry order holds under stable sort),
// otherwise subsequenceScore if subsequenceMatch, else 0.
// upstream: packages/coding-agent/src/autocomplete/autocomplete.ts:302-311
func scoreCommandTextMatch(lowerPrefix, lowerTarget string) float64 {
	if len(lowerPrefix) == 0 {
		return 1
	}
	if lowerPrefix == lowerTarget {
		return 1000
	}
	if strings.HasPrefix(lowerTarget, lowerPrefix) {
		return 900
	}
	if subsequenceMatch(lowerPrefix, lowerTarget) {
		return subsequenceScore(lowerPrefix, lowerTarget)
	}
	return 0
}

// commandBreakoutTier returns 1000 on exact match, 900 on leading prefix match, else 0.
// upstream: packages/coding-agent/src/autocomplete/autocomplete.ts:407-411
func commandBreakoutTier(lowerPrefix, lowerTarget string) float64 {
	if lowerPrefix == lowerTarget {
		return 1000
	}
	if strings.HasPrefix(lowerTarget, lowerPrefix) {
		return 900
	}
	return 0
}

// skillBareNameBreakoutTier matches a bare skill name from the start or any
// hyphen-delimited segment. Exact bare-name hit gets 1000; prefix or segment
// prefix gets 900; else 0.
// upstream: packages/coding-agent/src/autocomplete/autocomplete.ts:425-442
func skillBareNameBreakoutTier(lowerPrefix, lowerBareName string) float64 {
	if len(lowerPrefix) == 0 {
		return 0
	}
	if lowerPrefix == lowerBareName {
		return 1000
	}
	if strings.HasPrefix(lowerBareName, lowerPrefix) {
		return 900
	}
	segmentStart := 0
	for segmentStart < len(lowerBareName) {
		for segmentStart < len(lowerBareName) && lowerBareName[segmentStart] != '-' {
			segmentStart++
		}
		segmentStart++
		if segmentStart >= len(lowerBareName) {
			break
		}
		if strings.HasPrefix(lowerBareName[segmentStart:], lowerPrefix) {
			return 900
		}
	}
	return 0
}

// strongestCommandTier returns the highest exact/prefix tier across all non-skill commands.
// upstream: packages/coding-agent/src/autocomplete/autocomplete.ts:445-457
func strongestCommandTier(entries []candidateEntry, lowerPrefix string) float64 {
	var tier float64
	for _, e := range entries {
		if e.name == "" || strings.HasPrefix(e.name, skillNamespace) {
			continue
		}
		if t := commandBreakoutTier(lowerPrefix, strings.ToLower(e.name)); t > tier {
			tier = t
		}
		for _, alias := range e.aliases {
			if t := commandBreakoutTier(lowerPrefix, strings.ToLower(alias)); t > tier {
				tier = t
			}
		}
		if tier == 1000 {
			break
		}
	}
	return tier
}

// rankSlashCommands orders and filters normalized command entries using omp 19.4.7's
// buildSlashCommandCompletions algorithm, including `skill:` collapsing and
// command_usage frecency tie-breaking.
// upstream: packages/coding-agent/src/autocomplete/autocomplete.ts:313-404
func rankSlashCommands(entries []candidateEntry, lowerPrefix string) []sdk.AutocompleteItem {
	return rankSlashCommandsWithUsage(entries, lowerPrefix, nil)
}

func rankSlashCommandsWithUsage(entries []candidateEntry, lowerPrefix string, usage map[string]float64) []sdk.AutocompleteItem {
	// First put entries into canonical omp order (shared commands in omp order,
	// then PiG-only commands in their original stable order).
	ordered := make([]candidateEntry, len(entries))
	copy(ordered, entries)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].order != ordered[j].order {
			return ordered[i].order < ordered[j].order
		}
		return ordered[i].origIdx < ordered[j].origIdx
	})

	type rankedItem struct {
		item  sdk.AutocompleteItem
		score float64
		usage float64
		isOmp bool
	}
	var ranked []rankedItem
	collapseSkills := !strings.HasPrefix(lowerPrefix, skillNamespace)
	approachesNamespace := strings.HasPrefix(skillNamespace, lowerPrefix)
	var commandTier float64
	if collapseSkills && !approachesNamespace {
		commandTier = strongestCommandTier(ordered, lowerPrefix)
	}

	skillCount := 0
	var skillIcon string

	addRanked := func(e candidateEntry, nameScore float64) {
		var descScore float64
		if e.staticDesc != "" {
			descScore = subsequenceScore(lowerPrefix, strings.ToLower(e.staticDesc)) * 0.5
		}
		score := nameScore
		if descScore > score {
			score = descScore
		}
		value := e.name
		label := e.label
		if label == "" {
			label = e.name
		}
		if lowerPrefix != "" {
			for _, alias := range e.aliases {
				if alias == e.name {
					continue
				}
				aliasScore := scoreCommandTextMatch(lowerPrefix, strings.ToLower(alias))
				if aliasScore == 0 || aliasScore <= score {
					continue
				}
				score = aliasScore
				value = alias
				label = alias
			}
		}
		if score == 0 {
			return
		}
		desc := e.liveDesc
		if desc == "" {
			desc = e.staticDesc
		}
		isOmp := e.isShared || strings.HasPrefix(e.name, skillNamespace) || e.name == skillNamespace
		var u float64
		if usage != nil {
			u = usage[e.name]
		}
		ranked = append(ranked, rankedItem{
			score: score,
			usage: u,
			isOmp: isOmp,
			item: sdk.AutocompleteItem{
				Value:       value,
				Label:       label,
				Description: desc,
				Icon:        e.icon,
			},
		})
	}

	var collapsedSkillEntry *candidateEntry
	for i := range ordered {
		e := ordered[i]
		if e.name == "" {
			continue
		}
		// When browsing bare `/` (empty prefix), list only upstream omp's
		// commands (plus skills and user/project prompt templates) so the tail
		// ends with omp's bundled prompts (green, review, annotate, init)
		// instead of PiG/piglet-only extras (bug, name, clone, trust, reload,
		// dropin, import-omp, side, best-of, role, llama, sprite, etc.).
		// Those extras remain runnable and discoverable by typing a prefix.
		if lowerPrefix == "" && !e.isShared && e.name != skillNamespace && !strings.HasPrefix(e.name, skillNamespace) {
			continue
		}
		// Hide `quit` when browsing bare `/` (upstream omits `quit` from the
		// slash_end tail after `forget-approvals`, going straight to
		// `autoresearch`, `green`, `review`, `annotate`, `init`). It remains
		// runnable and discoverable by typing `/q` or `/quit`.
		if lowerPrefix == "" && e.name == "quit" {
			continue
		}
		// a single `skill:` row with description `"N skills"`, keep it as the
		// collapsed group instead of recounting it as 1 skill.
		if e.name == skillNamespace {
			if collapseSkills && approachesNamespace {
				cp := e
				collapsedSkillEntry = &cp
				continue
			}
		}
		var skillTier float64
		if strings.HasPrefix(e.name, skillNamespace) {
			if collapseSkills && approachesNamespace {
				skillCount++
				if skillIcon == "" {
					skillIcon = e.icon
				}
				continue
			}
			if lowerPrefix != "" {
				skillTier = skillBareNameBreakoutTier(lowerPrefix, strings.ToLower(strings.TrimPrefix(e.name, skillNamespace)))
			} else {
				skillTier = 950
			}
			if collapseSkills && skillTier <= commandTier {
				continue
			}
		}
		nameScore := scoreCommandTextMatch(lowerPrefix, strings.ToLower(e.name))
		if skillTier > nameScore {
			nameScore = skillTier
		}
		addRanked(e, nameScore)
	}

	if skillCount > 0 {
		plural := "s"
		if skillCount == 1 {
			plural = ""
		}
		if skillIcon == "" {
			skillIcon = iconSkill
		}
		group := candidateEntry{
			name:       skillNamespace,
			label:      skillNamespace,
			staticDesc: fmt.Sprintf("%d skill%s", skillCount, plural),
			icon:       skillIcon,
		}
		var groupScore float64 = 950
		if lowerPrefix != "" {
			groupScore = scoreCommandTextMatch(lowerPrefix, skillNamespace)
		}
		addRanked(group, groupScore)
	} else if collapsedSkillEntry != nil {
		group := *collapsedSkillEntry
		if group.icon == "" {
			group.icon = iconSkill
		}
		var groupScore float64 = 950
		if lowerPrefix != "" {
			groupScore = scoreCommandTextMatch(lowerPrefix, skillNamespace)
		}
		addRanked(group, groupScore)
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].isOmp != ranked[j].isOmp {
			return ranked[i].isOmp
		}
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		// Upstream omp breaks ties by command_usage frecency only when
		// browsing bare `/` (empty prefix); for typed prefixes like `/mo`,
		// equal-score commands keep registry order so `wt` (desc prefix "Move..."
		// -> score 40) stays ahead of `goal` (desc substring "mode" -> score 30)
		// and `goal` doesn't jump ahead of equal-score earlier commands.
		if lowerPrefix == "" && ranked[i].usage != ranked[j].usage {
			return ranked[i].usage > ranked[j].usage
		}
		return false
	})
	out := make([]sdk.AutocompleteItem, len(ranked))
	for i, r := range ranked {
		out[i] = r.item
	}
	return out
}

// stripSourceTag removes PiG's leading `[t]`, `[u]`, `[p]`, `[u:npm:...]`,
// `[p:git:...]` provenance tag from an autocomplete description.
func stripSourceTag(desc string) string {
	if !strings.HasPrefix(desc, "[") {
		return desc
	}
	closeIdx := strings.IndexByte(desc, ']')
	if closeIdx <= 1 {
		return desc
	}
	tag := desc[1:closeIdx]
	if !isKnownSourceTag(tag) {
		return desc
	}
	rest := desc[closeIdx+1:]
	if rest == "" {
		return ""
	}
	if strings.HasPrefix(rest, " ") {
		return rest[1:]
	}
	return desc
}

func isKnownSourceTag(tag string) bool {
	switch tag {
	case "t", "u", "p":
		return true
	}
	for _, prefix := range []string{"t:", "u:", "p:"} {
		if strings.HasPrefix(tag, prefix) {
			return true
		}
	}
	return false
}
