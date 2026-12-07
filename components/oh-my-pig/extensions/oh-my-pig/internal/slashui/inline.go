package slashui

import (
	"fmt"
	"strings"
	"unicode"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// upstream: packages/coding-agent/src/autocomplete/emoji-completion.ts
// upstream: packages/coding-agent/src/autocomplete/mention-completion.ts

type emojiEntry struct {
	name  string
	glyph string
}

// commonEmojis covers the most frequently used shortcodes for `:emoji:` completion.
var commonEmojis = []emojiEntry{
	{"+1", "👍"}, {"-1", "👎"}, {"100", "💯"}, {"sparkles", "✨"}, {"rocket", "🚀"},
	{"fire", "🔥"}, {"bug", "🐛"}, {"wrench", "🔧"}, {"hammer", "🔨"}, {"gear", "⚙️"},
	{"check", "✅"}, {"white_check_mark", "✅"}, {"x", "❌"}, {"warning", "⚠️"}, {"info", "ℹ️"},
	{"bulb", "💡"}, {"memo", "📝"}, {"book", "📖"}, {"bookmark", "🔖"}, {"link", "🔗"},
	{"lock", "🔒"}, {"key", "🔑"}, {"shield", "🛡️"}, {"zap", "⚡"}, {"star", "⭐"},
	{"heart", "❤️"}, {"eyes", "👀"}, {"thinking", "🤔"}, {"tada", "🎉"}, {"party", "🥳"},
	{"clap", "👏"}, {"wave", "👋"}, {"pray", "🙏"}, {"muscle", "💪"}, {"brain", "🧠"},
	{"robot", "🤖"}, {"package", "📦"}, {"truck", "🚚"}, {"hourglass", "⏳"}, {"stopwatch", "⏱️"},
	{"clock", "🕐"}, {"calendar", "📅"}, {"chart", "📊"}, {"mag", "🔍"}, {"telescope", "🔭"},
	{"test_tube", "🧪"}, {"microscope", "🔬"}, {"broom", "🧹"}, {"recycle", "♻️"}, {"trash", "🗑️"},
	{"folder", "📁"}, {"file", "📄"}, {"pushpin", "📌"}, {"paperclip", "📎"}, {"scissors", "✂️"},
	{"globe", "🌐"}, {"terminal", "💻"}, {"keyboard", "⌨️"}, {"compass", "🧭"}, {"map", "🗺️"},
	{"target", "🎯"}, {"flag", "🚩"}, {"bell", "🔔"}, {"megaphone", "📣"}, {"speech_balloon", "💬"},
	{"smile", "😄"}, {"grin", "😁"}, {"joy", "😂"}, {"sunglasses", "😎"}, {"shrug", "🤷"},
	{"skull", "💀"}, {"ghost", "👻"}, {"alien", "👽"}, {"ship", "🚢"}, {"anchor", "⚓"},
}

// matchInlineTrigger checks whether the cursor is on an inline `:emoji` or
// `^model` token (preceded by start-of-line or whitespace).
func matchInlineTrigger(lines []string, cursorLine, cursorCol int) (kind byte, query, fullPrefix string, ok bool) {
	if cursorLine < 0 || cursorLine >= len(lines) {
		return 0, "", "", false
	}
	line := lines[cursorLine]
	byteCol := utf16ToByteOffset(line, cursorCol)
	before := line[:byteCol]
	if before == "" {
		return 0, "", "", false
	}
	// Walk backwards to the start of the current whitespace-delimited token.
	start := len(before)
	for start > 0 {
		ch := before[start-1]
		if ch == ' ' || ch == '\t' {
			break
		}
		start--
	}
	tok := before[start:]
	if len(tok) < 2 {
		return 0, "", "", false
	}
	switch tok[0] {
	case ':':
		q := tok[1:]
		// Require at least 2 chars after `:` (or 1 char if `+`/`-`) and no second `:`
		if strings.ContainsRune(q, ':') {
			return 0, "", "", false
		}
		if len(q) < 2 && q != "+" && q != "-" {
			return 0, "", "", false
		}
		for _, r := range q {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '+' && r != '-' {
				return 0, "", "", false
			}
		}
		return ':', strings.ToLower(q), tok, true
	case '^':
		q := tok[1:]
		return '^', strings.ToLower(q), tok, true
	default:
		return 0, "", "", false
	}
}

func emojiSuggestions(query, fullPrefix string) *sdk.AutocompleteSuggestions {
	var items []sdk.AutocompleteItem
	for _, e := range commonEmojis {
		if strings.HasPrefix(e.name, query) {
			items = append(items, sdk.AutocompleteItem{
				Value:       e.glyph,
				Label:       fmt.Sprintf("%s :%s:", e.glyph, e.name),
				Description: e.name,
			})
		}
	}
	for _, e := range commonEmojis {
		if !strings.HasPrefix(e.name, query) && strings.Contains(e.name, query) {
			items = append(items, sdk.AutocompleteItem{
				Value:       e.glyph,
				Label:       fmt.Sprintf("%s :%s:", e.glyph, e.name),
				Description: e.name,
			})
		}
	}
	if len(items) == 0 {
		return nil
	}
	if len(items) > 15 {
		items = items[:15]
	}
	return &sdk.AutocompleteSuggestions{
		Items:  items,
		Prefix: fullPrefix,
	}
}

func modelMentionSuggestions(ctx sdk.Context, query, fullPrefix string) *sdk.AutocompleteSuggestions {
	models, err := ctx.ModelRegistry().GetAvailable()
	if err != nil || len(models) == 0 {
		return nil
	}
	var items []sdk.AutocompleteItem
	for _, m := range models {
		id, _ := m["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		provider, _ := m["provider"].(string)
		name, _ := m["name"].(string)
		qual := id
		if provider != "" {
			qual = provider + "/" + id
		}
		hay := strings.ToLower(qual + " " + name)
		if query != "" && !strings.Contains(hay, query) {
			continue
		}
		desc := name
		if desc == "" {
			desc = provider
		}
		items = append(items, sdk.AutocompleteItem{
			Value:       "^" + qual + " ",
			Label:       "^" + qual,
			Description: desc,
			Icon:        "⬢",
		})
		if len(items) >= 20 {
			break
		}
	}
	if len(items) == 0 {
		return nil
	}
	return &sdk.AutocompleteSuggestions{
		Items:  items,
		Prefix: fullPrefix,
	}
}

func applyInlinePrefixCompletion(lines []string, cursorLine, cursorCol int, replacement, prefix string) sdk.AutocompleteCompletion {
	outLines := append([]string(nil), lines...)
	if cursorLine < 0 || cursorLine >= len(outLines) {
		return sdk.AutocompleteCompletion{Lines: outLines, CursorLine: cursorLine, CursorCol: cursorCol}
	}
	line := outLines[cursorLine]
	byteCol := utf16ToByteOffset(line, cursorCol)
	startByte := byteCol - len(prefix)
	if startByte < 0 {
		startByte = 0
	}
	newLine := line[:startByte] + replacement + line[byteCol:]
	outLines[cursorLine] = newLine
	newCursorCol := byteOffsetToUTF16(newLine, startByte+len(replacement))
	return sdk.AutocompleteCompletion{
		Lines:      outLines,
		CursorLine: cursorLine,
		CursorCol:  newCursorCol,
	}
}
