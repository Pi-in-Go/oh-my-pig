package files

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
)

// Sloppy matching and application: pattern parsing, candidate location,
// replacement planning and overlap reconciliation. Offsets are UTF-8 byte
// indices.
// upstream: crates/edit/src/modes/sloppy/apply.rs (v19.8.8)

// sloppyApplyPass says what an apply is for, which decides how much work its
// failures get and whether it may write session state.
type sloppyApplyPass int

const (
	// sloppyApplyStage is the real apply: it records no-op repeats in the
	// store and re-locates the rejected operations in the final text.
	sloppyApplyStage sloppyApplyPass = iota
	// sloppyApplyPreview reads the store, never writes it.
	sloppyApplyPreview
	// sloppyApplyStreaming previews incomplete arguments without diagnostics.
	sloppyApplyStreaming
)

func (p sloppyApplyPass) streaming() bool { return p == sloppyApplyStreaming }

// sloppyApplyContext is the state shared by every operation in one section.
type sloppyApplyContext struct {
	path      string
	notes     *[]string
	store     *hashline.Store
	canonical string
	pass      sloppyApplyPass
}

type sloppyTokenKind int

const (
	sloppyTokenLiteral sloppyTokenKind = iota
	sloppyTokenGap
)

// sloppyBlockGap is the authored indentation around a block-range `…` (first
// line, `…`, last line).
type sloppyBlockGap struct {
	openerIndent int
	closerIndent int
}

type sloppyPatternToken struct {
	kind sloppyTokenKind
	// literal
	text       string
	normalized string
	// gap
	captureIndex int
	lineBounded  bool
	block        *sloppyBlockGap
}

// sloppyEdgeGaps are the open-ended `…` edges of a `@@:find` body.
type sloppyEdgeGaps struct {
	leading  bool
	trailing bool
}

type sloppyParsedPattern struct {
	tokens             []sloppyPatternToken
	edgeGaps           sloppyEdgeGaps
	literalFallback    string
	hasLiteralFallback bool
}

// sloppyNormalized is whitespace/punctuation-normalized text with
// per-normalized-byte maps back to source byte offsets.
type sloppyNormalized struct {
	text   string
	starts []int
	ends   []int
}

type sloppyOccurrence struct {
	start            int
	end              int
	distance         int
	punctuationEdits int
}

type sloppyCandidate struct {
	start    int
	end      int
	captures []string
	tuple    []int
	// literalGaps: located through the literal fallback; the pattern's `…`
	// matched file text verbatim, so `@@:rep` ellipses are literal too.
	literalGaps bool
	// fuzzy: located by the fuzzy tier; the file text differs from the Find's.
	fuzzy bool
}

type sloppyPlannedEdit struct {
	start       int
	end         int
	replacement string
	opNum       int
}

type sloppyRange struct{ start, end int }

// sloppyHaystack is one text operations are located in, normalized at most
// once however many operations search it.
type sloppyHaystack struct {
	content    string
	normalized *sloppyNormalized
	// quick: failures need only be told apart, not explained.
	quick bool
	// written are spans of content earlier operations of this call wrote.
	written []sloppyRange
}

func (h *sloppyHaystack) norm() *sloppyNormalized {
	if h.normalized == nil {
		n := normalizeSloppyText(h.content)
		h.normalized = &n
	}
	return h.normalized
}

func isJSWhitespaceRune(r rune) bool {
	switch r {
	case '\t', '\n', 0x0B, 0x0C, '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

// normalizeUnicodeRune trims and folds typographic punctuation to ASCII.
// upstream: crates/edit/src/text.rs normalize_unicode (applied per character;
// the NFC step is not reproduced, see UPSTREAM.md).
func normalizeUnicodeRune(r rune) string {
	if isJSWhitespaceRune(r) {
		return ""
	}
	switch {
	case (r >= 0x2010 && r <= 0x2015) || r == 0x2212:
		return "-"
	case r >= 0x2018 && r <= 0x201b:
		return "'"
	case r >= 0x201c && r <= 0x201f:
		return "\""
	case r == 0x2260:
		return "!="
	case r == 0x00bd:
		return "1/2"
	case (r >= 0x200b && r <= 0x200d) || r == 0x2016 || r == 0x2017:
		return ""
	}
	return string(r)
}

// normalizeSloppyText normalizes matching text while retaining source byte
// boundaries.
func normalizeSloppyText(source string) sloppyNormalized {
	var text strings.Builder
	text.Grow(len(source))
	starts := make([]int, 0, len(source))
	ends := make([]int, 0, len(source))
	for start := 0; start < len(source); {
		r, width := utf8.DecodeRuneInString(source[start:])
		end := start + width
		if r < 0x80 {
			if !isASCIISpaceByte(byte(r)) {
				text.WriteByte(byte(r))
				starts = append(starts, start)
				ends = append(ends, end)
			}
			start = end
			continue
		}
		normalized := normalizeUnicodeRune(r)
		if r == utf8.RuneError && width == 1 {
			normalized = source[start:end]
		}
		text.WriteString(normalized)
		for range len(normalized) {
			starts = append(starts, start)
			ends = append(ends, end)
		}
		start = end
	}
	return sloppyNormalized{text: text.String(), starts: starts, ends: ends}
}

func trimIndent(line string) string { return strings.TrimLeft(line, " \t") }

// sloppyIndentWidth is the leading whitespace width of line.
func sloppyIndentWidth(line string) int {
	return len(line) - len(trimIndent(line))
}

func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return s[:idx]
	}
	return s
}

// sloppyBlockGapAt is the authored indentation around the `…` line at
// lineStart..lineEnd of pattern; nil when no line precedes or follows it.
func sloppyBlockGapAt(pattern string, lineStart, lineEnd int) *sloppyBlockGap {
	var opener, closer string
	found := false
	before := rustLines(pattern[:lineStart])
	for i := len(before) - 1; i >= 0; i-- {
		if strings.TrimSpace(before[i]) != "" {
			opener, found = before[i], true
			break
		}
	}
	if !found {
		return nil
	}
	found = false
	for _, line := range rustLines(pattern[lineEnd:]) {
		if strings.TrimSpace(line) != "" {
			closer, found = line, true
			break
		}
	}
	if !found {
		return nil
	}
	return &sloppyBlockGap{openerIndent: sloppyIndentWidth(opener), closerIndent: sloppyIndentWidth(closer)}
}

func isRustAlphanumeric(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Other_Alphabetic, r)
}

func isRustAlphabetic(r rune) bool {
	return unicode.IsLetter(r) || unicode.Is(unicode.Nl, r) || unicode.Is(unicode.Other_Alphabetic, r)
}

func isSloppyWordRune(r rune) bool {
	return isRustAlphanumeric(r) || r == '_' || r == '$'
}

func sloppyVisibleIdentifier(text string) bool {
	return strings.IndexFunc(text, isSloppyWordRune) >= 0
}

// sloppyLiteralPattern is pattern as one literal run, every `…` included.
func sloppyLiteralPattern(pattern string) sloppyParsedPattern {
	return sloppyParsedPattern{tokens: []sloppyPatternToken{{
		kind:       sloppyTokenLiteral,
		text:       pattern,
		normalized: normalizeSloppyText(pattern).text,
	}}}
}

func lastIsGap(tokens []sloppyPatternToken) bool {
	return len(tokens) > 0 && tokens[len(tokens)-1].kind == sloppyTokenGap
}

func parseSloppyPattern(pattern string, opNum int) (sloppyParsedPattern, *hashline.EditError) {
	if !strings.Contains(pattern, sloppyGapMarker) {
		return sloppyLiteralPattern(pattern), nil
	}
	gap := sloppyGapMarker
	var tokens []sloppyPatternToken
	var literal strings.Builder
	captureCount := 0
	flush := func() {
		if literal.Len() == 0 {
			return
		}
		text := literal.String()
		literal.Reset()
		normalized := normalizeSloppyText(text).text
		if normalized != "" {
			tokens = append(tokens, sloppyPatternToken{kind: sloppyTokenLiteral, text: text, normalized: normalized})
		}
	}
	for index := 0; index < len(pattern); {
		rest := pattern[index:]
		if strings.HasPrefix(rest, gap) {
			flush()
			if lastIsGap(tokens) {
				return sloppyParsedPattern{}, hashline.MatchError(fmt.Sprintf(
					"Operation %d has adjacent %s: as an omission it takes one ellipsis, and as literal text (such as a `%s%s`) it is not in the file as typed.",
					opNum, gap, gap, gap))
			}
			lineStart := strings.LastIndexByte(pattern[:index], '\n') + 1
			lineEnd := len(pattern)
			if at := strings.IndexByte(pattern[index+len(gap):], '\n'); at >= 0 {
				lineEnd = index + len(gap) + at
			}
			before := pattern[lineStart:index]
			after := pattern[index+len(gap) : lineEnd]
			beforeBlank := strings.TrimSpace(before) == ""
			afterBlank := strings.TrimSpace(after) == ""
			token := sloppyPatternToken{
				kind:         sloppyTokenGap,
				captureIndex: captureCount,
				lineBounded:  !beforeBlank && !afterBlank,
			}
			if beforeBlank && afterBlank {
				token.block = sloppyBlockGapAt(pattern, lineStart, lineEnd)
			}
			tokens = append(tokens, token)
			captureCount++
			index += len(gap)
			continue
		}
		_, width := utf8.DecodeRuneInString(rest)
		literal.WriteString(rest[:width])
		index += width
	}
	flush()

	strippedLeading := 0
	for len(tokens) > 0 && tokens[0].kind == sloppyTokenGap {
		tokens = tokens[1:]
		strippedLeading++
	}
	strippedTrailing := 0
	for lastIsGap(tokens) {
		tokens = tokens[:len(tokens)-1]
		strippedTrailing++
	}
	edges := sloppyEdgeGaps{leading: strippedLeading > 0, trailing: strippedTrailing > 0}
	// An edge gap spans nothing inside the match: the newline joining a
	// whole-line `…` to its neighbour belongs to the gap, not the anchor, and
	// the surviving captures renumber from zero.
	if edges.leading && len(tokens) > 0 && tokens[0].kind == sloppyTokenLiteral {
		if rest, ok := strings.CutPrefix(tokens[0].text, "\n"); ok {
			tokens[0].text = strings.TrimPrefix(rest, "\r")
		}
	}
	if edges.trailing && len(tokens) > 0 && tokens[len(tokens)-1].kind == sloppyTokenLiteral {
		last := &tokens[len(tokens)-1]
		if rest, ok := strings.CutSuffix(last.text, "\n"); ok {
			last.text = strings.TrimSuffix(rest, "\r")
		}
	}
	anyLiteral, anyVisible := false, false
	for i := range tokens {
		if tokens[i].kind == sloppyTokenGap {
			tokens[i].captureIndex -= strippedLeading
			continue
		}
		anyLiteral = true
		if sloppyVisibleIdentifier(tokens[i].normalized) {
			anyVisible = true
		}
	}
	if !anyLiteral {
		return sloppyParsedPattern{}, hashline.MatchError(fmt.Sprintf("Operation %d needs visible current text.", opNum))
	}
	if !anyVisible {
		return sloppyParsedPattern{}, hashline.MatchError(fmt.Sprintf(
			"Operation %d pattern is too generic; include a distinctive name or statement.", opNum))
	}
	return sloppyParsedPattern{
		tokens:             tokens,
		edgeGaps:           edges,
		literalFallback:    normalizeSloppyText(pattern).text,
		hasLiteralFallback: true,
	}, nil
}

