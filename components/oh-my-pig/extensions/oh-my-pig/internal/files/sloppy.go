package files

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/dirs"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/gate"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
)

const (
	sloppyOperationsHelp = "Use @@:find and literal old text, then @@:rep, @@:repn, @@:before or @@:after and literal new text."
	sloppyGapMarker      = "…"
)

type sloppyPlacement int

const (
	sloppyPlacementBefore sloppyPlacement = iota
	sloppyPlacementAfter
)

type sloppyHeaderKind int

const (
	sloppyHeaderNone sloppyHeaderKind = iota
	sloppyHeaderFile
	sloppyHeaderFind
	sloppyHeaderReplace
	sloppyHeaderInsert
	sloppyHeaderBegin
	sloppyHeaderEnd
	sloppyHeaderCodexEnd
)

type sloppyHeader struct {
	kind      sloppyHeaderKind
	target    string
	all       bool
	placement sloppyPlacement
}

type sloppyOperation struct {
	patternText string
	rewriteText string
	isInsert    bool
	placement   sloppyPlacement
	all         bool
	delete      bool
}

type sloppySection struct {
	path string
	ops  []sloppyOperation
}

type sloppyMatch struct {
	start    int
	end      int
	captures []string
}

type sloppyPlannedEdit struct {
	start       int
	end         int
	replacement string
	opNum       int
}

// isRetiredOrSloppyV1951Payload reports whether raw input uses v19.5.1 sloppy
// headers (@@:...) or retired block/file headers (*** Insert Before Block:,
// *** Edit File:, *** Find, etc.) that must go through strict v19.5.1 parsing
// (and rejection when retired) rather than falling back to legacy modes.
func isRetiredOrSloppyV1951Payload(input string) bool {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return false
	}
	for _, line := range strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n") {
		if _, ok := parseSloppyHeader(line); ok {
			return true
		}
		if isRetiredSloppyDirective(line) {
			return true
		}
	}
	return false
}

// isRetiredSloppyDirective detects retired v19.4.x/legacy directives such as
// `*** Insert Before Block:`, `*** Insert After Block:`, `*** Replace Block:`,
// `*** Delete Block:`, `*** Cut Block:`, `*** Edit File:`, `*** Find`, etc.
func isRetiredSloppyDirective(line string) bool {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "***") {
		return false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(t, "***"))
	lower := strings.ToLower(rest)
	for _, prefix := range []string{
		"edit file:",
		"find",
		"replace",
		"replace block:",
		"delete block:",
		"cut",
		"cut block:",
		"paste before",
		"paste after",
		"insert before",
		"insert after",
	} {
		if lower == prefix || strings.HasPrefix(lower, prefix+" ") || strings.HasPrefix(lower, prefix+"\t") || strings.HasPrefix(lower, prefix+":") {
			return true
		}
	}
	return false
}

func parseSloppyHeader(line string) (sloppyHeader, bool) {
	if strings.HasPrefix(line, "@@:") {
		verb := line[len("@@:"):]
		switch verb {
		case "find":
			return sloppyHeader{kind: sloppyHeaderFind}, true
		case "rep":
			return sloppyHeader{kind: sloppyHeaderReplace, all: false}, true
		case "repn":
			return sloppyHeader{kind: sloppyHeaderReplace, all: true}, true
		case "before":
			return sloppyHeader{kind: sloppyHeaderInsert, placement: sloppyPlacementBefore}, true
		case "after":
			return sloppyHeader{kind: sloppyHeaderInsert, placement: sloppyPlacementAfter}, true
		case "begin":
			return sloppyHeader{kind: sloppyHeaderBegin}, true
		case "end":
			return sloppyHeader{kind: sloppyHeaderEnd}, true
		case "open":
			return sloppyHeader{kind: sloppyHeaderFile, target: ""}, true
		default:
			if strings.HasPrefix(verb, "open ") {
				return sloppyHeader{kind: sloppyHeaderFile, target: strings.TrimSpace(verb[len("open "):])}, true
			}
			return sloppyHeader{}, false
		}
	}
	if !strings.HasPrefix(line, "***") {
		return sloppyHeader{}, false
	}
	rest := line[len("***"):]
	if rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
		return sloppyHeader{}, false
	}
	words := strings.Fields(rest)
	if len(words) == 2 && strings.EqualFold(words[0], "end") && strings.EqualFold(words[1], "patch") {
		return sloppyHeader{kind: sloppyHeaderCodexEnd}, true
	}
	return sloppyHeader{}, false
}

