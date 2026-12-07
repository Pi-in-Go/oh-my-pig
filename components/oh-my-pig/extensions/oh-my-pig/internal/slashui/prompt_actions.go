package slashui

import (
	"runtime"
	"sort"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Prompt-action (`#`) autocomplete provider matching omp 19.4.7.
// upstream:
//   - packages/coding-agent/src/autocomplete/tokens.ts:133-143 (getPromptActionPrefix)
//   - packages/coding-agent/src/autocomplete/prompt-actions.ts:316-338,475-529

type promptActionDef struct {
	id          string
	label       string
	description string
	keywords    []string
}

func defaultPromptActions() []promptActionDef {
	isMac := runtime.GOOS == "darwin"
	copyLineDesc := "Alt+Shift+L"
	copyPromptDesc := "Alt+Shift+C"
	undoDesc := "Ctrl+-/Ctrl+_"
	lineStartDesc := "Home/Ctrl+A"
	lineEndDesc := "End/Ctrl+E"
	if isMac {
		copyLineDesc = "⌥⇧L"
		copyPromptDesc = "⌥⇧C"
		undoDesc = "⌃-/⌃_"
		lineStartDesc = "Home/⌃A"
		lineEndDesc = "End/⌃E"
	}
	return []promptActionDef{
		{
			id:          "copy-line",
			label:       "Copy current line",
			description: copyLineDesc,
			keywords:    []string{"copy", "line", "clipboard", "current"},
		},
		{
			id:          "copy-prompt",
			label:       "Copy whole prompt",
			description: copyPromptDesc,
			keywords:    []string{"copy", "prompt", "clipboard", "message"},
		},
		{
			id:          "undo",
			label:       "Undo",
			description: undoDesc,
			keywords:    []string{"undo", "revert", "edit", "history"},
		},
		{
			id:          "cursor-message-end",
			label:       "Move cursor to message end",
			description: "Current message",
			keywords:    []string{"move", "cursor", "message", "end", "prompt", "last", "bottom"},
		},
		{
			id:          "cursor-message-start",
			label:       "Move cursor to message start",
			description: "Current message",
			keywords:    []string{"move", "cursor", "message", "start", "beginning", "prompt", "first", "top"},
		},
		{
			id:          "cursor-line-start",
			label:       "Move cursor to line start",
			description: lineStartDesc,
			keywords:    []string{"move", "cursor", "line", "start", "beginning", "home"},
		},
		{
			id:          "cursor-line-end",
			label:       "Move cursor to line end",
			description: lineEndDesc,
			keywords:    []string{"move", "cursor", "line", "end"},
		},
	}
}

// matchPromptActionPrefix mirrors omp's getPromptActionPrefix(textBeforeCursor):
// locates the last `#` before the cursor on the current line and succeeds when
// no whitespace appears between `#` and the cursor (and not inside a leading
// slash command's arguments).
func matchPromptActionPrefix(lines []string, cursorLine, cursorCol int) (fullPrefix, query string, ok bool) {
	if cursorLine < 0 || cursorLine >= len(lines) {
		return "", "", false
	}
	line := lines[cursorLine]
	byteCol := utf16ToByteOffset(line, cursorCol)
	before := line[:byteCol]
	// Inside a leading slash command's arguments, `#copy` stays literal.
	if cursorLine == 0 {
		trimmed := strings.TrimLeft(before, " \t")
		if strings.HasPrefix(trimmed, "/") && strings.ContainsAny(trimmed, " \t") {
			return "", "", false
		}
	}
	hashIdx := strings.LastIndexByte(before, '#')
	if hashIdx < 0 {
		return "", "", false
	}
	q := before[hashIdx+1:]
	if strings.ContainsAny(q, " \t\r\n") {
		return "", "", false
	}
	// Numeric `#123` is a GitHub ref, not a prompt action.
	if len(q) > 0 && isAllDigits(q) {
		return "", "", false
	}
	return before[hashIdx:], strings.ToLower(q), true
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func subsequenceMatchPrompt(query, text string) (int, bool) {
	if query == "" {
		return 0, true
	}
	qi := 0
	score := 0
	prev := -2
	for i := 0; i < len(text) && qi < len(query); i++ {
		if text[i] == query[qi] {
			if i == prev+1 {
				score += 4
			}
			if i == 0 || text[i-1] == ' ' {
				score += 3
			}
			score += 1
			prev = i
			qi++
		}
	}
	return score, qi == len(query)
}

func promptActionSuggestions(query, fullPrefix string) *sdk.AutocompleteSuggestions {
	type scored struct {
		item  sdk.AutocompleteItem
		score int
		idx   int
	}
	actions := defaultPromptActions()
	matches := make([]scored, 0, len(actions))
	for i, a := range actions {
		parts := make([]string, 0, 2+len(a.keywords))
		parts = append(parts, a.label, a.description)
		parts = append(parts, a.keywords...)
		searchable := strings.ToLower(strings.Join(parts, " "))
		sc, ok := subsequenceMatchPrompt(query, searchable)
		if !ok {
			continue
		}
		matches = append(matches, scored{
			item: sdk.AutocompleteItem{
				Value:       a.id,
				Label:       a.label,
				Description: a.description,
			},
			score: sc,
			idx:   i,
		})
	}
	if len(matches) == 0 {
		return nil
	}
	if query != "" {
		sort.SliceStable(matches, func(i, j int) bool {
			if matches[i].score != matches[j].score {
				return matches[i].score > matches[j].score
			}
			return matches[i].idx < matches[j].idx
		})
	}
	items := make([]sdk.AutocompleteItem, len(matches))
	for i, m := range matches {
		items[i] = m.item
	}
	return &sdk.AutocompleteSuggestions{
		Items:  items,
		Prefix: fullPrefix,
	}
}

func applyPromptActionCompletion(_ sdk.Context, lines []string, cursorLine, cursorCol int, item sdk.AutocompleteItem, prefix string) sdk.AutocompleteCompletion {
	// Strip the `#<query>` prefix from the current line, then apply the cursor action.
	comp := applyInlinePrefixCompletion(lines, cursorLine, cursorCol, "", prefix)
	switch item.Value {
	case "cursor-line-start":
		comp.CursorCol = 0
	case "cursor-line-end":
		if comp.CursorLine >= 0 && comp.CursorLine < len(comp.Lines) {
			comp.CursorCol = byteOffsetToUTF16(comp.Lines[comp.CursorLine], len(comp.Lines[comp.CursorLine]))
		}
	case "cursor-message-start":
		comp.CursorLine = 0
		comp.CursorCol = 0
	case "cursor-message-end":
		if len(comp.Lines) > 0 {
			last := len(comp.Lines) - 1
			comp.CursorLine = last
			comp.CursorCol = byteOffsetToUTF16(comp.Lines[last], len(comp.Lines[last]))
		}
	}
	return comp
}