func firstRuneLen(s string) int {
	if s == "" {
		return 1
	}
	_, w := utf8.DecodeRuneInString(s)
	return w
}

func sloppyExactOccurrences(content, pattern string) []sloppyOccurrence {
	if pattern == "" {
		return nil
	}
	var result []sloppyOccurrence
	limit := len(content) - len(pattern)
	for from := 0; from <= limit; {
		relative := strings.Index(content[from:], pattern)
		if relative < 0 {
			break
		}
		start := from + relative
		result = append(result, sloppyOccurrence{start: start, end: start + len(pattern)})
		from = start + firstRuneLen(content[start:])
	}
	return result
}

// sloppyWordSignature is the identifier characters of text, in order: the
// part a fuzzy match must keep, so it only forgives punctuation.
func sloppyWordSignature(text string) string {
	return strings.Map(func(r rune) rune {
		if isSloppyWordRune(r) {
			return r
		}
		return -1
	}, text)
}

func sloppyOperatorSignature(text string) string {
	return strings.Map(func(r rune) rune {
		if isSloppyWordRune(r) {
			return -1
		}
		return r
	}, text)
}

func differsByOnePunctuationInsertion(leftText, rightText string) bool {
	left, right := []rune(leftText), []rune(rightText)
	diff := len(left) - len(right)
	if diff != 1 && diff != -1 {
		return false
	}
	shorter, longer := left, right
	if len(left) > len(right) {
		shorter, longer = right, left
	}
	shortIndex := 0
	var inserted rune
	hasInserted := false
	for _, character := range longer {
		if shortIndex < len(shorter) && shorter[shortIndex] == character {
			shortIndex++
			continue
		}
		if hasInserted {
			return false
		}
		inserted, hasInserted = character, true
	}
	if !hasInserted {
		return false
	}
	switch inserted {
	case '{', '}', '(', ')', '[', ']':
		return false
	}
	return true
}

func sloppySourceStart(normalized *sloppyNormalized, offset, fallback int) int {
	if offset >= 0 && offset < len(normalized.starts) {
		return normalized.starts[offset]
	}
	return fallback
}

func sloppySourceEnd(normalized *sloppyNormalized, offset, fallback int) int {
	if offset == 0 {
		return 0
	}
	if offset-1 < len(normalized.ends) {
		return normalized.ends[offset-1]
	}
	return fallback
}

// sloppyFuzzyOccurrences returns fuzzy occurrences of the normalized pattern
// in normalized. A span whose source text crosses more line breaks than
// maxBreaks is no match: its edits would take characters from a neighbouring
// line, joining it to the replacement.
func sloppyFuzzyOccurrences(normalized *sloppyNormalized, source, pattern string, maxBreaks int, allowPunctuation bool) []sloppyOccurrence {
	content := normalized.text
	// These are only work limits.
	if content == "" || len(content) > 50_000 {
		return nil
	}
	if len(pattern) < 6 {
		return sloppyExactOccurrences(content, pattern)
	}
	limit := min(3, max(1, int(float64(len(pattern))*0.12)))
	seedLength := min(5, max(3, len(pattern)-limit))
	offsets := [3]int{0, (len(pattern) - seedLength) / 2, len(pattern) - seedLength}
	structural := sloppyOperatorSignature(pattern)
	words := sloppyWordSignature(pattern)
	startSet := map[int]struct{}{}
	for _, offset := range offsets {
		if !isCharBoundary(pattern, offset) || !isCharBoundary(pattern, offset+seedLength) {
			continue
		}
		seed := pattern[offset : offset+seedLength]
		for from := 0; from <= len(content)-len(seed); {
			relative := strings.Index(content[from:], seed)
			if relative < 0 {
				break
			}
			found := from + relative
			for delta := -limit; delta <= limit; delta++ {
				start := found - offset + delta
				if start >= 0 && start < len(content) && isCharBoundary(content, start) {
					startSet[start] = struct{}{}
				}
			}
			from = found + firstRuneLen(seed)
		}
	}
	if len(startSet) == 0 && len(content) <= 10_000 {
		for index := range content {
			startSet[index] = struct{}{}
		}
	}
	starts := make([]int, 0, len(startSet))
	for start := range startSet {
		starts = append(starts, start)
	}
	sort.Ints(starts)
	patternChars := []rune(pattern)
	var raw []sloppyOccurrence
	for _, start := range starts {
		var best *sloppyOccurrence
		for length := max(len(pattern)-limit, 1); length <= len(pattern)+limit; length++ {
			// Only a distance within limit that beats the best so far counts.
			maxDistance := limit
			if best != nil {
				if best.distance == 0 {
					break
				}
				maxDistance = min(limit, best.distance-1)
			}
			end := start + length
			if end > len(content) || !isCharBoundary(content, end) {
				continue
			}
			spanStart := sloppySourceStart(normalized, start, len(source))
			spanEnd := sloppySourceEnd(normalized, end, len(source))
			if spanEnd < spanStart {
				continue
			}
			if strings.Count(source[spanStart:spanEnd], "\n") > maxBreaks {
				continue
			}
			candidate := content[start:end]
			if sloppyWordSignature(candidate) != words {
				continue
			}
			signature := sloppyOperatorSignature(candidate)
			punctuationEdits := 0
			if signature != structural {
				punctuationEdits = 1
			}
			if punctuationEdits != 0 && (!allowPunctuation || !differsByOnePunctuationInsertion(structural, signature)) {
				continue
			}
			distance, ok := levenshteinWithin(patternChars, []rune(candidate), maxDistance)
			if !ok {
				continue
			}
			best = &sloppyOccurrence{start: start, end: end, distance: distance, punctuationEdits: punctuationEdits}
		}
		if best != nil {
			raw = append(raw, *best)
		}
	}
	sort.SliceStable(raw, func(i, j int) bool {
		if raw[i].distance != raw[j].distance {
			return raw[i].distance < raw[j].distance
		}
		return raw[i].start < raw[j].start
	})
	var distinct []sloppyOccurrence
	for _, candidate := range raw {
		overlaps := false
		for _, kept := range distinct {
			if candidate.start < kept.end && candidate.end > kept.start {
				overlaps = true
				break
			}
		}
		if !overlaps {
			distinct = append(distinct, candidate)
		}
	}
	sort.SliceStable(distinct, func(i, j int) bool { return distinct[i].start < distinct[j].start })
	return distinct
}

// levenshteinWithin is the edit distance between a and b, or false above max.
// upstream: crates/edit/src/fuzzy.rs levenshtein_within
func levenshteinWithin(a, b []rune, maxDistance int) (int, bool) {
	shared := 0
	for shared < len(a) && shared < len(b) && a[shared] == b[shared] {
		shared++
	}
	a, b = a[shared:], b[shared:]
	shared = 0
	for shared < len(a) && shared < len(b) && a[len(a)-1-shared] == b[len(b)-1-shared] {
		shared++
	}
	a, b = a[:len(a)-shared], b[:len(b)-shared]
	if len(a) == 0 && len(b) == 0 {
		return 0, true
	}
	longer, shorter := a, b
	if len(b) > len(a) {
		longer, shorter = b, a
	}
	rows, columns := len(longer), len(shorter)
	if rows-columns > maxDistance {
		return 0, false
	}
	if columns == 0 {
		return rows, true
	}
	// No distance exceeds rows; capping keeps over from overflowing.
	maxDistance = min(maxDistance, rows)
	over := maxDistance + 1
	previous := make([]int, columns+1)
	for column := range previous {
		previous[column] = min(column, over)
	}
	current := make([]int, columns+1)
	for column := range current {
		current[column] = over
	}
	for row := 1; row <= rows; row++ {
		low := max(row-maxDistance, 1)
		high := min(row+maxDistance, columns)
		current[0] = min(row, over)
		if low > 1 {
			current[low-1] = over
		}
		rowMin := current[0]
		character := longer[row-1]
		for column := low; column <= high; column++ {
			substitute := previous[column-1]
			if character != shorter[column-1] {
				substitute++
			}
			value := min(substitute, previous[column]+1, current[column-1]+1, over)
			current[column] = value
			rowMin = min(rowMin, value)
		}
		if high < columns {
			current[high+1] = over
		}
		if rowMin > maxDistance {
			return 0, false
		}
		previous, current = current, previous
	}
	distance := previous[columns]
	return distance, distance <= maxDistance
}

// sloppyPatternDistance is the edit distance from one fixed pattern to many
// texts: Myers' bit-parallel algorithm with 64-row blocks.
// upstream: crates/edit/src/fuzzy.rs PatternDistance
type sloppyPatternDistance struct {
	length  int
	words   int
	ascii   []uint64
	other   map[rune][]uint64
	zeros   []uint64
	lastBit uint64
}