// sloppyDecodedRow removes a single escaping backslash before a line that would
// otherwise parse as a control header.
func sloppyDecodedRow(row string) string {
	if !strings.HasPrefix(row, "\\") {
		return row
	}
	rest := row[1:]
	if _, ok := parseSloppyHeader(strings.TrimLeft(rest, "\\")); ok {
		return rest
	}
	return row
}

func sloppyHasAllSuffix(path string) bool {
	fields := strings.Fields(path)
	if len(fields) == 0 {
		return false
	}
	return strings.EqualFold(fields[len(fields)-1], "all")
}

func parseSloppyFilePath(raw string) (string, error) {
	if strings.HasPrefix(raw, "\"") {
		var decoded string
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded == "" {
			return "", fmt.Errorf("Expected a nonempty JSON-quoted file path.")
		}
		return decoded, nil
	}
	if raw == "" {
		return "", fmt.Errorf("Missing file target: use @@:open relative/path.ts.")
	}
	if sloppyHasAllSuffix(raw) {
		return "", fmt.Errorf("The file header does not take an all flag. Use @@:repn for all matches, or JSON-quote a literal path ending in all.")
	}
	return raw, nil
}

type sloppyCursor struct {
	s string
}

func (c *sloppyCursor) pop() (string, bool) {
	if c.s == "" {
		return "", false
	}
	if idx := strings.IndexByte(c.s, '\n'); idx >= 0 {
		line := strings.TrimSuffix(c.s[:idx], "\r")
		c.s = c.s[idx+1:]
		return line, true
	}
	line := strings.TrimSuffix(c.s, "\r")
	c.s = ""
	return line, true
}

func (c sloppyCursor) peek() (string, bool) {
	copyCur := c
	return copyCur.pop()
}

func (c *sloppyCursor) take(accepts func(string) bool) string {
	start := *c
	next := *c
	for {
		line, ok := next.pop()
		if !ok || !accepts(line) {
			break
		}
		*c = next
	}
	return start.to(*c)
}

func (c sloppyCursor) to(end sloppyCursor) string {
	return c.s[:len(c.s)-len(end.s)]
}

func isSloppyFence(line string) bool {
	trimmed := strings.TrimLeft(line, " \t")
	return strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
}

// sloppyLines splits rows like Rust's str::lines(): drops at most one trailing
// line terminator, preserving blank lines before it.
func sloppyLines(rows string) []string {
	if rows == "" {
		return nil
	}
	s := rows
	if strings.HasSuffix(s, "\r\n") {
		s = s[:len(s)-2]
	} else if strings.HasSuffix(s, "\n") {
		s = s[:len(s)-1]
	}
	if s == "" {
		return []string{""}
	}
	raw := strings.Split(s, "\n")
	for i := range raw {
		raw[i] = strings.TrimSuffix(raw[i], "\r")
	}
	return raw
}

func sloppyRawText(rows string) string {
	lines := sloppyLines(rows)
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	for i, row := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(sloppyDecodedRow(row))
	}
	return b.String()
}

func sloppyInsertText(rows string) string {
	lines := sloppyLines(rows)
	var b strings.Builder
	for _, row := range lines {
		b.WriteString(sloppyDecodedRow(row))
		b.WriteByte('\n')
	}
	return b.String()
}

func sloppyActionRows(rows *sloppyCursor) string {
	start := *rows
	for {
		rows.take(func(row string) bool {
			_, ok := parseSloppyHeader(row)
			return !ok
		})
		nextLine, ok := rows.peek()
		if !ok {
			break
		}
		hdr, ok := parseSloppyHeader(nextLine)
		if !ok || hdr.kind != sloppyHeaderCodexEnd {
			break
		}
		after := *rows
		after.pop()
		tail := after
		tail.take(func(row string) bool {
			return strings.TrimSpace(row) == "" || isSloppyFence(row)
		})
		if tail.s == "" {
			break
		}
		*rows = after
	}
	return start.to(*rows)
}

