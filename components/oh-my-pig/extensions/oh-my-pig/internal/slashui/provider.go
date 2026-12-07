package slashui

import (
	"strings"
	"sync"
	"unicode"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// State is wired by the integrator (`wiring.go`) to supply live session state
// for dynamic slash-command descriptions. Nil-safe when unset.
var State *LiveStateProvider

var (
	installedMu sync.Mutex
	installed   = make(map[*sdk.Extension]bool)
)

// Register attaches the omp slash-command autocomplete provider wrapper to e.
// It installs the wrapper once per interactive TUI session via
// ctx.AddAutocompleteProvider.
func Register(e *sdk.Extension) {
	if e == nil {
		return
	}
	e.OnSessionStart(func(ctx sdk.Context, _ map[string]any) (any, error) {
		if !ctx.HasUI() || ctx.Mode() != "tui" {
			return nil, nil
		}
		installedMu.Lock()
		if installed[e] {
			installedMu.Unlock()
			return nil, nil
		}
		installed[e] = true
		installedMu.Unlock()

		_ = ctx.AddAutocompleteProvider(func(_ sdk.Context, base *sdk.AutocompleteProvider) (*sdk.AutocompleteProvider, error) {
			return WrapProvider(base, State), nil
		})
		return nil, nil
	})
	e.OnEvent(sdk.EventInput, func(_ sdk.Context, data map[string]any) (any, error) {
		text, _ := data["text"].(string)
		trimmed := strings.TrimSpace(text)
		if strings.HasPrefix(trimmed, "/") && len(trimmed) > 1 {
			fields := strings.Fields(trimmed[1:])
			if len(fields) > 0 && fields[0] != "" {
				RecordCommandUsage(fields[0], 0)
			}
		}
		return nil, nil
	})
}

// WrapProvider wraps base with omp 19.4.7 slash-command ordering, icons,
// live descriptions, `[t]` tag stripping, `skill:` collapsing, and ranking.
// Non-slash completions (`@` files, slash arguments, Tab file paths) pass
// through to base unchanged.
func WrapProvider(base *sdk.AutocompleteProvider, state *LiveStateProvider) *sdk.AutocompleteProvider {
	if base == nil {
		return nil
	}
	triggers := append([]string(nil), base.TriggerCharacters...)
	for _, ch := range []string{":", "^", "#"} {
		found := false
		for _, existing := range triggers {
			if existing == ch {
				found = true
				break
			}
		}
		if !found {
			triggers = append(triggers, ch)
		}
	}
	wrapped := &sdk.AutocompleteProvider{
		TriggerCharacters:           triggers,
		ShouldTriggerFileCompletion: base.ShouldTriggerFileCompletion,
	}

	// Cache the unfiltered base slash items from the latest `/` query (or fetch
	// them on demand if the first query already has a typed prefix like `/mo`).
	var (
		mu          sync.Mutex
		cachedSlash []sdk.AutocompleteItem
	)

	getAllBaseSlashItems := func(ctx sdk.Context, force bool) ([]sdk.AutocompleteItem, error) {
		if base.GetSuggestions == nil {
			return nil, nil
		}
		sugg, err := base.GetSuggestions(ctx, []string{"/"}, 0, 1, force)
		if err != nil || sugg == nil {
			return nil, err
		}
		mu.Lock()
		cachedSlash = sugg.Items
		mu.Unlock()
		return sugg.Items, nil
	}

	wrapped.GetSuggestions = func(ctx sdk.Context, lines []string, cursorLine, cursorCol int, force bool) (*sdk.AutocompleteSuggestions, error) {
		if base.GetSuggestions == nil {
			return nil, nil
		}
		slashPrefix, fullPrefix, isSlashName := parseLeadingSlashName(lines, cursorLine, cursorCol)
		if !isSlashName {
			if scopeID, q, pfx, ok := matchAtMention(lines, cursorLine, cursorCol); ok {
				return buildMentionSuggestions(ctx, base, lines, cursorLine, cursorCol, force, scopeID, q, pfx), nil
			}
			if kind, q, pfx, ok := matchInlineTrigger(lines, cursorLine, cursorCol); ok {
				switch kind {
				case ':':
					if s := emojiSuggestions(q, pfx); s != nil {
						return s, nil
					}
				case '^':
					if s := modelMentionSuggestions(ctx, q, pfx); s != nil {
						return s, nil
					}
				}
			}
			if pfx, query, ok := matchPromptActionPrefix(lines, cursorLine, cursorCol); ok {
				if s := promptActionSuggestions(query, pfx); s != nil {
					return s, nil
				}
			}
			return base.GetSuggestions(ctx, lines, cursorLine, cursorCol, force)
		}

		// For a leading `/<prefix>` token, query the full base command list on
		// bare `/` (or if not yet cached) so omp's ranking sees description matches
		// and aliases that PiG's name-only fuzzy filter would have dropped.
		var rawItems []sdk.AutocompleteItem
		if slashPrefix == "" {
			sugg, err := base.GetSuggestions(ctx, lines, cursorLine, cursorCol, force)
			if err != nil || sugg == nil {
				return sugg, err
			}
			mu.Lock()
			cachedSlash = sugg.Items
			mu.Unlock()
			rawItems = sugg.Items
		} else {
			mu.Lock()
			rawItems = cachedSlash
			mu.Unlock()
			if len(rawItems) == 0 {
				var err error
				rawItems, err = getAllBaseSlashItems(ctx, force)
				if err != nil {
					return nil, err
				}
			}
		}

		if len(rawItems) == 0 {
			return base.GetSuggestions(ctx, lines, cursorLine, cursorCol, force)
		}

		snap := newSnapshot(ctx, state)
		sourceByName := commandSourceMap(ctx)
		entries := buildCandidates(rawItems, sourceByName, snap)
		usageScores := loadCommandUsageScores("", 0)
		ranked := rankSlashCommandsWithUsage(entries, strings.ToLower(slashPrefix), usageScores)
		if len(ranked) == 0 {
			// If nothing matched as a command and the prefix contains another `/`,
			// fall through to base (could be an absolute path like `/tmp/foo`).
			if strings.Contains(slashPrefix, "/") {
				return base.GetSuggestions(ctx, lines, cursorLine, cursorCol, force)
			}
			return nil, nil
		}
		return &sdk.AutocompleteSuggestions{
			Items:  ranked,
			Prefix: fullPrefix,
		}, nil
	}

	wrapped.ApplyCompletion = func(ctx sdk.Context, lines []string, cursorLine, cursorCol int, item sdk.AutocompleteItem, prefix string) (sdk.AutocompleteCompletion, error) {
		// The collapsed `skill:` namespace row completes to `/skill:` WITHOUT a
		// trailing space so the popup immediately expands to individual skills,
		// matching omp autocomplete.ts:760-772.
		if item.Value == skillNamespace && strings.HasPrefix(strings.TrimLeftFunc(prefix, unicode.IsSpace), "/") {
			return applySkillNamespaceCompletion(lines, cursorLine, cursorCol, prefix), nil
		}
		if strings.HasPrefix(prefix, "@") {
			if item.Value == mentionTabRowValue {
				scopeID, _, _, _ := matchAtMention(lines, cursorLine, cursorCol)
				return applyInlinePrefixCompletion(lines, cursorLine, cursorCol, nextMentionScopePrefix(scopeID), prefix), nil
			}
			if item.Value == mentionEmptyRowValue {
				return sdk.AutocompleteCompletion{Lines: lines, CursorLine: cursorLine, CursorCol: cursorCol}, nil
			}
			if strings.HasPrefix(item.Value, "^") || strings.HasPrefix(item.Value, "session://") ||
				strings.HasPrefix(item.Value, "git://") || strings.HasPrefix(item.Value, "mcp://") ||
				strings.HasPrefix(item.Value, "ssh://") || strings.HasPrefix(item.Value, "@s:") {
				return applyInlinePrefixCompletion(lines, cursorLine, cursorCol, item.Value, prefix), nil
			}
		}
		if strings.HasPrefix(prefix, "#") {
			return applyPromptActionCompletion(ctx, lines, cursorLine, cursorCol, item, prefix), nil
		}
		if strings.HasPrefix(prefix, ":") || strings.HasPrefix(prefix, "^") {
			return applyInlinePrefixCompletion(lines, cursorLine, cursorCol, item.Value, prefix), nil
		}
		if base.ApplyCompletion == nil {
			return sdk.AutocompleteCompletion{Lines: lines, CursorLine: cursorLine, CursorCol: cursorCol}, nil
		}
		return base.ApplyCompletion(ctx, lines, cursorLine, cursorCol, item, prefix)
	}

	return wrapped
}

// parseLeadingSlashName checks whether the cursor is inside a leading `/<token>`
// command-name token (no space after `/`, only leading whitespace before `/`).
// cursorCol is in UTF-16 code units as in sdk.AutocompleteProvider.
func parseLeadingSlashName(lines []string, cursorLine, cursorCol int) (token, fullPrefix string, ok bool) {
	if cursorLine < 0 || cursorLine >= len(lines) {
		return "", "", false
	}
	line := lines[cursorLine]
	byteCol := utf16ToByteOffset(line, cursorCol)
	before := line[:byteCol]
	trimmed := strings.TrimLeftFunc(before, unicode.IsSpace)
	if !strings.HasPrefix(trimmed, "/") {
		return "", "", false
	}
	if strings.ContainsAny(trimmed, " \t") {
		return "", "", false
	}
	return trimmed[1:], trimmed, true
}

func applySkillNamespaceCompletion(lines []string, cursorLine, cursorCol int, prefix string) sdk.AutocompleteCompletion {
	if cursorLine < 0 || cursorLine >= len(lines) {
		return sdk.AutocompleteCompletion{Lines: lines, CursorLine: cursorLine, CursorCol: cursorCol}
	}
	line := lines[cursorLine]
	byteCol := utf16ToByteOffset(line, cursorCol)
	beforeCursor := line[:byteCol]
	afterCursor := line[byteCol:]

	slashIdx := strings.IndexByte(beforeCursor, '/')
	if slashIdx < 0 {
		slashIdx = 0
	}
	beforeSlash := beforeCursor[:slashIdx]
	insert := "/" + skillNamespace
	newLine := beforeSlash + insert + afterCursor
	out := make([]string, len(lines))
	copy(out, lines)
	out[cursorLine] = newLine
	return sdk.AutocompleteCompletion{
		Lines:      out,
		CursorLine: cursorLine,
		CursorCol:  byteOffsetToUTF16(newLine, len(beforeSlash)+len(insert)),
	}
}

func commandSourceMap(ctx sdk.Context) map[string]string {
	cmds, err := ctx.GetCommands()
	if err != nil || len(cmds) == 0 {
		return nil
	}
	m := make(map[string]string, len(cmds))
	for _, c := range cmds {
		m[c.Name] = c.Source
	}
	return m
}

func buildCandidates(raw []sdk.AutocompleteItem, sourceByName map[string]string, snap *snapshot) []candidateEntry {
	presentNames := make(map[string]bool, len(raw))
	for _, item := range raw {
		n := item.Value
		if n == "" {
			n = item.Label
		}
		if n != "" {
			presentNames[n] = true
		}
	}
	entries := make([]candidateEntry, 0, len(raw))
	for i, item := range raw {
		name := item.Value
		if name == "" {
			name = item.Label
		}
		if name == "" {
			continue
		}
		// Hide standalone alias commands (e.g. "cd" when "move" is present, "rewind"
		// when "branch" is present) so they only surface through omp's alias matching
		// on the primary entry, never as duplicate rows.
		if isStandaloneAliasOfOmpPrimary(name) {
			if primary, ok := ompAliasToSpec[name]; ok && presentNames[primary.name] {
				continue
			}
		}
		source := sourceByName[name]
		spec, hasSpec := lookupSpec(name)
		// Strip PiG's [t]/[u]/[p] source provenance tag from descriptions.
		desc := stripSourceTag(item.Description)
		// Strip PiG's "<arg> — " argument hint prefix when omp has a canonical
		// description or live description for this command (e.g. model).
		if hasSpec && spec.desc != "" {
			// Use omp's canonical static description for shared commands so
			// description-match ranking and static display text match omp 19.4.7.
			desc = spec.desc
		}

		liveDesc := ""
		if snap != nil {
			liveDesc = snap.liveDescription(name)
		}

		order, isShared := canonicalOrder(name)
		icon := iconForCommand(name, source)

		label := item.Label
		if label == "" {
			label = name
		}

		entries = append(entries, candidateEntry{
			name:       name,
			label:      label,
			staticDesc: desc,
			liveDesc:   liveDesc,
			icon:       icon,
			aliases:    spec.aliases,
			order:      order,
			isShared:   isShared,
			origIdx:    i,
		})
	}
	return entries
}

func utf16ToByteOffset(s string, col int) int {
	if col <= 0 {
		return 0
	}
	units := 0
	for i, r := range s {
		if units >= col {
			return i
		}
		units++
		if r > 0xffff {
			units++
		}
	}
	return len(s)
}

func byteOffsetToUTF16(s string, byteOff int) int {
	if byteOff <= 0 {
		return 0
	}
	if byteOff > len(s) {
		byteOff = len(s)
	}
	units := 0
	for _, r := range s[:byteOff] {
		units++
		if r > 0xffff {
			units++
		}
	}
	return units
}