func newSloppyPatternDistance(pattern []rune) *sloppyPatternDistance {
	length := len(pattern)
	words := max((length+63)/64, 1)
	d := &sloppyPatternDistance{
		length: length,
		words:  words,
		ascii:  make([]uint64, 128*words),
		other:  map[rune][]uint64{},
		zeros:  make([]uint64, words),
	}
	for row, character := range pattern {
		word, bit := row/64, uint64(1)<<(row%64)
		if character < 0x80 {
			d.ascii[int(character)*words+word] |= bit
		} else {
			masks := d.other[character]
			if masks == nil {
				masks = make([]uint64, words)
				d.other[character] = masks
			}
			masks[word] |= bit
		}
	}
	d.lastBit = uint64(1) << (max(length-1, 0) % 64)
	return d
}

func (d *sloppyPatternDistance) distance(text []rune) int {
	if d.length == 0 {
		return len(text)
	}
	words := d.words
	positive := make([]uint64, words)
	for i := range positive {
		positive[i] = ^uint64(0)
	}
	negative := make([]uint64, words)
	score := d.length
	for _, character := range text {
		var masks []uint64
		if character < 0x80 {
			masks = d.ascii[int(character)*words : int(character)*words+words]
		} else if m, ok := d.other[character]; ok {
			masks = m
		} else {
			masks = d.zeros
		}
		// Global distance: the top row grows by one per text character.
		carryPositive, carryNegative := true, false
		for word := 0; word < words; word++ {
			verticalPositive, verticalNegative := positive[word], negative[word]
			equal := masks[word]
			vertical := equal | verticalNegative
			if carryNegative {
				equal |= 1
			}
			horizontal := (((equal & verticalPositive) + verticalPositive) ^ verticalPositive) | equal
			horizontalPositive := verticalNegative | ^(horizontal | verticalPositive)
			horizontalNegative := verticalPositive & horizontal
			high := uint64(1) << 63
			if word+1 == words {
				high = d.lastBit
			}
			outPositive := horizontalPositive&high != 0
			outNegative := horizontalNegative&high != 0
			horizontalPositive <<= 1
			if carryPositive {
				horizontalPositive |= 1
			}
			horizontalNegative <<= 1
			if carryNegative {
				horizontalNegative |= 1
			}
			positive[word] = horizontalNegative | ^(vertical | horizontalPositive)
			negative[word] = horizontalPositive & vertical
			carryPositive, carryNegative = outPositive, outNegative
		}
		if carryPositive {
			score++
		} else if carryNegative {
			score--
		}
	}
	return score
}

func precedingLiteral(tokens []sloppyPatternToken, boundary int) (int, bool) {
	for index := boundary - 1; index >= 0; index-- {
		if tokens[index].kind == sloppyTokenLiteral {
			return index, true
		}
	}
	return 0, false
}

func followingLiteral(tokens []sloppyPatternToken, boundary int) (int, bool) {
	for index := boundary; index < len(tokens); index++ {
		if tokens[index].kind == sloppyTokenLiteral {
			return index, true
		}
	}
	return 0, false
}

type sloppyMatchMode int

const (
	sloppyMatchRaw sloppyMatchMode = iota
	sloppyMatchNormalized
	sloppyMatchFuzzy
)

func trimASCIIStart(s string) string {
	i := 0
	for i < len(s) && isASCIISpaceByte(s[i]) {
		i++
	}
	return s[i:]
}

func startsInCommentOpener(content string, offset int) bool {
	tail := content[offset:]
	if !strings.HasPrefix(tail, "*") && !strings.HasPrefix(tail, "/") {
		return false
	}
	before := trimASCIIStart(content[strings.LastIndexByte(content[:offset], '\n')+1 : offset])
	if before == "" {
		return strings.HasPrefix(tail, "/*")
	}
	if !strings.HasPrefix(tail, "*") {
		return false
	}
	prefix, ok := strings.CutPrefix(before, "/")
	return ok && strings.Trim(prefix, "*") == ""
}

type sloppyCandidateResult struct {
	candidates []sloppyCandidate
	overflow   bool
}

type sloppySearch struct {
	content          string
	normalized       *sloppyNormalized
	pattern          *sloppyParsedPattern
	mode             sloppyMatchMode
	literalIndices   []int
	occurrences      map[int][]sloppyOccurrence
	allowPunctuation bool
	// strictBlocks holds the line after a block-range `…` to closesBlock.
	strictBlocks bool
	chosen       map[int]sloppyOccurrence
	candidates   []sloppyCandidate
	combinations int
	overflow     bool
}

func (s *sloppySearch) sourceStart(offset int) int {
	if s.mode == sloppyMatchRaw {
		return offset
	}
	return sloppySourceStart(s.normalized, offset, len(s.content))
}

func (s *sloppySearch) sourceEnd(offset int) int {
	if s.mode == sloppyMatchRaw {
		return offset
	}
	return sloppySourceEnd(s.normalized, offset, len(s.content))
}

// visibleSpan is the source range of an occurrence's text without
// surrounding whitespace.
func (s *sloppySearch) visibleSpan(occurrence sloppyOccurrence) (int, int) {
	if s.mode == sloppyMatchRaw {
		text := s.content[occurrence.start:occurrence.end]
		start := occurrence.end - len(strings.TrimLeftFunc(text, unicode.IsSpace))
		return start, occurrence.start + len(strings.TrimRightFunc(text, unicode.IsSpace))
	}
	return s.sourceStart(occurrence.start), s.sourceEnd(occurrence.end)
}