func parseSloppySections(input string) ([]sloppySection, error) {
	rows := sloppyCursor{s: input}
	rows.take(func(line string) bool { return strings.TrimSpace(line) == "" })
	if first, ok := rows.peek(); ok {
		if hdr, ok := parseSloppyHeader(first); ok && hdr.kind == sloppyHeaderBegin {
			rows.pop()
			rows.take(func(line string) bool { return strings.TrimSpace(line) == "" })
		}
	}

	var sections []sloppySection
	slots := make(map[string]int)

	for {
		line, ok := rows.peek()
		if !ok {
			break
		}
		hdr, ok := parseSloppyHeader(line)
		if !ok || hdr.kind != sloppyHeaderFile {
			break
		}
		path, err := parseSloppyFilePath(hdr.target)
		if err != nil {
			return nil, err
		}
		rows.pop()

		var ops []sloppyOperation
		opNum := 0
		for {
			opLine, ok := rows.peek()
			if !ok {
				break
			}
			opHdr, isHdr := parseSloppyHeader(opLine)
			if isHdr && (opHdr.kind == sloppyHeaderFile || opHdr.kind == sloppyHeaderEnd || opHdr.kind == sloppyHeaderCodexEnd) {
				break
			}
			rows.pop()
			opNum++
			if !isHdr || opHdr.kind != sloppyHeaderFind {
				return nil, fmt.Errorf("%s, operation %d: Unexpected row %q. %s", path, opNum, opLine, sloppyOperationsHelp)
			}
			anchor := rows.take(func(row string) bool {
				h, isH := parseSloppyHeader(row)
				return !isH || h.kind == sloppyHeaderCodexEnd
			})
			actionLine, hasAction := rows.peek()
			if !hasAction {
				return nil, fmt.Errorf("%s, operation %d: %s", path, opNum, sloppyOperationsHelp)
			}
			actionHdr, isActionHdr := parseSloppyHeader(actionLine)
			if !isActionHdr || (actionHdr.kind != sloppyHeaderReplace && actionHdr.kind != sloppyHeaderInsert) {
				return nil, fmt.Errorf("%s, operation %d: %s", path, opNum, sloppyOperationsHelp)
			}
			if anchor == "" {
				return nil, fmt.Errorf("%s, operation %d: @@:find needs at least one raw anchor row.", path, opNum)
			}
			rows.pop()
			added := sloppyActionRows(&rows)
			if actionHdr.kind == sloppyHeaderInsert {
				if added == "" {
					return nil, fmt.Errorf("%s, operation %d: An insertion needs at least one raw row of new text.", path, opNum)
				}
				ops = append(ops, sloppyOperation{
					patternText: sloppyRawText(anchor),
					rewriteText: sloppyInsertText(added),
					isInsert:    true,
					placement:   actionHdr.placement,
				})
			} else {
				ops = append(ops, sloppyOperation{
					patternText: sloppyRawText(anchor),
					rewriteText: sloppyRawText(added),
					all:         actionHdr.all,
					delete:      added == "",
				})
			}
		}

		if len(ops) == 0 {
			return nil, fmt.Errorf("%s has no complete operation. %s", path, sloppyOperationsHelp)
		}
		if slot, exists := slots[path]; exists {
			sections[slot].ops = append(sections[slot].ops, ops...)
		} else {
			slots[path] = len(sections)
			sections = append(sections, sloppySection{path: path, ops: ops})
		}
	}

	if tailLine, ok := rows.peek(); ok {
		if hdr, isHdr := parseSloppyHeader(tailLine); isHdr && (hdr.kind == sloppyHeaderEnd || hdr.kind == sloppyHeaderCodexEnd) {
			rows.pop()
			rows.take(func(line string) bool {
				return strings.TrimSpace(line) == "" || isSloppyFence(line)
			})
			if rows.s != "" {
				return nil, fmt.Errorf("Unexpected text after the end of the patch.")
			}
		} else {
			return nil, fmt.Errorf("Unexpected row %q. Use @@:open relative/path.ts to start a file section.", tailLine)
		}
	}

	if len(sections) == 0 {
		return nil, fmt.Errorf("Missing file target: use @@:open relative/path.ts.")
	}
	return sections, nil
}

type sloppyNormalized struct {
	text   string
	starts []int
	ends   []int
}

