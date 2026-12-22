package files

import (
	"strconv"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
)

// FileDisplayMode says how file-like output (read, grep, ast tools) prefixes
// its rows. HashLines means `[path#TAG]` headers and `LINE:TEXT` rows, which
// only the hashline edit mode can consume; every other edit mode reads plain
// text. LineNumbers is the readLineNumbers setting: rows that are not
// hashline rows are then shown as `LINE|TEXT`.
// upstream: packages/coding-agent/src/utils/file-display-mode.ts
type FileDisplayMode struct {
	HashLines   bool
	LineNumbers bool
}

// ResolveFileDisplayMode computes the display mode from the session's
// `edit.mode` and `readLineNumbers` settings.
// upstream: packages/coding-agent/src/utils/file-display-mode.ts (resolveFileDisplayMode)
func ResolveFileDisplayMode(ctx sdk.Context) FileDisplayMode {
	return FileDisplayMode{
		HashLines:   EditMode(ctx) == "hashline",
		LineNumbers: readSettingBool(ctx, "readLineNumbers", false),
	}
}

func init() {
	hashline.AnchorsEnabled = func(ctx sdk.Context) bool { return ResolveFileDisplayMode(ctx).HashLines }
}

// rowPrefix is the row prefix of one read: none, hashline `N:` or plain `N|`.
type rowPrefix uint8

const (
	rowPrefixNone rowPrefix = iota
	rowPrefixHash
	rowPrefixNumber
)

// rows resolves the prefix for a read. A raw read has none; an immutable
// source has no edit path that could consume anchors, so it never gets
// hashline rows.
func (m FileDisplayMode) rows(raw, immutable bool) rowPrefix {
	switch {
	case raw:
		return rowPrefixNone
	case m.HashLines && !immutable:
		return rowPrefixHash
	case m.LineNumbers:
		return rowPrefixNumber
	default:
		return rowPrefixNone
	}
}

func (p rowPrefix) any() bool { return p != rowPrefixNone }

func (p rowPrefix) line(n int, text string) string {
	switch p {
	case rowPrefixHash:
		return hashline.FormatNumberedLine(n, text)
	case rowPrefixNumber:
		return strconv.Itoa(n) + "|" + text
	default:
		return text
	}
}

// lines prefixes each row of text, numbering from start.
// upstream: packages/coding-agent/src/tools/read-format.ts (formatTextWithMode)
func (p rowPrefix) lines(text string, start int) string {
	switch p {
	case rowPrefixHash:
		return hashline.FormatNumberedLines(text, start)
	case rowPrefixNumber:
		rows := strings.Split(text, "\n")
		for i, row := range rows {
			rows[i] = strconv.Itoa(start+i) + "|" + row
		}
		return strings.Join(rows, "\n")
	default:
		return text
	}
}

const (
	readRawLineHash   = "- :raw verbatim without anchors/prefixes (skips the display-width limit); combine :2-4:raw or :raw:2-4 for exactly those lines.\n"
	readRawLineNumber = "- :raw verbatim without line prefixes (skips the display-width limit); combine :2-4:raw or :raw:2-4 for exactly those lines.\n"
	readRawLinePlain  = "- :raw verbatim (skips the display-width limit); combine :2-4:raw or :raw:2-4 for exactly those lines.\n"
	readSelectedLine  = "- Selected file: `[foo.ts#1A2B]` snapshot+lines. Copy `[FILENAME#TAG]` for anchored edits; NEVER invent tag.\n"
)

// ReadDescriptionForMode renders the `read` tool description for a display
// mode. read.md holds the hashline rendering; the other two differ in the
// `:raw` line and drop the line about snapshot tags, which only hashline
// output has.
// upstream: packages/coding-agent/src/prompts/tools/read.md (IS_HL_MODE, HAS_LINE_NUMBERS)
func ReadDescriptionForMode(mode FileDisplayMode) string {
	text := readDescription
	if !mode.HashLines {
		raw := readRawLinePlain
		if mode.LineNumbers {
			raw = readRawLineNumber
		}
		text = strings.Replace(text, readRawLineHash, raw, 1)
		text = strings.Replace(text, readSelectedLine, "", 1)
	}
	return strings.TrimSpace(text)
}