// closesBlock reports whether closer is the closing line a block range (first
// line, `…`, last line) asks for, given the occurrence chosen for its opener.
//
// The closing line starts its file line, ends it when it is the whole last
// line of the Find, and sits against the opening line as authored: same
// indentation when both were typed alike, otherwise deeper or shallower in the
// same direction, or at exactly the typed width.
func (s *sloppySearch) closesBlock(tokenIndex int, block sloppyBlockGap, opener, closer sloppyOccurrence) bool {
	content := s.content
	closerStart, closerEnd := s.visibleSpan(closer)
	closerLine := sloppyLineStart(content, closerStart)
	if strings.Trim(content[closerLine:closerStart], " \t") != "" {
		return false
	}
	token := s.pattern.tokens[tokenIndex]
	if token.kind != sloppyTokenLiteral {
		return true
	}
	endsFind := tokenIndex+1 == len(s.pattern.tokens) && !s.pattern.edgeGaps.trailing
	if endsFind && !strings.Contains(strings.TrimSpace(token.text), "\n") {
		lineEnd := len(content)
		if at := strings.IndexByte(content[closerEnd:], '\n'); at >= 0 {
			lineEnd = closerEnd + at
		}
		if strings.TrimSpace(content[closerEnd:lineEnd]) != "" {
			return false
		}
	}
	_, openerEnd := s.visibleSpan(opener)
	openerIndent := sloppyIndentWidth(content[sloppyLineStart(content, openerEnd):])
	closerIndent := closerStart - closerLine
	authored := cmpInt(block.closerIndent, block.openerIndent)
	return authored == cmpInt(closerIndent, openerIndent) ||
		(block.closerIndent > 0 && block.closerIndent == closerIndent)
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func (s *sloppySearch) visit(position int) {
	if s.overflow {
		return
	}
	if len(s.candidates) >= sloppyMaxCandidates || s.combinations >= sloppyMaxCombinations {
		s.overflow = true
		return
	}
	tokens := s.pattern.tokens
	if position == len(s.literalIndices) {
		if s.allowPunctuation {
			sum := 0
			for _, index := range s.literalIndices {
				sum += s.chosen[index].punctuationEdits
			}
			if sum > 1 {
				return
			}
		}
		s.combinations++
		first := s.chosen[s.literalIndices[0]]
		last := s.chosen[s.literalIndices[len(s.literalIndices)-1]]
		start := s.sourceStart(first.start)
		end := s.sourceEnd(last.end)
		captureCount := 0
		for _, token := range tokens {
			if token.kind == sloppyTokenGap {
				captureCount++
			}
		}
		captures := make([]string, captureCount)
		for tokenIndex, token := range tokens {
			if token.kind != sloppyTokenGap {
				continue
			}
			beforeIndex, okBefore := precedingLiteral(tokens, tokenIndex)
			afterIndex, okAfter := followingLiteral(tokens, tokenIndex+1)
			if !okBefore || !okAfter {
				return
			}
			captureStart := s.sourceEnd(s.chosen[beforeIndex].end)
			captureEnd := s.sourceStart(s.chosen[afterIndex].start)
			if captureEnd < captureStart {
				return
			}
			captures[token.captureIndex] = s.content[captureStart:captureEnd]
		}
		candidate := sloppyCandidate{start: start, end: end, captures: captures}
		for _, index := range s.literalIndices {
			candidate.tuple = append(candidate.tuple, s.chosen[index].start)
			if s.chosen[index].distance > 0 {
				candidate.fuzzy = true
			}
		}
		for _, existing := range s.candidates {
			if existing.start == candidate.start && existing.end == candidate.end &&
				equalStrings(existing.captures, candidate.captures) {
				return
			}
		}
		s.candidates = append(s.candidates, candidate)
		return
	}
	tokenIndex := s.literalIndices[position]
	hasPrevious := position > 0
	var previous sloppyOccurrence
	var gapTokens []sloppyPatternToken
	if hasPrevious {
		previousIndex := s.literalIndices[position-1]
		previous, hasPrevious = s.chosen[previousIndex]
		gapTokens = tokens[previousIndex+1 : tokenIndex]
	}
	hasGap, lineBounded := false, false
	var block *sloppyBlockGap
	for _, token := range gapTokens {
		if token.kind != sloppyTokenGap {
			continue
		}
		hasGap = true
		if token.lineBounded {
			lineBounded = true
		}
		if block == nil && token.block != nil {
			block = token.block
		}
	}
	for _, occurrence := range s.occurrences[tokenIndex] {
		if hasPrevious {
			if hasGap {
				if occurrence.start < previous.end {
					continue
				}
			} else if occurrence.start != previous.end {
				continue
			}
			if lineBounded {
				from, to := s.sourceEnd(previous.end), s.sourceStart(occurrence.start)
				if from <= to && strings.Contains(s.content[from:to], "\n") {
					continue
				}
			}
			if s.strictBlocks && block != nil && !s.closesBlock(tokenIndex, *block, previous, occurrence) {
				continue
			}
		}
		s.chosen[tokenIndex] = occurrence
		s.visit(position + 1)
		delete(s.chosen, tokenIndex)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func lessInts(a, b []int) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

// collectSloppyCandidates returns every way pattern matches content in mode.
// With strictBlocks, the line closing a block range must satisfy closesBlock.
func collectSloppyCandidates(content string, normalized *sloppyNormalized, pattern *sloppyParsedPattern, mode sloppyMatchMode, allowPunctuation, strictBlocks bool) sloppyCandidateResult {
	var literalIndices []int
	occurrences := map[int][]sloppyOccurrence{}
	for index, token := range pattern.tokens {
		if token.kind != sloppyTokenLiteral {
			continue
		}
		literalIndices = append(literalIndices, index)
		var values []sloppyOccurrence
		switch mode {
		case sloppyMatchRaw:
			values = sloppyExactOccurrences(content, token.text)
		case sloppyMatchNormalized:
			values = sloppyExactOccurrences(normalized.text, token.normalized)
		default:
			values = sloppyFuzzyOccurrences(normalized, content, token.normalized, strings.Count(token.text, "\n"), allowPunctuation)
		}
		if mode != sloppyMatchRaw {
			if rest, ok := strings.CutPrefix(trimASCIIStart(token.text), "*"); ok &&
				(strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, "\t")) {
				kept := values[:0]
				for _, occurrence := range values {
					if !startsInCommentOpener(content, sloppySourceStart(normalized, occurrence.start, len(content))) {
						kept = append(kept, occurrence)
					}
				}
				values = kept
			}
		}
		if len(values) == 0 {
			return sloppyCandidateResult{}
		}
		occurrences[index] = values
	}
	if len(literalIndices) == 0 {
		return sloppyCandidateResult{}
	}
	search := &sloppySearch{
		content:          content,
		normalized:       normalized,
		pattern:          pattern,
		mode:             mode,
		literalIndices:   literalIndices,
		occurrences:      occurrences,
		allowPunctuation: allowPunctuation,
		strictBlocks:     strictBlocks,
		chosen:           map[int]sloppyOccurrence{},
	}
	search.visit(0)
	sort.SliceStable(search.candidates, func(i, j int) bool {
		left, right := search.candidates[i], search.candidates[j]
		if left.start != right.start {
			return left.start < right.start
		}
		if left.end != right.end {
			return left.end < right.end
		}
		return lessInts(left.tuple, right.tuple)
	})
	// For each opening, retain the nearest closing span and all distinct
	// captures at that span.
	kept := search.candidates[:0]
	nearestStart, nearestEnd, hasNearest := 0, 0, false
	for _, candidate := range search.candidates {
		if hasNearest && candidate.start == nearestStart {
			if candidate.end == nearestEnd {
				kept = append(kept, candidate)
			}
			continue
		}
		nearestStart, nearestEnd, hasNearest = candidate.start, candidate.end, true
		kept = append(kept, candidate)
	}
	return sloppyCandidateResult{candidates: kept, overflow: search.overflow}
}

func sloppyLineNumberAt(content string, offset int) int {
	return strings.Count(content[:min(offset, len(content))], "\n") + 1
}

func sloppyNumberedPreview(content string, offset int) string {
	lines := strings.Split(content, "\n")
	anchor := sloppyLineNumberAt(content, min(offset, len(content))) - 1
	start := max(anchor-4, 0)
	if len(lines)-start < 10 {
		start = max(len(lines)-10, 0)
	}
	var out []string
	for index := start; index < len(lines) && index < start+10; index++ {
		out = append(out, fmt.Sprintf("%d: %s", index+1, lines[index]))
	}
	return strings.Join(out, "\n")
}

func sloppyDisplayFragment(text string) string {
	if strings.Contains(text, "\n") && strings.Count(text, "\n")+1 <= 8 {
		return "\n" + sloppyDefuseRowStartHeaders(text)
	}
	compact := strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(compact) > 80 {
		compact = string([]rune(compact)[:77]) + "…"
	}
	return jsonQuote(compact)
}

type sloppyLiteral struct{ text, normalized string }

func sloppyNoMatchError(haystack *sloppyHaystack, pattern *sloppyParsedPattern, operation *sloppyOperation, opNum int, path string) *hashline.EditError {
	content := haystack.content
	normalized := haystack.norm()
	var literals []sloppyLiteral
	hasBlock := false
	for _, token := range pattern.tokens {
		if token.kind == sloppyTokenLiteral {
			literals = append(literals, sloppyLiteral{token.text, token.normalized})
		} else if token.block != nil {
			hasBlock = true
		}
	}
	if len(literals) == 0 {
		literals = append(literals, sloppyLiteral{operation.patternText, operation.patternText})
	}
	// A fragment keeps the newline joining it to a `…`; never show it.
	shown := func(text string) string { return sloppyDisplayFragment(strings.Trim(text, "\n\r")) }
	found := make([][]sloppyOccurrence, len(literals))
	for i, literal := range literals {
		found[i] = sloppyExactOccurrences(normalized.text, literal.normalized)
	}
	// Name the fragment that fails: the first one the file lacks, else the
	// first one that never follows the fragment before it, else the last one,
	// which the matcher would not take as the span's end.
	index := -1
	failed := ""
	for i, occurrences := range found {
		if len(occurrences) == 0 {
			index, failed = i, "has 0 occurrences"
			break
		}
	}
	if index < 0 {
		floor := 0
		stuck := -1
		for i, occurrences := range found {
			var next *sloppyOccurrence
			for j := range occurrences {
				if occurrences[j].start >= floor {
					next = &occurrences[j]
					break
				}
			}
			if next == nil {
				stuck = i
				break
			}
			floor = next.end
		}
		last := len(literals) - 1
		switch {
		case stuck > 0:
			index, failed = stuck, "never follows "+shown(literals[stuck-1].text)
		case stuck == 0:
			index, failed = 0, "could not align"
		case len(literals) == 1:
			index, failed = 0, "could not align"
		case hasBlock:
			repeats := ""
			if count := len(found[last]); count != 1 {
				repeats = fmt.Sprintf(", and its %d occurrences leave the range's end open", count)
			}
			index = last
			failed = fmt.Sprintf("could not align: after %s, it is never the whole line closing the block that line opens%s", shown(literals[0].text), repeats)
		default:
			index = last
			failed = "could not align: every fragment occurs in order, but not as one span the old side describes (a … inside a line never crosses lines)"
		}
	}
	literal := literals[index]
	occurrences := found[0]
	if len(found[index]) == 0 {
		occurrences = found[index]
	}
	reason := fmt.Sprintf("Failed fragment: %s %s.", shown(literal.text), failed)
	var first string
	if operation.all {
		first = fmt.Sprintf("Operation %d (@@:repn) found 0 matches in %s. %s", opNum, path, reason)
	} else {
		first = fmt.Sprintf("Operation %d did not match %s. %s", opNum, path, reason)
	}
	if haystack.quick {
		return hashline.MatchError(first)
	}
	// Scores every line of the file: only for failures someone reads.
	closestText, closestOffset, closestScore := sloppyClosestFragment(content, literal.normalized)
	offset := closestOffset
	if len(occurrences) > 0 {
		offset = sloppySourceStart(normalized, occurrences[0].start, 0)
	}
	var correction string
	if len(occurrences) == 0 && closestScore < 0.35 && closestText != "" {
		corrected := strings.Replace(operation.patternText, literal.text, closestText, 1)
		correction = "Copy-ready corrected operation:\n" + sloppyOperationPayload(*operation, path, operation.all, &corrected)
	} else {
		correction = "No copy-ready correction — the closest current text is only a fuzzy match. Re-read the region above and rebuild the old side from the exact current text."
	}
	return hashline.MatchError(fmt.Sprintf(
		"%s\nCurrent file content near the closest match (no re-read needed):\n%s\n%s",
		first, sloppyNumberedPreview(content, offset), correction))
}

func sloppyClosestFragment(content, pattern string) (string, int, float64) {
	patternChars := []rune(pattern)
	patternDistance := newSloppyPatternDistance(patternChars)
	score := func(candidate string) float64 {
		chars := []rune(candidate)
		denominator := max(len(patternChars), len(chars), 1)
		return float64(patternDistance.distance(chars)) / float64(denominator)
	}
	type rankedLine struct {
		line       string
		offset     int
		normalized sloppyNormalized
		score      float64
	}
	var ranked []rankedLine
	offset := 0
	for _, line := range strings.Split(content, "\n") {
		normalized := normalizeSloppyText(line)
		if normalized.text != "" {
			ranked = append(ranked, rankedLine{line, offset, normalized, score(normalized.text)})
			sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].score < ranked[j].score })
			if len(ranked) > 3 {
				ranked = ranked[:3]
			}
		}
		offset += len(line) + 1
	}
	if len(ranked) == 0 {
		return pattern, 0, 1.0
	}
	bestText, bestOffset, bestScore := ranked[0].line, ranked[0].offset, ranked[0].score
	if len(pattern) <= 160 {
		for _, entry := range ranked {
			text := entry.normalized.text
			width := min(len(pattern), len(text))
			var starts []int
			for index := range text {
				starts = append(starts, index)
			}
			// The tail window only adds coverage when it lands on a char boundary.
			if tail := len(text) - width; isCharBoundary(text, tail) {
				starts = append(starts, tail)
			}
			for _, start := range starts {
				end := start + width
				if end > len(text) || !isCharBoundary(text, end) {
					continue
				}
				candidateScore := score(text[start:end])
				if candidateScore >= bestScore {
					continue
				}
				rawStart := sloppySourceStart(&entry.normalized, start, 0)
				rawEnd := sloppySourceEnd(&entry.normalized, end, len(entry.line))
				if rawEnd < rawStart {
					continue
				}
				bestText, bestOffset, bestScore = entry.line[rawStart:rawEnd], entry.offset+rawStart, candidateScore
			}
		}
	}
	return bestText, bestOffset, bestScore
}

func sloppySameRewriteForAll(operation *sloppyOperation, candidates []sloppyCandidate) bool {
	if operation.isInsert {
		return false
	}
	gaps := strings.Count(operation.rewriteText, sloppyGapMarker)
	for index := 0; index < min(gaps, len(candidates[0].captures)); index++ {
		for _, candidate := range candidates {
			if candidate.captures[index] != candidates[0].captures[index] {
				return false
			}
		}
	}
	return true
}