func normalizeSloppyText(src string) sloppyNormalized {
	var text strings.Builder
	starts := make([]int, 0, len(src))
	ends := make([]int, 0, len(src))
	for i, r := range src {
		w := utf8.RuneLen(r)
		if w < 0 {
			w = 1
		}
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f' {
			continue
		}
		norm := normalizeUnicodeRune(r)
		normStr := string(norm)
		text.WriteString(normStr)
		for k := 0; k < len(normStr); k++ {
			starts = append(starts, i)
			ends = append(ends, i+w)
		}
	}
	return sloppyNormalized{text: text.String(), starts: starts, ends: ends}
}

func normalizeUnicodeRune(r rune) rune {
	switch r {
	case '\u2018', '\u2019', '\u201A', '\u201B':
		return '\''
	case '\u201C', '\u201D', '\u201E', '\u201F':
		return '"'
	case '\u2010', '\u2011', '\u2012', '\u2013', '\u2014', '\u2015', '\u2212':
		return '-'
	case '\u00A0':
		return ' '
	}
	return r
}

func sloppyExactOccurrences(haystack, needle string) [][2]int {
	if needle == "" {
		return nil
	}
	var out [][2]int
	offset := 0
	for {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			break
		}
		start := offset + idx
		out = append(out, [2]int{start, start + len(needle)})
		offset = start + len(needle)
	}
	return out
}

func locateSloppyPattern(content string, norm sloppyNormalized, pattern string, opNum int, path string) ([]sloppyMatch, error) {
	if !strings.Contains(pattern, sloppyGapMarker) {
		exact := sloppyExactOccurrences(content, pattern)
		if len(exact) > 0 {
			matches := make([]sloppyMatch, 0, len(exact))
			for _, span := range exact {
				matches = append(matches, sloppyMatch{start: span[0], end: span[1]})
			}
			return matches, nil
		}
		needleNorm := normalizeSloppyText(pattern).text
		if needleNorm != "" {
			normHits := sloppyExactOccurrences(norm.text, needleNorm)
			if len(normHits) > 0 {
				matches := make([]sloppyMatch, 0, len(normHits))
				for _, span := range normHits {
					if span[0] < len(norm.starts) && span[1] > 0 && span[1]-1 < len(norm.ends) {
						matches = append(matches, sloppyMatch{
							start: norm.starts[span[0]],
							end:   norm.ends[span[1]-1],
						})
					}
				}
				if len(matches) > 0 {
					return matches, nil
				}
			}
		}
		return nil, fmt.Errorf("Operation %d did not match any text in %s.", opNum, path)
	}

	// Gap-elided pattern: match literal parts in order with captures.
	parts := strings.Split(pattern, sloppyGapMarker)
	var nonEmpty []string
	leadingGap := parts[0] == ""
	trailingGap := parts[len(parts)-1] == ""
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}
	if len(nonEmpty) == 0 {
		return nil, fmt.Errorf("Operation %d has only ellipsis %s and no literal anchors.", opNum, sloppyGapMarker)
	}

	var anchors [][][2]int
	for _, seg := range nonEmpty {
		hits := sloppyExactOccurrences(content, seg)
		if len(hits) == 0 {
			normSeg := normalizeSloppyText(seg).text
			if normSeg != "" {
				for _, span := range sloppyExactOccurrences(norm.text, normSeg) {
					if span[0] < len(norm.starts) && span[1] > 0 && span[1]-1 < len(norm.ends) {
						hits = append(hits, [2]int{norm.starts[span[0]], norm.ends[span[1]-1]})
					}
				}
			}
		}
		if len(hits) == 0 {
			return nil, fmt.Errorf("Operation %d did not match any text in %s.", opNum, path)
		}
		anchors = append(anchors, hits)
	}

	var matches []sloppyMatch
	for _, first := range anchors[0] {
		curEnd := first[1]
		ok := true
		var captures []string
		if leadingGap {
			captures = append(captures, "")
		}
		for i := 1; i < len(anchors); i++ {
			nextIdx := -1
			for _, cand := range anchors[i] {
				if cand[0] >= curEnd {
					nextIdx = cand[0]
					captures = append(captures, content[curEnd:cand[0]])
					curEnd = cand[1]
					break
				}
			}
			if nextIdx < 0 {
				ok = false
				break
			}
		}
		if ok {
			if trailingGap {
				captures = append(captures, "")
			}
			matches = append(matches, sloppyMatch{start: first[0], end: curEnd, captures: captures})
		}
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("Operation %d did not match any text in %s.", opNum, path)
	}
	return matches, nil
}

