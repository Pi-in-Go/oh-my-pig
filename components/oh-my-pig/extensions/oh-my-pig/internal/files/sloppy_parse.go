package files

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
)

// Sloppy edits pair a literal Find anchor with a replacement or insertion.
// Inspection, preview and apply share one scanner for operation boundaries.
// upstream: crates/edit/src/modes/sloppy/parse.rs, types.rs (v19.8.8)

const (
	sloppyOperationsHelp = "Use @@:find and literal old text, then @@:rep, @@:repn, @@:before or @@:after and literal new text."
	sloppyGapMarker      = "…"
	// sloppyMaxCandidates bounds the candidates considered per operation.
	sloppyMaxCandidates = 200
	// sloppyMaxCombinations bounds the candidate combinations explored.
	sloppyMaxCombinations = 20_000
	// sloppyParseFailureNotice leads parse failures so copy-ready payloads can extend to EOF.
	sloppyParseFailureNotice = "No operations were applied — the payload did not parse; re-send the full corrected payload."
	// sloppyPartialNotice leads a file's rejected operations when other
	// operations of the payload applied.
	sloppyPartialNotice = "Rejected the operations below; the payload's other operations were applied. Re-send only the rejected operations — the applied ones are already in place."
	// sloppyDefusedHeader is a header as the model is shown it once the wire
	// copy of a request is defused: a zero-width space after the `@@`. A header
	// the model copied from a file or page arrives this way, so it is text.
	sloppyDefusedHeader = "@@\u200b"
)

type sloppyPlacement int

const (
	sloppyPlacementBefore sloppyPlacement = iota
	sloppyPlacementAfter
)

func (p sloppyPlacement) header() string {
	if p == sloppyPlacementBefore {
		return "@@:before"
	}
	return "@@:after"
}

type sloppyHeaderKind int

const (
	sloppyHeaderNone sloppyHeaderKind = iota
	sloppyHeaderFile
	sloppyHeaderReplace
	sloppyHeaderFind
	sloppyHeaderInsert
)

type sloppyHeader struct {
	kind      sloppyHeaderKind
	target    string
	all       bool
	placement sloppyPlacement
}

// sloppySection is one file and its raw operation body.
type sloppySection struct {
	path string
	body string
}

// sloppyOperation is one parsed Find plus its replacement or insertion.
type sloppyOperation struct {
	patternText string
	// rewriteText is the replacement text, or the LF-terminated lines to insert.
	rewriteText string
	isInsert    bool
	placement   sloppyPlacement
	all         bool
	// delete marks a replacement with no body rows: it removes whole matched
	// lines and their newline.
	delete bool
}

func (o sloppyOperation) equal(other sloppyOperation) bool { return o == other }

// InlineSloppyRegion is one stray sloppy payload region located inside prose.
// Start and End are UTF-16 offsets.
type InlineSloppyRegion struct {
	Start   int
	End     int
	Payload string
}

func parseSloppyHeader(line string) (sloppyHeader, bool) {
	verb, ok := strings.CutPrefix(line, "@@:")
	if !ok {
		return sloppyHeader{}, false
	}
	switch verb {
	case "find":
		return sloppyHeader{kind: sloppyHeaderFind}, true
	case "rep":
		return sloppyHeader{kind: sloppyHeaderReplace}, true
	case "repn":
		return sloppyHeader{kind: sloppyHeaderReplace, all: true}, true
	case "before":
		return sloppyHeader{kind: sloppyHeaderInsert, placement: sloppyPlacementBefore}, true
	case "after":
		return sloppyHeader{kind: sloppyHeaderInsert, placement: sloppyPlacementAfter}, true
	case "open":
		return sloppyHeader{kind: sloppyHeaderFile}, true
	}
	target, ok := strings.CutPrefix(verb, "open ")
	if !ok {
		return sloppyHeader{}, false
	}
	return sloppyHeader{kind: sloppyHeaderFile, target: strings.TrimSpace(target)}, true
}