// sloppyRetainWholeWords: for a @@:repn whose old side is one bare identifier,
// drop the matches inside a longer identifier (`id` in `width`), even if those
// were the only hits.
func sloppyRetainWholeWords(content, find string, candidates []sloppyCandidate) []sloppyCandidate {
	trimmed := strings.TrimSpace(find)
	if trimmed == "" {
		return candidates
	}
	for i, r := range trimmed {
		if i == 0 {
			if !(isRustAlphabetic(r) || r == '_' || r == '$') {
				return candidates
			}
			continue
		}
		if !isSloppyWordRune(r) {
			return candidates
		}
	}
	kept := candidates[:0]
	for _, candidate := range candidates {
		matched := content[candidate.start:candidate.end]
		start := candidate.end - len(strings.TrimLeftFunc(matched, unicode.IsSpace))
		end := candidate.start + len(strings.TrimRightFunc(matched, unicode.IsSpace))
		before, _ := utf8.DecodeLastRuneInString(content[:start])
		after, _ := utf8.DecodeRuneInString(content[end:])
		if (start > 0 && isSloppyWordRune(before)) || (end < len(content) && isSloppyWordRune(after)) {
			continue
		}
		kept = append(kept, candidate)
	}
	return kept
}

func literalCandidate(start, end int) sloppyCandidate {
	return sloppyCandidate{start: start, end: end}
}

func sloppyLocate(haystack *sloppyHaystack, pattern *sloppyParsedPattern, operation *sloppyOperation, opNum int, path string) ([]sloppyCandidate, *hashline.EditError) {
	content := haystack.content
	old := operation.patternText
	if strings.TrimSpace(old) == "" {
		// Match whole blank rows, never zero-width positions within visible lines.
		var candidates []sloppyCandidate
		try := func(start int) {
			if start < len(content) && strings.HasPrefix(content[start:], old) &&
				(start+len(old) == len(content) || content[start+len(old)] == '\n') {
				candidates = append(candidates, literalCandidate(start, start+len(old)))
			}
		}
		try(0)
		for at := 0; at < len(content); at++ {
			if content[at] == '\n' {
				try(at + 1)
			}
		}
		if len(candidates) == 0 {
			return nil, hashline.MatchError(fmt.Sprintf("Operation %d found 0 matching blank rows in %s.", opNum, path))
		}
		return sloppyResolveCandidates(haystack, pattern, operation, opNum, path, candidates)
	}
	if operation.all && !strings.Contains(old, sloppyGapMarker) {
		var candidates []sloppyCandidate
		for from := 0; ; {
			at := strings.Index(content[from:], old)
			if at < 0 {
				break
			}
			candidates = append(candidates, literalCandidate(from+at, from+at+len(old)))
			from += at + len(old)
		}
		if len(candidates) > 0 {
			return sloppyResolveCandidates(haystack, pattern, operation, opNum, path, candidates)
		}
	}
	normalized := haystack.norm()
	tooBroad := func() *hashline.EditError {
		return hashline.MatchError(fmt.Sprintf("Operation %d pattern is too broad; add another distinctive %s fragment.", opNum, sloppyGapMarker))
	}
	hasBlock := false
	for _, token := range pattern.tokens {
		if token.kind == sloppyTokenGap && token.block != nil {
			hasBlock = true
		}
	}
	var result sloppyCandidateResult
	// A three-line range names its closing line. Never turn it back into an
	// unrestricted gap after the closing-line checks reject every match,
	// unless that line is distinctive text the file holds once.
	tokens := pattern.tokens
	shortBlock := hasBlock && len(tokens) == 3 &&
		tokens[0].kind == sloppyTokenLiteral && tokens[1].kind == sloppyTokenGap && tokens[2].kind == sloppyTokenLiteral &&
		!pattern.edgeGaps.leading && !pattern.edgeGaps.trailing &&
		!strings.Contains(strings.TrimSpace(tokens[0].text), "\n") &&
		!strings.Contains(strings.TrimSpace(tokens[2].text), "\n")
	uniqueCloser := false
	if shortBlock && len(tokens) > 0 && tokens[len(tokens)-1].kind == sloppyTokenLiteral {
		closer := tokens[len(tokens)-1].normalized
		uniqueCloser = len(closer) >= 8 && sloppyVisibleIdentifier(closer) &&
			len(sloppyExactOccurrences(normalized.text, closer)) == 1
	}
	for _, strictBlocks := range []bool{true, false} {
		if strictBlocks && !hasBlock {
			continue
		}
		collect := func(mode sloppyMatchMode, allowPunctuation bool) sloppyCandidateResult {
			return collectSloppyCandidates(content, normalized, pattern, mode, allowPunctuation, strictBlocks)
		}
		raw := collect(sloppyMatchRaw, false)
		if raw.overflow {
			return nil, tooBroad()
		}
		if len(raw.candidates) == 0 && !shortBlock && pattern.hasLiteralFallback {
			exact := sloppyExactOccurrences(normalized.text, pattern.literalFallback)
			if len(exact) > 0 && (operation.all || len(exact) == 1) {
				candidates := make([]sloppyCandidate, 0, len(exact))
				for _, occurrence := range exact {
					candidates = append(candidates, sloppyCandidate{
						start:       sloppySourceStart(normalized, occurrence.start, 0),
						end:         sloppySourceEnd(normalized, occurrence.end, len(content)),
						tuple:       []int{occurrence.start},
						literalGaps: true,
					})
				}
				return sloppyResolveCandidates(haystack, pattern, operation, opNum, path, candidates)
			}
		}
		if len(raw.candidates) == 0 {
			result = collect(sloppyMatchNormalized, false)
		} else {
			result = raw
		}
		if len(result.candidates) == 0 && !result.overflow {
			result = collect(sloppyMatchFuzzy, false)
			if len(result.candidates) == 0 && !result.overflow && !operation.all {
				punctuation := collect(sloppyMatchFuzzy, true)
				if !punctuation.overflow && len(punctuation.candidates) == 1 {
					result = punctuation
				}
			}
		}
		if result.overflow {
			return nil, tooBroad()
		}
		if (shortBlock && !uniqueCloser) || len(result.candidates) > 0 {
			break
		}
	}
	return sloppyResolveCandidates(haystack, pattern, operation, opNum, path, result.candidates)
}

// sloppyLineStart is the start of the line holding offset.
func sloppyLineStart(content string, offset int) int {
	return strings.LastIndexByte(content[:offset], '\n') + 1
}

// sloppyIndentation is the leading blanks of text's first line.
func sloppyIndentation(text string) string {
	return text[:len(text)-len(trimIndent(text))]
}

// sloppyCoversWholeLines reports whether start..end spans whole lines: only
// blanks share its first line before it and its last line after it.
func sloppyCoversWholeLines(content string, start, end int) bool {
	after := ""
	if !(end > start && strings.HasSuffix(content[:end], "\n")) {
		lineEnd := len(content)
		if at := strings.IndexByte(content[end:], '\n'); at >= 0 {
			lineEnd = end + at
		}
		after = content[end:lineEnd]
	}
	return strings.TrimSpace(content[sloppyLineStart(content, start):start]) == "" && strings.TrimSpace(after) == ""
}

// sloppyPreferredCandidate is the one match among several that find states as
// typed: the only one spanning whole lines, else the only one (of the
// whole-line matches, when there are any) at the indentation find was typed
// with.
func sloppyPreferredCandidate(content, find string, candidates []sloppyCandidate) (sloppyCandidate, bool) {
	var whole []sloppyCandidate
	for _, candidate := range candidates {
		if sloppyCoversWholeLines(content, candidate.start, candidate.end) {
			whole = append(whole, candidate)
		}
	}
	if len(whole) == 1 {
		return whole[0], true
	}
	pool := whole
	if len(whole) == 0 {
		pool = candidates
	}
	typed := sloppyIndentation(find)
	var sameDepth []sloppyCandidate
	for _, candidate := range pool {
		if sloppyIndentation(content[sloppyLineStart(content, candidate.start):]) == typed {
			sameDepth = append(sameDepth, candidate)
		}
	}
	if len(sameDepth) == 1 {
		return sameDepth[0], true
	}
	return sloppyCandidate{}, false
}

func sloppyResolveCandidates(haystack *sloppyHaystack, pattern *sloppyParsedPattern, operation *sloppyOperation, opNum int, path string, candidates []sloppyCandidate) ([]sloppyCandidate, *hashline.EditError) {
	content := haystack.content
	located := len(candidates)
	kept := make([]sloppyCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		overlaps := false
		for _, written := range haystack.written {
			if candidate.start < written.end && candidate.end > written.start {
				overlaps = true
				break
			}
		}
		if !overlaps {
			kept = append(kept, candidate)
		}
	}
	candidates = kept
	if located > 0 && len(candidates) == 0 {
		return nil, hashline.MatchError(fmt.Sprintf(
			"Operation %d matches only text an earlier operation of this call wrote, and every operation matches the original file. Combine the overlapping operations into one, or send this one in a separate call.", opNum))
	}
	if operation.all {
		candidates = sloppyRetainWholeWords(content, operation.patternText, candidates)
		if len(candidates) > 0 {
			return candidates, nil
		}
	}
	if len(candidates) == 1 {
		return candidates, nil
	}
	if len(candidates) > 1 && strings.TrimSpace(operation.patternText) != "" {
		if chosen, ok := sloppyPreferredCandidate(content, operation.patternText, candidates); ok {
			return []sloppyCandidate{chosen}, nil
		}
	}
	if len(candidates) == 0 {
		return nil, sloppyNoMatchError(haystack, pattern, operation, opNum, path)
	}
	var retries []string
	for index, candidate := range candidates {
		if index >= 2 {
			break
		}
		// Matches are substrings: name the longer line a Find covers only part
		// of, or two nearby matches read as the same line.
		lineStart := sloppyLineStart(content, candidate.start)
		lineEnd := len(content)
		if at := strings.IndexByte(content[candidate.end:], '\n'); at >= 0 {
			lineEnd = candidate.end + at
		}
		part := ""
		if !sloppyCoversWholeLines(content, candidate.start, candidate.end) {
			part = fmt.Sprintf(" (part of the line %s)", sloppyDisplayFragment(strings.TrimRight(content[lineStart:lineEnd], "\r")))
		}
		retries = append(retries, fmt.Sprintf("Near line %d%s:\n%s",
			sloppyLineNumberAt(content, candidate.start), part, sloppyNumberedPreview(content, candidate.start)))
	}
	allRetry := ""
	if sloppySameRewriteForAll(operation, candidates) {
		allRetry = "\n\nAll candidates receive the same rewrite; retry every match:\n" +
			sloppyOperationPayload(*operation, path, true, nil)
	}
	return nil, hashline.MatchError(fmt.Sprintf(
		"Operation %d is ambiguous: %d ordered tuples match.\n\nAdd context that only the intended match has. Current matches:\n\n%s%s",
		opNum, len(candidates), strings.Join(retries, "\n\n"), allRetry))
}