func renderSloppyRewrite(rewrite string, captures []string) string {
	if !strings.Contains(rewrite, sloppyGapMarker) || len(captures) == 0 {
		return rewrite
	}
	var out strings.Builder
	idx := 0
	capIdx := 0
	for idx < len(rewrite) {
		if strings.HasPrefix(rewrite[idx:], sloppyGapMarker) && capIdx < len(captures) {
			out.WriteString(captures[capIdx])
			capIdx++
			idx += len(sloppyGapMarker)
			continue
		}
		out.WriteByte(rewrite[idx])
		idx++
	}
	return out.String()
}

func sloppyInsertionOffset(content string, m sloppyMatch, at sloppyPlacement) int {
	switch at {
	case sloppyPlacementBefore:
		if idx := strings.LastIndexByte(content[:m.start], '\n'); idx >= 0 {
			return idx + 1
		}
		return 0
	default:
		end := m.end
		if end > 0 && content[end-1] == '\n' {
			return end - 1
		}
		if idx := strings.IndexByte(content[end:], '\n'); idx >= 0 {
			return end + idx
		}
		return len(content)
	}
}

func sloppyFullLineDeletion(content string, start, end int) (int, int) {
	lineStart := 0
	if idx := strings.LastIndexByte(content[:start], '\n'); idx >= 0 {
		lineStart = idx + 1
	}
	newlineRel := strings.IndexByte(content[end:], '\n')
	lineEnd := len(content)
	if newlineRel >= 0 {
		lineEnd = end + newlineRel
	}
	isIndentOnly := func(s string) bool {
		for i := 0; i < len(s); i++ {
			if s[i] != ' ' && s[i] != '\t' {
				return false
			}
		}
		return true
	}
	if !isIndentOnly(content[lineStart:start]) || !isIndentOnly(content[end:lineEnd]) {
		return start, end
	}
	if newlineRel >= 0 {
		return lineStart, lineEnd + 1
	}
	return lineStart, lineEnd
}

func startsWithHorizontalSpace(s string) bool {
	return len(s) > 0 && (s[0] == ' ' || s[0] == '\t')
}

func applySloppySection(content, path string, sec sloppySection) (string, error) {
	norm := normalizeSloppyText(content)
	var planned []sloppyPlannedEdit

	for idx, op := range sec.ops {
		opNum := idx + 1
		candidates, err := locateSloppyPattern(content, norm, op.patternText, opNum, path)
		if err != nil {
			return "", err
		}
		if len(candidates) > 1 && !op.all {
			return "", fmt.Errorf("Operation %d is ambiguous: %d matches found in %s. Add context that only the intended match has, or use @@:repn.", opNum, len(candidates), path)
		}
		if op.isInsert {
			body := strings.TrimSuffix(op.rewriteText, "\n")
			for _, cand := range candidates {
				offset := sloppyInsertionOffset(content, cand, op.placement)
				var repl string
				if op.placement == sloppyPlacementBefore {
					repl = body + "\n"
				} else {
					repl = "\n" + body
				}
				planned = append(planned, sloppyPlannedEdit{
					start:       offset,
					end:         offset,
					replacement: repl,
					opNum:       opNum,
				})
			}
			continue
		}

		changes := 0
		for _, cand := range candidates {
			repl := renderSloppyRewrite(op.rewriteText, cand.captures)
			start, end := cand.start, cand.end
			if op.delete {
				start, end = sloppyFullLineDeletion(content, cand.start, cand.end)
			} else if startsWithHorizontalSpace(repl) && !strings.HasPrefix(op.patternText, sloppyGapMarker) {
				lineStart := 0
				if nl := strings.LastIndexByte(content[:start], '\n'); nl >= 0 {
					lineStart = nl + 1
				}
				prefixOnlySpace := true
				for i := lineStart; i < start; i++ {
					if content[i] != ' ' && content[i] != '\t' {
						prefixOnlySpace = false
						break
					}
				}
				if prefixOnlySpace && (!startsWithHorizontalSpace(op.patternText) || !startsWithHorizontalSpace(content[start:end])) {
					start = lineStart
				}
			}
			if content[start:end] == repl {
				continue
			}
			planned = append(planned, sloppyPlannedEdit{
				start:       start,
				end:         end,
				replacement: repl,
				opNum:       opNum,
			})
			changes++
		}
		if changes == 0 {
			return "", fmt.Errorf("Operation %d makes no change to %s.", opNum, path)
		}
	}

	sort.Slice(planned, func(i, j int) bool {
		if planned[i].start != planned[j].start {
			return planned[i].start < planned[j].start
		}
		if planned[i].end != planned[j].end {
			return planned[i].end < planned[j].end
		}
		return planned[i].opNum < planned[j].opNum
	})
	for i := 1; i < len(planned); i++ {
		prev, cur := planned[i-1], planned[i]
		if cur.start < prev.end {
			return "", fmt.Errorf("Operations %d and %d overlap in %s.", prev.opNum, cur.opNum, path)
		}
	}

	updated := content
	for i := len(planned) - 1; i >= 0; i-- {
		e := planned[i]
		updated = updated[:e.start] + e.replacement + updated[e.end:]
	}
	return updated, nil
}

