package web

import (
	"fmt"
	"sort"
	"strings"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

// Longest source snippet a search result shows whole; a longer one is cut to
// this many characters.
// upstream: packages/coding-agent/src/web/search/types.ts SNIPPET_CHARS
const snippetChars = 240

// WriteSpill saves full web_search excerpts to the session's local:// root and
// returns the local:// URL. Wired by wiring.go to shell.WriteSessionSpill.
var WriteSpill func(ctx sdk.Context, data []byte) (string, error)

// flattenLine collapses whitespace runs to one space and trims.
// upstream: packages/utils/src/format.ts:flattenLine
func flattenLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// codeFence wraps text in a fence longer than any backtick run inside it.
// upstream: packages/coding-agent/src/internal-urls/history-protocol.ts:codeFence
func webCodeFence(text, language string) string {
	longest, cur := 0, 0
	for i := 0; i < len(text); i++ {
		if text[i] == '`' {
			cur++
			if cur > longest {
				longest = cur
			}
		} else {
			cur = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + language + "\n" + text + "\n" + fence
}

// linkFullExcerpts appends a raw read range per source whose excerpt the result
// text shortened, reopening exactly the excerpt the provider returned. The
// spilled file holds each shortened source's one-line title and URL head
// outside the range so the range reads back the excerpt alone.
// upstream: packages/coding-agent/src/web/search/excerpts.ts:linkFullExcerpts
func linkFullExcerpts(text string, details SearchResultDetails, save func([]byte) (string, error)) string {
	if save == nil || details.Error != "" {
		return text
	}
	var spill strings.Builder
	line := 1
	type pointer struct{ index, from, to int }
	var ranges []pointer
	needsSeparator := false
	for i, src := range details.Response.Sources {
		if src.Snippet == "" || len([]rune(src.Snippet)) <= snippetChars {
			continue
		}
		if needsSeparator {
			spill.WriteString("\n")
			line++
		}
		needsSeparator = true
		spill.WriteString(flattenLine(fmt.Sprintf("[%d] %s %s", i+1, src.Title, src.URL)))
		spill.WriteString("\n")
		line++
		excerpt := src.Snippet
		if !strings.HasSuffix(excerpt, "\n") {
			excerpt += "\n"
		}
		lineCount := strings.Count(excerpt, "\n")
		spill.WriteString(excerpt)
		ranges = append(ranges, pointer{index: i + 1, from: line, to: line + lineCount - 1})
		line += lineCount
	}
	if len(ranges) == 0 {
		return text
	}
	url, err := save([]byte(spill.String()))
	if err != nil || url == "" {
		return text
	}
	pointers := make([]string, len(ranges))
	for i, r := range ranges {
		pointers[i] = fmt.Sprintf("[%d] %s:%d-%d:raw", r.index, url, r.from, r.to)
	}
	return text + "\n\nFull excerpts, no fetch needed:\n" + strings.Join(pointers, "\n")
}

// sortedStringKeys is a small deterministic key order helper for tests and formatting.
func sortedStringKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