// sloppyStripEdgeGaps drops replacement ellipses that re-emit the old side's
// open edges. An edge gap captured nothing, so re-emitting it writes nothing;
// a whole-line edge `…` takes the newline joining it to the rest of the
// rewrite with it. The leading edge is positional; the trailing one is only
// claimed by an ellipsis left over after the inner captures.
func sloppyStripEdgeGaps(rewrite string, edges sloppyEdgeGaps, inner int) string {
	gap := sloppyGapMarker
	// A rewrite that is nothing but edge ellipses is context elision, not a
	// deletion; leave it for the renderer to reject.
	keep := func(stripped, current string) string {
		if strings.TrimSpace(stripped) == "" {
			return current
		}
		return stripped
	}
	text := rewrite
	if edges.leading {
		at := len(text) - len(strings.TrimLeftFunc(text, unicode.IsSpace))
		if strings.HasPrefix(text[at:], gap) {
			after := at + len(gap)
			lineEnd := len(text)
			if offset := strings.IndexByte(text[after:], '\n'); offset >= 0 {
				lineEnd = after + offset
			}
			var stripped string
			if strings.TrimSpace(text[after:lineEnd]) == "" {
				lineStart := strings.LastIndexByte(text[:at], '\n') + 1
				stripped = text[:lineStart] + text[min(lineEnd+1, len(text)):]
			} else {
				stripped = text[:at] + text[after:]
			}
			text = keep(stripped, text)
		}
	}
	if edges.trailing && strings.Count(text, gap) > inner {
		end := len(strings.TrimRightFunc(text, unicode.IsSpace))
		if strings.HasSuffix(text[:end], gap) {
			at := end - len(gap)
			lineStart := strings.LastIndexByte(text[:at], '\n') + 1
			cut := at
			if strings.TrimSpace(text[lineStart:at]) == "" {
				cut = lineStart
				if rest, ok := strings.CutSuffix(text[:lineStart], "\n"); ok {
					cut = len(strings.TrimSuffix(rest, "\r"))
				}
			}
			text = keep(text[:cut], text)
		}
	}
	return text
}

func sloppyRenderRewrite(rewrite string, captures []string, edges sloppyEdgeGaps, opNum int) (string, *hashline.EditError) {
	gap := sloppyGapMarker
	rewrite = sloppyStripEdgeGaps(rewrite, edges, len(captures))
	var rendered strings.Builder
	marker := 0
	for index := 0; index < len(rewrite); {
		if strings.HasPrefix(rewrite[index:], gap) {
			lineStart := strings.LastIndexByte(rewrite[:index], '\n') + 1
			lineEnd := len(rewrite)
			if at := strings.IndexByte(rewrite[index+len(gap):], '\n'); at >= 0 {
				lineEnd = index + len(gap) + at
			}
			line := rewrite[lineStart:lineEnd]
			if marker >= len(captures) {
				if strings.TrimSpace(line) == gap {
					return "", hashline.MatchError(fmt.Sprintf(
						"Operation %d: the new side has a whole-line %s with no old-side gap to re-emit. Spell out the elided lines or include a matching gap on the old side.", opNum, gap))
				}
				rendered.WriteString(gap)
			} else {
				capture := captures[marker]
				openEnded := strings.TrimSpace(line) == gap || strings.TrimSpace(rewrite[index+len(gap):lineEnd]) == ""
				if strings.Contains(capture, "\n") && !openEnded {
					rendered.WriteString(gap)
				} else {
					rendered.WriteString(capture)
					marker++
				}
			}
			index += len(gap)
			continue
		}
		_, width := utf8.DecodeRuneInString(rewrite[index:])
		rendered.WriteString(rewrite[index : index+width])
		index += width
	}
	return rendered.String(), nil
}

func isBlankIndent(s string) bool { return strings.Trim(s, " \t") == "" }

func startsWithIndent(s string) bool {
	return strings.HasPrefix(s, " ") || strings.HasPrefix(s, "\t")
}

func sloppyFullLineDeletion(content string, start, end int) (int, int) {
	lineStart := sloppyLineStart(content, start)
	newline := -1
	lineEnd := len(content)
	if at := strings.IndexByte(content[end:], '\n'); at >= 0 {
		newline = end + at
		lineEnd = newline
	}
	if !isBlankIndent(content[lineStart:start]) || !isBlankIndent(content[end:lineEnd]) {
		return start, end
	}
	if newline >= 0 {
		return lineStart, newline + 1
	}
	return lineStart, lineEnd
}

// sloppyNoopTally records one apply's no-op in the store at most once,
// however many of its operations are rejected as no-ops, so a payload never
// counts as a repeat of itself. A preview only reads the count a real apply
// would record.
type sloppyNoopTally struct {
	store     *hashline.Store
	canonical string
	payload   uint64
	pass      sloppyApplyPass
	recorded  bool
	count     uint32
	escalated bool
}

func (t *sloppyNoopTally) record() (uint32, bool) {
	if !t.recorded {
		t.recorded = true
		t.count, t.escalated = 1, false
		if t.store != nil {
			if t.pass == sloppyApplyStage {
				t.count, t.escalated = t.store.RecordNoop(t.canonical, t.payload)
			} else {
				t.count, t.escalated = t.store.PeekNoop(t.canonical, t.payload)
			}
		}
	}
	return t.count, t.escalated
}

type sloppyNoopPreview struct {
	content string
	offset  int
}

func sloppyNoOpError(path string, noop *sloppyNoopTally, opNum int, preview *sloppyNoopPreview, matchCount int) *hashline.EditError {
	count, escalated := noop.record()
	var base string
	switch {
	case escalated:
		base = fmt.Sprintf("STOP: identical no-op repeated %d times for %s. Re-read current code and send a changed payload, or move on.", count, path)
	case opNum > 0 && matchCount > 0:
		base = fmt.Sprintf("Operation %d (@@:repn) matched %d occurrences but all make no change to %s.", opNum, matchCount, path)
	case opNum > 0:
		base = fmt.Sprintf("Operation %d makes no change to %s.", opNum, path)
	default:
		base = fmt.Sprintf("Edits to %s made no change.", path)
	}
	grounding := ""
	if preview != nil && !noop.pass.streaming() {
		grounding = "\nYour rewrite normalized to text identical to these lines. Indentation-only changes are applied verbatim; adjust the authored @@:rep if another whitespace change was intended.\nCurrent file content near the closest match (no re-read needed):\n" +
			sloppyNumberedPreview(preview.content, preview.offset)
	}
	return hashline.RejectedError(hashline.RejectionNoChange, base+grounding)
}

// sloppyReconcileOverlap returns one edit standing for two overlapping ones,
// when they are compatible: they project to the same text, or (with absorb)
// one is a deletion and the other an edit inside it, which then replaces the
// deleted span.
func sloppyReconcileOverlap(content string, left, right sloppyPlannedEdit, absorb bool) (sloppyPlannedEdit, bool) {
	start := min(left.start, right.start)
	end := max(left.end, right.end)
	container := func(outer, inner sloppyPlannedEdit) (sloppyPlannedEdit, bool) {
		if !(outer.replacement == "" && inner.replacement != "" && inner.start >= outer.start && inner.end <= outer.end) {
			return sloppyPlannedEdit{}, false
		}
		replacement := inner.replacement
		if outer.end >= 1 && outer.end <= len(content) && content[outer.end-1] == '\n' && !strings.HasSuffix(replacement, "\n") {
			replacement += "\n"
		}
		return sloppyPlannedEdit{start: outer.start, end: outer.end, replacement: replacement, opNum: inner.opNum}, true
	}
	if absorb {
		if result, ok := container(left, right); ok {
			return result, true
		}
		if result, ok := container(right, left); ok {
			return result, true
		}
	}
	project := func(edit sloppyPlannedEdit) string {
		return content[start:edit.start] + edit.replacement + content[edit.end:end]
	}
	if project(left) == project(right) {
		return sloppyPlannedEdit{start: start, end: end, replacement: project(left), opNum: left.opNum}, true
	}
	return sloppyPlannedEdit{}, false
}

// sloppyInsertionOffset is where lines land beside candidate's match: at the
// start of its first line, or at the end of its last line, ahead of that
// line's newline so the file keeps its EOF convention.
func sloppyInsertionOffset(content string, candidate sloppyCandidate, at sloppyPlacement) int {
	if at == sloppyPlacementBefore {
		return sloppyLineStart(content, candidate.start)
	}
	end := candidate.end
	if end > 0 && content[end-1] == '\n' {
		return end - 1
	}
	if idx := strings.IndexByte(content[end:], '\n'); idx >= 0 {
		return end + idx
	}
	return len(content)
}

type sloppyNumbered struct {
	opNum int
	text  string
}

type sloppyNumberedError struct {
	opNum int
	err   *hashline.EditError
}

// sloppyPlan holds edits and advisories from locating operations against one
// base text.
type sloppyPlan struct {
	edits []sloppyPlannedEdit
	notes []sloppyNumbered
	// lastMatch is the match start of the last located candidate.
	lastMatch int
	// rejected are failures of the operations that did not plan.
	rejected []sloppyNumberedError
	// applied are operations the file already shows applied.
	applied []sloppyNumbered
}

// sloppyAlreadyApplied says why the file already shows operation's edit: its
// Find is gone and its Replace occurs once, the way a re-sent edit that landed
// before leaves it. Empty when the Replace is too short or generic to tell.
func sloppyAlreadyApplied(haystack *sloppyHaystack, operation *sloppyOperation, opNum int, path string) (string, bool) {
	if operation.isInsert || operation.all || operation.delete ||
		strings.Contains(operation.patternText, sloppyGapMarker) || strings.Contains(operation.rewriteText, sloppyGapMarker) {
		return "", false
	}
	normalized := haystack.norm()
	replacement := normalizeSloppyText(operation.rewriteText).text
	find := normalizeSloppyText(operation.patternText).text
	if len(replacement) < 12 || !sloppyVisibleIdentifier(replacement) || strings.Contains(find, replacement) ||
		len(sloppyExactOccurrences(normalized.text, find)) > 0 {
		return "", false
	}
	occurrences := sloppyExactOccurrences(normalized.text, replacement)
	if len(occurrences) != 1 {
		return "", false
	}
	line := sloppyLineNumberAt(haystack.content, sloppySourceStart(normalized, occurrences[0].start, 0))
	return fmt.Sprintf("Operation %d is already applied: its old text is not in %s, and its new text is, at line %d. Nothing changed for it.", opNum, path, line), true
}