// executeSloppyV1951 parses and atomically applies a v19.5.1 sloppy payload
// (`@@:open`, `@@:find`, `@@:rep`, `@@:repn`, `@@:before`, `@@:after`, optional
// `@@:begin` / `@@:end` / `*** End Patch`), rejecting retired v19.4.x actions
// without touching disk.
func executeSloppyV1951(ctx sdk.Context, store *hashline.Store, cwd, input string) (sdk.ToolResult, error) {
	sections, err := parseSloppySections(input)
	if err != nil {
		return editErrorResult("invalid", err.Error()), nil
	}

	type stagedFile struct {
		absPath     string
		displayPath string
		orig        string
		updated     string
	}
	staged := make([]stagedFile, 0, len(sections))
	for _, sec := range sections {
		absPath := resolveEditPath(cwd, sec.path)
		if err := gate.Check(ctx, gate.Request{Tool: "edit", Path: absPath}); err != nil {
			return editErrorResult("policy", err.Error()), nil
		}
		data, err := os.ReadFile(absPath)
		if err != nil {
			return editErrorResult("io", fmt.Sprintf("Failed to read %s: %v", sec.path, err)), nil
		}
		orig := string(data)
		updated, applyErr := applySloppySection(orig, sec.path, sec)
		if applyErr != nil {
			kind := "patch_failed"
			if strings.Contains(applyErr.Error(), "ambiguous") {
				kind = "ambiguous"
			} else if strings.Contains(applyErr.Error(), "makes no change") {
				kind = "noop"
			} else if strings.Contains(applyErr.Error(), "did not match") {
				kind = "not_found"
			}
			return editErrorResult(kind, applyErr.Error()), nil
		}
		staged = append(staged, stagedFile{
			absPath:     absPath,
			displayPath: formatPathRelativeToCwd(absPath, cwd),
			orig:        orig,
			updated:     updated,
		})
	}

	var diffs []string
	var touched []string
	for _, st := range staged {
		if err := os.MkdirAll(filepath.Dir(st.absPath), 0o755); err != nil {
			return editErrorResult("io", fmt.Sprintf("Failed to prepare directory for %s: %v", st.displayPath, err)), nil
		}
		if err := os.WriteFile(st.absPath, []byte(st.updated), 0o644); err != nil {
			return editErrorResult("io", fmt.Sprintf("Failed to write %s: %v", st.displayPath, err)), nil
		}
		if store != nil {
			key := hashline.CanonicalPathKey(st.absPath)
			store.RecordEdit(key, st.orig, st.updated)
			store.ResetNoop(key)
		}
		touched = append(touched, st.displayPath)
		diffs = append(diffs, generateUnifiedPatch(ctx, st.displayPath, st.orig, st.updated))
	}

	combined := strings.Join(diffs, "\n")
	resolvedPath := ""
	if len(staged) == 1 {
		resolvedPath = dirs.StandardizeMacOSPath(staged[0].absPath)
	}
	details := map[string]any{
		"diff":  combined,
		"files": touched,
		"mode":  EditMode(ctx),
	}
	if len(touched) == 1 {
		details["path"] = touched[0]
		details["resolvedPath"] = resolvedPath
	}
	return sdk.ToolResult{
		Content: fmt.Sprintf("Applied edits to %s.\n\n%s", strings.Join(touched, ", "), combined),
		Details: details,
	}, nil
}
