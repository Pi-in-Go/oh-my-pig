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