// sloppyPlanOperations locates the operations at indices against content and
// plans their edits. An operation that fails to locate, render, or change
// content is rejected alone.
func sloppyPlanOperations(content string, operations []sloppyOperation, indices []int, path string, noop *sloppyNoopTally, written []sloppyRange) *sloppyPlan {
	haystack := &sloppyHaystack{content: content, quick: noop.pass.streaming(), written: written}
	plan := &sloppyPlan{}
	for _, index := range indices {
		number := index + 1
		operation := operations[index]
		pattern, candidates, err := sloppyLocateOperation(haystack, &operation, number, path)
		// A diff-shaped operation whose prefixed rows the file does not hold
		// exactly may have its `-`/`+`/` ` prefixes stripped.
		exact := err == nil
		if exact {
			for _, candidate := range candidates {
				if candidate.fuzzy {
					exact = false
					break
				}
			}
		}
		if !exact {
			if unprefixed, ok := sloppyDiffUnprefixed(&operation); ok {
				if p, c, e := sloppyLocateOperation(haystack, &unprefixed, number, path); e == nil {
					operation, pattern, candidates, err = unprefixed, p, c, nil
				}
			}
		}
		if err != nil {
			if message, ok := sloppyAlreadyApplied(haystack, &operation, number, path); ok {
				plan.applied = append(plan.applied, sloppyNumbered{number, message})
			} else {
				plan.rejected = append(plan.rejected, sloppyNumberedError{number, err})
			}
			continue
		}
		edits, lastMatch := len(plan.edits), plan.lastMatch
		if planErr := sloppyPlanOperation(haystack, index, &operation, &pattern, candidates, path, noop, plan); planErr != nil {
			plan.edits = plan.edits[:edits]
			plan.lastMatch = lastMatch
			plan.rejected = append(plan.rejected, sloppyNumberedError{number, planErr})
		}
	}
	return plan
}

// sloppyLocateOperation parses operation's Find and locates it in haystack.
func sloppyLocateOperation(haystack *sloppyHaystack, operation *sloppyOperation, number int, path string) (sloppyParsedPattern, []sloppyCandidate, *hashline.EditError) {
	if pattern, candidates, err, ok := sloppyVerbatimEllipses(haystack, operation, number, path); ok {
		return pattern, candidates, err
	}
	pattern, err := parseSloppyPattern(operation.patternText, number)
	if err != nil {
		return sloppyParsedPattern{}, nil, err
	}
	candidates, err := sloppyLocate(haystack, &pattern, operation, number, path)
	if err != nil {
		return sloppyParsedPattern{}, nil, err
	}
	return pattern, candidates, nil
}

// sloppyDiffUnprefixed returns operation without unified-diff row prefixes,
// when it is shaped like a diff hunk: every Find row starts with `-` or a
// space, every replacement row with `+` or a space (blank rows aside), and
// some row carries a `-` or `+`.
func sloppyDiffUnprefixed(operation *sloppyOperation) (sloppyOperation, bool) {
	if operation.isInsert {
		return sloppyOperation{}, false
	}
	// shaped reports whether every row of text is prefixed by marker or a
	// space (ok), and whether some row carries marker.
	shaped := func(text string, marker byte) (marked, ok bool) {
		for _, row := range strings.Split(text, "\n") {
			if row == "" || row[0] == ' ' {
				continue
			}
			if row[0] != marker {
				return false, false
			}
			marked = true
		}
		return marked, true
	}
	findMarked, ok := shaped(operation.patternText, '-')
	if !ok {
		return sloppyOperation{}, false
	}
	rewriteMarked := false
	if !operation.delete {
		if rewriteMarked, ok = shaped(operation.rewriteText, '+'); !ok {
			return sloppyOperation{}, false
		}
	}
	if !findMarked && !rewriteMarked {
		return sloppyOperation{}, false
	}
	strip := func(text string) string {
		rows := strings.Split(text, "\n")
		for i, row := range rows {
			if row != "" {
				rows[i] = row[1:]
			}
		}
		return strings.Join(rows, "\n")
	}
	patternText := strip(operation.patternText)
	if strings.TrimSpace(patternText) == "" {
		return sloppyOperation{}, false
	}
	rewrite := ""
	if !operation.delete {
		rewrite = strip(operation.rewriteText)
	}
	return sloppyOperation{patternText: patternText, rewriteText: rewrite, all: operation.all, delete: operation.delete}, true
}

// sloppyVerbatimEllipses: a Find whose `…` the file holds verbatim (prose
// ellipses, a CJK `……`) quotes them: it matches literally, and `@@:rep`
// ellipses stay literal. Not handled when the Find has no `…`, has a
// whole-line `…` row (always an omission), or its text is not in the file as
// typed.
func sloppyVerbatimEllipses(haystack *sloppyHaystack, operation *sloppyOperation, opNum int, path string) (sloppyParsedPattern, []sloppyCandidate, *hashline.EditError, bool) {
	old := operation.patternText
	if !strings.Contains(old, sloppyGapMarker) {
		return sloppyParsedPattern{}, nil, nil, false
	}
	for _, line := range rustLines(old) {
		if strings.Contains(line, sloppyGapMarker) && strings.TrimLeft(strings.TrimSpace(line), sloppyGapMarker) == "" {
			return sloppyParsedPattern{}, nil, nil, false
		}
	}
	occurrences := sloppyExactOccurrences(haystack.content, old)
	if len(occurrences) == 0 {
		return sloppyParsedPattern{}, nil, nil, false
	}
	pattern := sloppyLiteralPattern(old)
	candidates := make([]sloppyCandidate, 0, len(occurrences))
	for _, occurrence := range occurrences {
		candidates = append(candidates, sloppyCandidate{
			start: occurrence.start, end: occurrence.end, tuple: []int{occurrence.start}, literalGaps: true,
		})
	}
	resolved, err := sloppyResolveCandidates(haystack, &pattern, operation, opNum, path, candidates)
	return pattern, resolved, err, true
}

// sloppyPlanOperation plans the edits of the located operation at index into
// plan. On error, plan may hold part of its edits, which the caller drops.
func sloppyPlanOperation(haystack *sloppyHaystack, index int, operation *sloppyOperation, pattern *sloppyParsedPattern, candidates []sloppyCandidate, path string, noop *sloppyNoopTally, plan *sloppyPlan) *hashline.EditError {
	content := haystack.content
	number := index + 1
	if operation.all {
		sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].start > candidates[j].start })
	}
	if operation.isInsert {
		body := strings.TrimSuffix(operation.rewriteText, "\n")
		for _, candidate := range candidates {
			offset := sloppyInsertionOffset(content, candidate, operation.placement)
			replacement := "\n" + body
			if operation.placement == sloppyPlacementBefore {
				replacement = body + "\n"
			}
			plan.edits = append(plan.edits, sloppyPlannedEdit{start: offset, end: offset, replacement: replacement, opNum: number})
			plan.lastMatch = candidate.start
		}
	} else {
		text := operation.rewriteText
		changes := 0
		deletedLines := 0
		// Lines a deletion cut inside, keeping the rest of them.
		var trimmedLines []string
		// Lines a replacement rewrote only part of.
		var partialLines []string
		// A rewrite restating its Find asks for no change: a lenient match
		// must not be rewritten to the Find's spelling.
		restates := !operation.delete && text == operation.patternText
		for _, candidate := range candidates {
			replacement := text
			if !candidate.literalGaps && strings.Contains(text, sloppyGapMarker) {
				rendered, err := sloppyRenderRewrite(text, candidate.captures, pattern.edgeGaps, number)
				if err != nil {
					return err
				}
				replacement = rendered
			}
			start, end := candidate.start, candidate.end
			if operation.delete {
				start, end = sloppyFullLineDeletion(content, candidate.start, candidate.end)
			} else if startsWithIndent(replacement) && !pattern.edgeGaps.leading {
				// If the old side starts at the first visible character, an
				// indented new side states the line's indentation rather than
				// appending to it.
				line := sloppyLineStart(content, start)
				if isBlankIndent(content[line:start]) &&
					(!startsWithIndent(operation.patternText) || !startsWithIndent(content[start:candidate.end])) {
					start = line
				}
			}
			plan.lastMatch = candidate.start
			if restates || content[start:end] == replacement {
				continue
			}
			plan.edits = append(plan.edits, sloppyPlannedEdit{start: start, end: end, replacement: replacement, opNum: number})
			changes++
			if !operation.delete && !operation.all && noop.pass == sloppyApplyStage &&
				!sloppyCoversWholeLines(content, candidate.start, candidate.end) {
				partialLines = append(partialLines, fmt.Sprint(sloppyLineNumberAt(content, candidate.start)))
			}
			if operation.delete && noop.pass == sloppyApplyStage {
				whole := (start == 0 || content[start-1] == '\n') && (end == len(content) || content[end-1] == '\n')
				if whole {
					deletedLines += strings.Count(content[candidate.start:candidate.end], "\n") + 1
				} else {
					trimmedLines = append(trimmedLines, fmt.Sprint(sloppyLineNumberAt(content, start)))
				}
			}
		}
		if deletedLines > 0 {
			plan.notes = append(plan.notes, sloppyNumbered{number, fmt.Sprintf("Note: operation %d deleted %d line(s).", number, deletedLines)})
		}
		if len(trimmedLines) > 0 {
			plan.notes = append(plan.notes, sloppyNumbered{number, fmt.Sprintf(
				"Note: operation %d matched only part of line %s, so it deleted that text and kept the rest of the line.",
				number, strings.Join(trimmedLines, ", "))})
		}
		if changes == 0 {
			matchCount := 0
			if operation.all {
				matchCount = len(candidates)
			}
			return sloppyNoOpError(path, noop, number, &sloppyNoopPreview{content, candidates[0].start}, matchCount)
		}
		if len(partialLines) > 0 {
			plan.notes = append(plan.notes, sloppyNumbered{number, fmt.Sprintf(
				"Note: operation %d replaced only part of line %s; the rest of that line is unchanged.",
				number, strings.Join(partialLines, ", "))})
		}
	}
	if noop.pass == sloppyApplyStage {
		for _, candidate := range candidates {
			if !candidate.fuzzy {
				continue
			}
			plan.notes = append(plan.notes, sloppyNumbered{number, fmt.Sprintf(
				"Note: operation %d matched line %d only approximately; the file read %s, not the Find's text.",
				number, sloppyLineNumberAt(content, candidate.start), sloppyDisplayFragment(content[candidate.start:candidate.end]))})
			break
		}
	}
	return nil
}