func isSloppyHeader(line string) bool {
	_, ok := parseSloppyHeader(line)
	return ok
}

func isASCIISpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

func asciiFields(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r < 0x80 && isASCIISpaceByte(byte(r)) })
}

// sloppyEndPatch reports `*** End Patch`, the apply_patch closer Codex-trained
// models append. It only bounds an edit embedded in prose, and a body escapes
// it so the closer strip never eats a literal last row.
func sloppyEndPatch(line string) bool {
	rest, ok := strings.CutPrefix(line, "***")
	if !ok || rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
		return false
	}
	words := asciiFields(rest)
	return len(words) == 2 && strings.EqualFold(words[0], "end") && strings.EqualFold(words[1], "patch")
}

// sloppyStrayDirective reports a column-zero `@@:` row that names no header
// (`@@:mv`, `@@:replace`, a bare `@@:`): a malformed directive, never file
// text unless escaped.
func sloppyStrayDirective(line string) bool {
	if isSloppyHeader(line) {
		return false
	}
	rest, ok := strings.CutPrefix(line, "@@:")
	if !ok {
		return false
	}
	if strings.TrimSpace(rest) == "" {
		return true
	}
	c := rest[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// sloppyControlRow reports a row a body must escape to hold it as text.
func sloppyControlRow(line string) bool {
	return isSloppyHeader(line) || sloppyStrayDirective(line) || sloppyEndPatch(line)
}

// sloppyOpensHeader reports whether after, what follows an `@@` (and any
// zero-width spaces after it), is `:(?:open|find|repn?|before|after)\b` with
// ASCII word characters.
func sloppyOpensHeader(after string) bool {
	tail, ok := strings.CutPrefix(strings.TrimLeft(after, "\u200b"), ":")
	if !ok {
		return false
	}
	end := len(tail)
	for i := 0; i < len(tail); i++ {
		c := tail[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			end = i
			break
		}
	}
	switch tail[:end] {
	case "open", "find", "rep", "repn", "before", "after":
		return true
	}
	return false
}

// sloppyShiftDefusedHeaders returns row with one zero-width space taken out of
// each defused header (restore), giving back the text the model copied, or put
// into it (the inverse, for payload text holding one literally).
func sloppyShiftDefusedHeaders(row string, restore bool) string {
	if !strings.Contains(row, sloppyDefusedHeader) {
		return row
	}
	var out strings.Builder
	rest := row
	for {
		at := strings.Index(rest, sloppyDefusedHeader)
		if at < 0 {
			break
		}
		after := rest[at+len(sloppyDefusedHeader):]
		out.WriteString(rest[:at+2])
		defused := sloppyOpensHeader(after)
		if !defused || !restore {
			out.WriteString("\u200b")
		}
		if defused && !restore {
			out.WriteString("\u200b")
		}
		rest = after
	}
	out.WriteString(rest)
	return out.String()
}

// sloppyDefuseRowStartHeaders returns text with a header at the start of a row
// (after any backslashes) defused, so quoted file text never hands the model a
// live header to copy.
func sloppyDefuseRowStartHeaders(text string) string {
	var out strings.Builder
	for index, row := range strings.Split(text, "\n") {
		if index != 0 {
			out.WriteByte('\n')
		}
		body := strings.TrimLeft(row, "\\")
		if after, ok := strings.CutPrefix(body, "@@"); ok && sloppyOpensHeader(after) {
			out.WriteString(row[:len(row)-len(body)])
			out.WriteString(sloppyDefusedHeader)
			out.WriteString(after)
		} else {
			out.WriteString(row)
		}
	}
	return out.String()
}

// sloppyDecodedRow: one backslash quotes a control row, leaving all other
// backslashes literal; a defused header is restored.
func sloppyDecodedRow(row string) string {
	if rest, ok := strings.CutPrefix(row, "\\"); ok && sloppyControlRow(strings.TrimLeft(rest, "\\")) {
		row = rest
	}
	return sloppyShiftDefusedHeaders(row, true)
}

func sloppyEmitRows(out *strings.Builder, text string) {
	for _, row := range strings.Split(text, "\n") {
		if sloppyControlRow(strings.TrimLeft(row, "\\")) {
			out.WriteByte('\\')
		}
		out.WriteString(sloppyShiftDefusedHeaders(row, false))
		out.WriteByte('\n')
	}
}

func sloppyHasAllSuffix(path string) bool {
	fields := strings.Fields(path)
	return len(fields) > 0 && strings.EqualFold(fields[len(fields)-1], "all")
}

func parseSloppyFilePath(raw string) (string, *hashline.EditError) {
	if strings.HasPrefix(raw, "\"") {
		var decoded string
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded == "" {
			return "", hashline.ParseError("Expected a nonempty JSON-quoted file path.")
		}
		return decoded, nil
	}
	if raw == "" {
		return "", hashline.ParseError("Missing file target: use @@:open relative/path.ts.")
	}
	if sloppyHasAllSuffix(raw) {
		return "", hashline.ParseError("The file header does not take an all flag. Use @@:repn for all matches, or JSON-quote a literal path ending in all.")
	}
	return raw, nil
}

// sloppyCursor is the unconsumed suffix; it also gives exact byte spans
// without rebuilding lines.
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
	line := c.s
	c.s = ""
	return line, true
}

func (c sloppyCursor) peek() (string, bool) {
	return c.pop()
}

func (c sloppyCursor) peekHeader() (sloppyHeader, bool) {
	line, ok := c.peek()
	if !ok {
		return sloppyHeader{}, false
	}
	return parseSloppyHeader(line)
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

// rustLines splits like Rust's str::lines(): on `\n` or `\r\n`, with an
// optional final line ending and no trailing empty line.
func rustLines(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for s != "" {
		idx := strings.IndexByte(s, '\n')
		if idx < 0 {
			out = append(out, s)
			break
		}
		out = append(out, strings.TrimSuffix(s[:idx], "\r"))
		s = s[idx+1:]
	}
	return out
}

// sloppyRawText decodes rows; the cursor includes the final row delimiter and
// only that delimiter is removed.
func sloppyRawText(rows string) string {
	var b strings.Builder
	for i, row := range rustLines(rows) {
		if i != 0 {
			b.WriteByte('\n')
		}
		b.WriteString(sloppyDecodedRow(row))
	}
	return b.String()
}

type sloppyBody struct {
	anchor   string
	added    string
	isInsert bool
	all      bool
	at       sloppyPlacement
}

func (b sloppyBody) operation() sloppyOperation {
	if b.isInsert {
		var text strings.Builder
		for _, row := range rustLines(b.added) {
			text.WriteString(sloppyDecodedRow(row))
			text.WriteByte('\n')
		}
		return sloppyOperation{
			patternText: sloppyRawText(b.anchor),
			rewriteText: text.String(),
			isInsert:    true,
			placement:   b.at,
		}
	}
	patternText := sloppyRawText(b.anchor)
	added := sloppyUnspaced(patternText, b.added)
	return sloppyOperation{
		patternText: patternText,
		rewriteText: sloppyRawText(added),
		all:         b.all,
		delete:      added == "",
	}
}

func isSloppyFence(line string) bool {
	line = strings.TrimLeftFunc(line, unicode.IsSpace)
	return strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~")
}

type sloppyPass int

const (
	sloppyPassFinal sloppyPass = iota
	sloppyPassStreaming
	sloppyPassInline
)

// sloppyActionRows: an action's rows run to the next header; in prose,
// `*** End Patch` closes them too.
func sloppyActionRows(rows *sloppyCursor, pass sloppyPass) string {
	return rows.take(func(row string) bool {
		return !isSloppyHeader(row) && !(pass == sloppyPassInline && sloppyEndPatch(row))
	})
}

// sloppyUnspaced returns replacement rows added less the blank rows ending
// them beyond those ending the decoded Find: the model's spacing before the
// next header or the end, not new text. One row stays (a lone blank row
// replaces with a blank line), and all of them stay when they are the
// replacement's only change from its Find.
func sloppyUnspaced(find, added string) string {
	blank := func(row string) bool { return strings.TrimSpace(row) == "" }
	lines := rustLines(added)
	rows := len(lines)
	trailing := 0
	for i := rows - 1; i >= 0 && blank(lines[i]); i-- {
		trailing++
	}
	findRows := strings.Split(find, "\n")
	findTrailing := 0
	for i := len(findRows) - 1; i >= 0 && blank(findRows[i]); i-- {
		findTrailing++
	}
	spacing := trailing - findTrailing
	if spacing < 0 {
		spacing = 0
	}
	if limit := rows - 1; limit < 0 {
		spacing = 0
	} else if spacing > limit {
		spacing = limit
	}
	if spacing == 0 {
		return added
	}
	end := 0
	rest := added
	for i := 0; i < rows-spacing && rest != ""; i++ {
		idx := strings.IndexByte(rest, '\n')
		if idx < 0 {
			end += len(rest)
			rest = ""
			break
		}
		end += idx + 1
		rest = rest[idx+1:]
	}
	kept := added[:end]
	if sloppyRawText(kept) == find {
		return added
	}
	return kept
}

// sloppyStrayRow returns the first malformed directive row of body; with
// openTail, its last row is still arriving and may yet become a header.
func sloppyStrayRow(body string, openTail bool) (string, bool) {
	rows := rustLines(body)
	for i, row := range rows {
		if sloppyStrayDirective(row) && !(openTail && i == len(rows)-1) {
			return row, true
		}
	}
	return "", false
}

func sloppyStrayMessage(row string) string {
	return fmt.Sprintf("Unknown header row %s. Headers are @@:open, @@:find, @@:rep, @@:repn, @@:before and @@:after; to keep the row as file text, prefix it with \\.", rustDebugString(row))
}

// rustDebugString renders s the way Rust's `{:?}` does for a str.
func rustDebugString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString("\\\"")
		case '\\':
			b.WriteString("\\\\")
		case '\n':
			b.WriteString("\\n")
		case '\r':
			b.WriteString("\\r")
		case '\t':
			b.WriteString("\\t")
		case 0:
			b.WriteString("\\0")
		default:
			if r < 0x20 || r == 0x7f || (r >= 0x80 && !unicode.IsPrint(r)) {
				fmt.Fprintf(&b, "\\u{%x}", r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// sloppyOperations consumes one file's complete operations and leaves the
// following file header untouched. At a streaming EOF, an unfinished
// operation is excluded from the body.
func sloppyOperations(rows *sloppyCursor, path string, pass sloppyPass, visit func(sloppyBody)) (string, *hashline.EditError) {
	start := *rows
	complete := start
	number := 0
	for {
		line, ok := rows.peek()
		if !ok {
			break
		}
		kind, isHeader := parseSloppyHeader(line)
		if (isHeader && kind.kind == sloppyHeaderFile) || (!isHeader && pass == sloppyPassInline) {
			break
		}
		rows.pop()
		number++
		problem := func(why string) *hashline.EditError {
			return hashline.ParseError(fmt.Sprintf("%s, operation %d: %s", path, number, why))
		}
		if !isHeader || kind.kind != sloppyHeaderFind {
			return "", problem(fmt.Sprintf("Unexpected row %s. %s", rustDebugString(line), sloppyOperationsHelp))
		}
		anchor := rows.take(func(row string) bool { return !isSloppyHeader(row) })
		// A streaming payload's unfinished last row may still grow into a header.
		openTail := func(body string) bool {
			return pass == sloppyPassStreaming && rows.s == "" && !strings.HasSuffix(body, "\n")
		}
		if row, stray := sloppyStrayRow(anchor, openTail(anchor)); stray {
			return "", problem(sloppyStrayMessage(row))
		}
		action, hasAction := rows.peekHeader()
		if !hasAction || (action.kind != sloppyHeaderReplace && action.kind != sloppyHeaderInsert) {
			if rows.s == "" && pass == sloppyPassStreaming {
				break
			}
			return "", problem(sloppyOperationsHelp)
		}
		if anchor == "" {
			return "", problem("@@:find needs at least one raw anchor row.")
		}
		rows.pop()
		added := sloppyActionRows(rows, pass)
		if added == "" && rows.s == "" && pass == sloppyPassStreaming {
			break
		}
		if row, stray := sloppyStrayRow(added, openTail(added)); stray {
			return "", problem(sloppyStrayMessage(row))
		}
		switch {
		case action.kind == sloppyHeaderReplace:
			visit(sloppyBody{anchor: anchor, added: added, all: action.all})
		case added != "":
			visit(sloppyBody{anchor: anchor, added: added, isInsert: true, at: action.placement})
		default:
			return "", problem("An insertion needs at least one raw row of new text.")
		}
		complete = *rows
	}
	return start.to(complete), nil
}

func sloppyPreamble(input string) sloppyCursor {
	rows := sloppyCursor{s: input}
	rows.take(func(line string) bool { return strings.TrimSpace(line) == "" })
	return rows
}

func sloppySections(rows *sloppyCursor, pass sloppyPass, visit func(path, body string)) *hashline.EditError {
	for {
		hdr, ok := rows.peekHeader()
		if !ok || hdr.kind != sloppyHeaderFile {
			return nil
		}
		path, err := parseSloppyFilePath(hdr.target)
		if err != nil {
			return err
		}
		rows.pop()
		body, err := sloppyOperations(rows, path, pass, func(sloppyBody) {})
		if err != nil {
			return err
		}
		if body == "" && (pass != sloppyPassStreaming || rows.s != "") {
			return hashline.ParseError(fmt.Sprintf("%s has no complete operation. %s", path, sloppyOperationsHelp))
		}
		visit(path, body)
	}
}

// splitSloppySections splits and validates a pathful tool payload before any
// file is opened or modified.
func splitSloppySections(input string) ([]sloppySection, *hashline.EditError) {
	return splitSloppySectionsForPreview(input, false)
}

func splitSloppySectionsForPreview(input string, streaming bool) ([]sloppySection, *hashline.EditError) {
	sections, err := allSloppySections(input, streaming)
	if err != nil {
		return nil, err
	}
	kept := sections[:0]
	for _, section := range sections {
		if section.body != "" {
			kept = append(kept, section)
		}
	}
	return kept, nil
}

// allSloppySections includes targets whose operations have not arrived yet.
func allSloppySections(input string, streaming bool) ([]sloppySection, *hashline.EditError) {
	var results []sloppySection
	slots := map[string]int{}
	pass := sloppyPassFinal
	if streaming {
		pass = sloppyPassStreaming
	}
	rows := sloppyPreamble(input)
	err := sloppySections(&rows, pass, func(path, body string) {
		slot, ok := slots[path]
		if !ok {
			slot = len(results)
			slots[path] = slot
			results = append(results, sloppySection{path: path})
		}
		results[slot].body += body
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func sloppyDeclaredPaths(input string) []string {
	rows := sloppyPreamble(input)
	var paths []string
	if hdr, ok := rows.peekHeader(); !ok || hdr.kind != sloppyHeaderFile {
		return paths
	}
	for _, line := range rustLines(rows.s) {
		hdr, ok := parseSloppyHeader(line)
		if !ok || hdr.kind != sloppyHeaderFile {
			continue
		}
		path, err := parseSloppyFilePath(hdr.target)
		if err != nil {
			continue
		}
		seen := false
		for _, p := range paths {
			if p == path {
				seen = true
				break
			}
		}
		if !seen {
			paths = append(paths, path)
		}
	}
	return paths
}

// isForeignPatchLine: a retired or foreign patch can quote a complete
// new-format edit as data. Never lift an action out of such a payload.
func isForeignPatchLine(line string) bool {
	words := asciiFields(line)
	if len(words) < 3 || words[0] != "***" {
		return false
	}
	a, b := words[1], words[2]
	if strings.EqualFold(a, "begin") {
		return strings.EqualFold(b, "patch")
	}
	for _, op := range []string{"edit", "update", "add", "delete"} {
		if strings.EqualFold(a, op) {
			return strings.EqualFold(b, "file:")
		}
	}
	return false
}

func utf16Count(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// ExtractInlineSloppyRegions locates standalone payloads and explicitly
// terminated edits embedded in prose. Offsets are UTF-16.
func ExtractInlineSloppyRegions(text string) []InlineSloppyRegion {
	var result []InlineSloppyRegion
	if !strings.Contains(text, "@@:open") {
		return result
	}
	for _, line := range rustLines(text) {
		if strings.TrimSpace(line) != "" {
			if isForeignPatchLine(line) {
				return result
			}
			break
		}
	}
	rows := sloppyCursor{s: text}
	whole := sloppyCursor{s: text}
	position := 0
	fenced := false
	for {
		line, ok := rows.peek()
		if !ok {
			break
		}
		start := rows
		if isSloppyFence(line) {
			fenced = !fenced
		} else if hdr, isHdr := parseSloppyHeader(line); !fenced && isHdr && hdr.kind == sloppyHeaderFile {
			end := rows
			err := sloppySections(&end, sloppyPassInline, func(string, string) {})
			endLine, hasEnd := end.peek()
			if err == nil && ((hasEnd && sloppyEndPatch(endLine)) ||
				(strings.TrimSpace(whole.to(start)) == "" && end.s == "")) {
				consumed := start.to(end)
				payload := consumed
				lines := rustLines(consumed)
				// Preserve an actual final blank body row.
				if !(len(lines) > 0 && lines[len(lines)-1] == "") {
					if s, cut := strings.CutSuffix(consumed, "\r\n"); cut {
						payload = s
					} else if s, cut := strings.CutSuffix(consumed, "\n"); cut {
						payload = s
					}
				}
				endPosition := position + utf16Count(consumed)
				result = append(result, InlineSloppyRegion{Start: position, End: endPosition, Payload: payload})
				position = endPosition
				rows = end
				continue
			}
		}
		rows.pop()
		position += utf16Count(start.to(rows))
	}
	return result
}

// parseSloppyOperations parses one file's complete operations; it accepts
// either a section body or its pathful payload.
func parseSloppyOperations(input, path string) ([]sloppyOperation, *hashline.EditError) {
	return parseSloppyInput(input, path, sloppyPassFinal)
}

func parseSloppySection(input, path string, streaming bool) ([]sloppyOperation, *hashline.EditError) {
	pass := sloppyPassFinal
	if streaming {
		pass = sloppyPassStreaming
	}
	return parseSloppyInput(input, path, pass)
}

func parseSloppyInput(input, path string, pass sloppyPass) ([]sloppyOperation, *hashline.EditError) {
	rows := sloppyPreamble(input)
	if hdr, ok := rows.peekHeader(); ok && hdr.kind == sloppyHeaderFile {
		if _, err := parseSloppyFilePath(hdr.target); err != nil {
			return nil, err
		}
		rows.pop()
	}
	var result []sloppyOperation
	if _, err := sloppyOperations(&rows, path, pass, func(body sloppyBody) {
		result = append(result, body.operation())
	}); err != nil {
		return nil, err
	}
	if rows.s != "" {
		return nil, hashline.ParseError("Expected operations for a single file.")
	}
	if len(result) == 0 && pass != sloppyPassStreaming {
		return nil, hashline.ParseError(sloppyOperationsHelp)
	}
	return result, nil
}

// jsonQuote renders s as a JSON string the way serde_json does (no HTML
// escaping).
func jsonQuote(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return `""`
	}
	out := strings.TrimSuffix(buf.String(), "\n")
	// encoding/json escapes U+2028 and U+2029; serde_json writes them raw.
	out = strings.ReplaceAll(out, `\u2028`, "\u2028")
	out = strings.ReplaceAll(out, `\u2029`, "\u2029")
	return out
}

func sloppyHeaderPath(path string) string {
	if strings.TrimSpace(path) != path || strings.HasPrefix(path, "\"") ||
		strings.ContainsAny(path, "\n\r") || sloppyHasAllSuffix(path) {
		return jsonQuote(path)
	}
	return path
}

// sloppyOperationPayload renders a retry using only public syntax. Empty
// strings can represent a row; only the explicit deletion flag means there are
// no new-side rows. A nil patternText uses the operation's own.
func sloppyOperationPayload(op sloppyOperation, path string, all bool, patternText *string) string {
	pattern := op.patternText
	if patternText != nil {
		pattern = *patternText
	}
	var payload strings.Builder
	payload.WriteString("@@:open " + sloppyHeaderPath(path) + "\n@@:find\n")
	sloppyEmitRows(&payload, pattern)
	if op.isInsert {
		payload.WriteString(op.placement.header() + "\n")
		sloppyEmitRows(&payload, strings.TrimSuffix(op.rewriteText, "\n"))
		return payload.String()
	}
	if all {
		payload.WriteString("@@:repn\n")
	} else {
		payload.WriteString("@@:rep\n")
	}
	if !op.delete {
		sloppyEmitRows(&payload, op.rewriteText)
	}
	return payload.String()
}

var (
	endPatchRowWords = []string{"end", "patch"}
)

// isEndPatchCloserRow matches /^\*{3}[ \t]+end[ \t]+patch\s*$/i.
func isEndPatchCloserRow(row string) bool {
	rest, ok := strings.CutPrefix(row, "***")
	if !ok {
		return false
	}
	rest = strings.TrimRightFunc(rest, unicode.IsSpace)
	for _, word := range endPatchRowWords {
		trimmed := strings.TrimLeft(rest, " \t")
		if len(trimmed) == len(rest) {
			return false
		}
		if len(trimmed) < len(word) || !strings.EqualFold(trimmed[:len(word)], word) {
			return false
		}
		rest = trimmed[len(word):]
	}
	return rest == ""
}

// opensPatchEnvelope matches /^\s*\*{3}[ \t]+begin[ \t]+patch[ \t]*\r?(?:\n|$)/i.
func opensPatchEnvelope(input string) bool {
	s := strings.TrimLeftFunc(input, unicode.IsSpace)
	line := s
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		line = s[:idx]
	}
	line = strings.TrimSuffix(line, "\r")
	rest, ok := strings.CutPrefix(line, "***")
	if !ok {
		return false
	}
	for _, word := range []string{"begin", "patch"} {
		trimmed := strings.TrimLeft(rest, " \t")
		if len(trimmed) == len(rest) || len(trimmed) < len(word) || !strings.EqualFold(trimmed[:len(word)], word) {
			return false
		}
		rest = trimmed[len(word):]
	}
	return strings.TrimLeft(rest, " \t") == ""
}

// stripTrailingEndPatch returns input without one trailing `*** End Patch`
// row (and blank or fence rows after it). Codex-trained models close freeform
// input with that row whatever format the tool speaks; a payload that opened
// with `*** Begin Patch` owns its closer and is returned as written.
// upstream: packages/ai/src/providers/grammar.ts (customToolInput)
func stripTrailingEndPatch(input string) string {
	if input == "" || opensPatchEnvelope(input) {
		return input
	}
	for end := len(input); end > 0; {
		start := strings.LastIndexByte(input[:end], '\n') + 1
		row := input[start:end]
		if isEndPatchCloserRow(row) {
			return input[:start]
		}
		if strings.TrimSpace(row) != "" && !isSloppyFence(row) {
			break
		}
		end = start - 1
	}
	return input
}

func isCharBoundary(s string, i int) bool {
	if i == 0 || i == len(s) {
		return true
	}
	if i < 0 || i > len(s) {
		return false
	}
	return utf8.RuneStart(s[i])
}