// sloppyMergeEdits merges position-sorted edits into disjoint splices,
// skipping operations in deferred. Overlapping edits merge when
// sloppyReconcileOverlap proves them compatible; of one operation's own
// overlapping edits, the first wins. On failure it returns the (earlier,
// later) operation numbers of the first overlap that does not merge.
func sloppyMergeEdits(content string, edits []sloppyPlannedEdit, deferred map[int]int) (merged []sloppyPlannedEdit, earlier, later int, ok bool) {
	planned := map[int]int{}
	for _, edit := range edits {
		planned[edit.opNum]++
	}
	// An operation with several edits (every match) is not one replacement a
	// deletion can absorb: it waits and applies to the result.
	lone := func(edit sloppyPlannedEdit) bool { return planned[edit.opNum] == 1 }
	for _, current := range edits {
		if _, skip := deferred[current.opNum]; skip {
			continue
		}
		if len(merged) == 0 {
			merged = append(merged, current)
			continue
		}
		previous := &merged[len(merged)-1]
		overlaps := current.start < previous.end ||
			(current.start == previous.start && current.end == current.start && previous.end == previous.start)
		if !overlaps {
			merged = append(merged, current)
			continue
		}
		absorb := lone(*previous) && lone(current)
		if reconciled, reconcilable := sloppyReconcileOverlap(content, *previous, current, absorb); reconcilable {
			*previous = reconciled
		} else if previous.opNum != current.opNum {
			return nil, min(previous.opNum, current.opNum), max(previous.opNum, current.opNum), false
		}
	}
	return merged, 0, 0, true
}

// sloppyRemessage rewrites err's message, keeping its rejection reason; every
// other variant becomes a match failure.
func sloppyRemessage(err *hashline.EditError, rewrite func(string) string) *hashline.EditError {
	message := rewrite(err.Error())
	if err.Reason != hashline.RejectionNone {
		return hashline.RejectedError(err.Reason, message)
	}
	return hashline.MatchError(message)
}

// sloppyJoinFailures joins failures with blank lines, dropping repeats and
// keeping the first's class; nil when there are none.
func sloppyJoinFailures(failures []*hashline.EditError) *hashline.EditError {
	if len(failures) == 0 {
		return nil
	}
	var messages []string
	for _, failure := range failures {
		message := failure.Error()
		seen := false
		for _, existing := range messages {
			if existing == message {
				seen = true
				break
			}
		}
		if !seen {
			messages = append(messages, message)
		}
	}
	return sloppyRemessage(failures[0], func(string) string { return strings.Join(messages, "\n\n") })
}

// sloppyApplied is one section's outcome once every operation that locates
// has applied. When changed is false, nothing changed and rejected holds why.
type sloppyApplied struct {
	changed  bool
	text     string
	rejected *hashline.EditError
}

func sortedKeys[V any](m map[int]V) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return keys
}

func shiftSigned(at, delta int) int {
	if at+delta < 0 {
		return 0
	}
	return at + delta
}

// sloppyApplyOperations locates every operation against content and splices
// the edits of those that apply.
//
// An operation whose edits overlap an earlier operation's without reconciling
// is withheld and located again in that pass's result, so overlapping
// operations apply consecutively in operation order. A failing operation is
// rejected alone; once others changed the text, it is located again in the
// final text so its failure quotes the file as written.
func sloppyApplyOperations(content, input string, context *sloppyApplyContext) (sloppyApplied, *hashline.EditError) {
	operations, err := parseSloppySection(input, context.path, context.pass.streaming())
	if err != nil {
		return sloppyApplied{}, err
	}
	noop := &sloppyNoopTally{store: context.store, canonical: context.canonical, payload: hashline.PayloadHash(input), pass: context.pass}
	overlapNote := func(later, earlier int) string {
		return fmt.Sprintf("Note: operation %d overlaps operation %d, so it was located in the file as operation %d left it.", later, earlier, earlier)
	}
	text := content
	var notes []sloppyNumbered
	rejected := map[int]*hashline.EditError{}
	// Operations the file already shows applied: notes beside other edits,
	// the failure when nothing else changes.
	already := map[int]string{}
	lastMatch, hasLastMatch := 0, false
	pending := make([]int, len(operations))
	for i := range pending {
		pending[i] = i
	}
	// Operation number withheld from the previous pass -> the earlier
	// operation it overlapped.
	overlapped := map[int]int{}
	// Spans of text the passes so far wrote, which withheld operations must
	// not match.
	var written []sloppyRange
	for len(pending) > 0 {
		plan := sloppyPlanOperations(text, operations, pending, context.path, noop, written)
		for _, entry := range plan.rejected {
			failure := entry.err
			if earlier, ok := overlapped[entry.opNum]; ok {
				number := entry.opNum
				failure = sloppyRemessage(failure, func(message string) string {
					return overlapNote(number, earlier) + "\n" + message
				})
			}
			rejected[entry.opNum] = failure
		}
		for _, entry := range plan.applied {
			already[entry.opNum] = entry.text
		}
		if !hasLastMatch {
			lastMatch, hasLastMatch = plan.lastMatch, true
		}
		sort.SliceStable(plan.edits, func(i, j int) bool {
			if plan.edits[i].start != plan.edits[j].start {
				return plan.edits[i].start < plan.edits[j].start
			}
			return plan.edits[i].end < plan.edits[j].end
		})
		deferred := map[int]int{}
		var merged []sloppyPlannedEdit
		for {
			m, earlier, later, ok := sloppyMergeEdits(text, plan.edits, deferred)
			if ok {
				merged = m
				break
			}
			deferred[later] = earlier
		}
		growth := func(edit sloppyPlannedEdit) int { return len(edit.replacement) - (edit.end - edit.start) }
		shift := func(at int) int {
			delta := 0
			for _, edit := range merged {
				if edit.end <= at {
					delta += growth(edit)
				}
			}
			return shiftSigned(at, delta)
		}
		moved := make([]sloppyRange, 0, len(written)+len(merged))
		for _, r := range written {
			moved = append(moved, sloppyRange{shift(r.start), shift(r.end)})
		}
		delta := 0
		for _, edit := range merged {
			start := shiftSigned(edit.start, delta)
			moved = append(moved, sloppyRange{start, start + len(edit.replacement)})
			delta += growth(edit)
		}
		written = moved
		for i := len(merged) - 1; i >= 0; i-- {
			edit := merged[i]
			text = text[:edit.start] + edit.replacement + text[edit.end:]
		}
		applied := func(number int) bool {
			_, withheld := deferred[number]
			return !withheld
		}
		for _, note := range plan.notes {
			if applied(note.opNum) {
				notes = append(notes, note)
			}
		}
		for _, later := range sortedKeys(overlapped) {
			if applied(later) {
				notes = append(notes, sloppyNumbered{later, overlapNote(later, overlapped[later])})
			}
		}
		pending = pending[:0]
		for _, number := range sortedKeys(deferred) {
			pending = append(pending, number-1)
		}
		overlapped = deferred
	}
	if text == content {
		for number, message := range already {
			rejected[number] = hashline.RejectedError(hashline.RejectionNoChange, message)
		}
		var failures []*hashline.EditError
		for _, number := range sortedKeys(rejected) {
			failures = append(failures, rejected[number])
		}
		failure := sloppyJoinFailures(failures)
		if failure == nil {
			failure = sloppyNoOpError(context.path, noop, 0, &sloppyNoopPreview{content, lastMatch}, 0)
		}
		return sloppyApplied{rejected: failure}, nil
	}
	if context.pass != sloppyApplyStage {
		// Previews show the changed text only; the rejections are never read.
		return sloppyApplied{changed: true, text: text}, nil
	}
	// Re-locate each failure in the final text so its report quotes the file
	// as written; a rejected operation that would now apply keeps the failure
	// it hit.
	var failures []*hashline.EditError
	for _, number := range sortedKeys(rejected) {
		failure := rejected[number]
		replan := sloppyPlanOperations(text, operations, []int{number - 1}, context.path, noop, nil)
		if len(replan.rejected) > 0 {
			failure = replan.rejected[len(replan.rejected)-1].err
		}
		failures = append(failures, failure)
	}
	if context.store != nil {
		context.store.ResetNoop(context.canonical)
	}
	if context.notes != nil {
		for _, note := range notes {
			*context.notes = append(*context.notes, note.text)
		}
		for _, number := range sortedKeys(already) {
			*context.notes = append(*context.notes, "Note: "+strings.Replace(already[number], "Operation", "operation", 1))
		}
	}
	return sloppyApplied{changed: true, text: text, rejected: sloppyJoinFailures(failures)}, nil
}

// applySloppy parses one sloppy section and applies every operation that
// locates; a failing operation is rejected alone. The error return means the
// section does not parse, so none of its operations may apply.
func applySloppy(content, input string, context sloppyApplyContext) (sloppyApplied, *hashline.EditError) {
	applied, err := sloppyApplyOperations(content, input, &context)
	if err != nil {
		return sloppyApplied{}, sloppyRemessage(err, func(message string) string {
			return sloppyParseFailureNotice + "\n" + message
		})
	}
	return applied, nil
}

// applySloppySection is applySloppy for one file of a multi-file payload: a
// section that does not parse is rejected like a file whose every operation
// failed, so the payload's other files still apply.
func applySloppySection(content, input string, context sloppyApplyContext) sloppyApplied {
	applied, err := sloppyApplyOperations(content, input, &context)
	if err != nil {
		return sloppyApplied{rejected: err}
	}
	return applied
}
