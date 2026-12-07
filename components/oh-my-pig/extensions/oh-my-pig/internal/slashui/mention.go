package slashui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Mention picker matching omp 19.4.7's `@` mention autocomplete popup:
// Category scope bar: ` · Files  ✦ Models  ≡ Chat  ⎇ Git  ⌁ MCP  ⇢ SSH  🔒 Secrets`
// Empty state row:    `No matching mentions`
// Scopes:
//   - `@` / `@<query>`            -> Files (default scope) + mixed matches when query != ""
//   - `@m:<query>` / `@model:`    -> Models
//   - `@chat:<query>`             -> Chat (peers / sessions)
//   - `@git:<query>`              -> Git (recent commits / branches)
//   - `@mcp:<query>`              -> MCP (configured MCP servers / resources)
//   - `@ssh:<query>`              -> SSH (configured SSH hosts)
//   - `@s:<query>` / `@secret:`   -> Secrets
//
// upstream: packages/coding-agent/src/autocomplete/mention-completion.ts
// upstream: packages/tui/src/components/editor.ts (omp.mention-picker)

const (
	mentionTabRowValue   = "__omp_mention_tabs__"
	mentionEmptyRowValue = "__omp_mention_empty__"
)

type mentionScope struct {
	id       string
	label    string
	glyph    string
	prefixes []string // canonical first, then aliases
}

var mentionScopes = []mentionScope{
	{id: "files", label: "Files", glyph: "·", prefixes: []string{"@"}},
	{id: "models", label: "Models", glyph: "✦", prefixes: []string{"@m:", "@model:", "@models:"}},
	{id: "chat", label: "Chat", glyph: "≡", prefixes: []string{"@chat:", "@session:", "@peer:"}},
	{id: "git", label: "Git", glyph: "⎇", prefixes: []string{"@git:"}},
	{id: "mcp", label: "MCP", glyph: "⌁", prefixes: []string{"@mcp:"}},
	{id: "ssh", label: "SSH", glyph: "⇢", prefixes: []string{"@ssh:"}},
	{id: "secrets", label: "Secrets", glyph: "🔒", prefixes: []string{"@s:", "@secret:", "@secrets:"}},
}

// formatMentionTabBar renders omp 19.4.7's mention category tab bar:
// ` · Files  ✦ Models  ≡ Chat  ⎇ Git  ⌁ MCP  ⇢ SSH  🔒 Secrets`
func formatMentionTabBar(activeScope string) (icon, label string) {
	// Upstream packages/coding-agent/src/ui/styles/composer/popup.ts:152-185
	// renders the scope bar starting at column 2 (`  · Files  ✦ Models ...`).
	// PiG's modern SelectList renders `prefix (2) + iconCell (widestIcon+1) + label`.
	// With file items having 1-col icons (`▸`, `·`), iconCell is 2 cols (`X `).
	// Placing the first scope glyph (`·`) in Icon and the remaining tabs in Label
	// aligns the tab bar at column 2 (`  · Files  ✦ Models ...`), matching upstream.
	var b strings.Builder
	for i, sc := range mentionScopes {
		if i == 0 {
			icon = sc.glyph
			b.WriteString(sc.label)
			continue
		}
		b.WriteString("  ")
		b.WriteString(sc.glyph)
		b.WriteByte(' ')
		b.WriteString(sc.label)
	}
	return icon, b.String()
}

// matchAtMention checks whether the cursor is inside an `@...` mention token
// (preceded by start-of-line, whitespace, or an opening wrapper).
// Returns (scopeID, query, fullPrefix, ok).
func matchAtMention(lines []string, cursorLine, cursorCol int) (scopeID, query, fullPrefix string, ok bool) {
	if cursorLine < 0 || cursorLine >= len(lines) {
		return "", "", "", false
	}
	line := lines[cursorLine]
	byteCol := utf16ToByteOffset(line, cursorCol)
	before := line[:byteCol]
	if before == "" {
		return "", "", "", false
	}
	start := len(before)
	for start > 0 {
		ch := before[start-1]
		if ch == ' ' || ch == '\t' || ch == '(' || ch == '[' || ch == '{' || ch == '<' || ch == '`' || ch == '"' || ch == '\'' {
			break
		}
		start--
	}
	tok := before[start:]
	if !strings.HasPrefix(tok, "@") {
		return "", "", "", false
	}
	lower := strings.ToLower(tok)
	for _, sc := range mentionScopes {
		if sc.id == "files" {
			continue
		}
		for _, pfx := range sc.prefixes {
			if strings.HasPrefix(lower, pfx) {
				return sc.id, tok[len(pfx):], tok, true
			}
		}
	}
	return "files", tok[1:], tok, true
}

// buildMentionSuggestions builds omp 19.4.7's `@` mention picker items.
// Always includes the category tab bar as the leading header row so the
// terminal popup displays `· Files  ✦ Models  ≡ Chat  ⎇ Git  ⌁ MCP  ⇢ SSH  🔒 Secrets`,
// followed by matching items or `No matching mentions`.
func buildMentionSuggestions(
	ctx sdk.Context,
	base *sdk.AutocompleteProvider,
	lines []string,
	cursorLine, cursorCol int,
	force bool,
	scopeID, query, fullPrefix string,
) *sdk.AutocompleteSuggestions {
	var items []sdk.AutocompleteItem

	switch scopeID {
	case "files":
		items = mentionFileItems(ctx, base, lines, cursorLine, cursorCol, force, query)
	case "models":
		items = mentionModelItems(ctx, query)
	case "chat":
		items = mentionChatItems(ctx, query)
	case "git":
		items = mentionGitItems(ctx, query)
	case "mcp":
		items = mentionMCPItems(ctx, query)
	case "ssh":
		items = mentionSSHItems(query)
	case "secrets":
		items = mentionSecretItems(ctx, query)
	}

	tabIcon, tabLabel := formatMentionTabBar(scopeID)
	tabRow := sdk.AutocompleteItem{
		Value: mentionTabRowValue,
		Icon:  tabIcon,
		Label: tabLabel,
	}

	out := make([]sdk.AutocompleteItem, 0, len(items)+2)
	out = append(out, tabRow)
	if len(items) == 0 {
		out = append(out, sdk.AutocompleteItem{
			Value: mentionEmptyRowValue,
			Label: "No matching mentions",
		})
	} else {
		out = append(out, items...)
	}

	return &sdk.AutocompleteSuggestions{
		Items:  out,
		Prefix: fullPrefix,
	}
}

func mentionFileItems(
	ctx sdk.Context,
	base *sdk.AutocompleteProvider,
	lines []string,
	cursorLine, cursorCol int,
	force bool,
	query string,
) []sdk.AutocompleteItem {
	// Upstream packages/coding-agent/src/autocomplete/mentions/sources/files.ts:
	// When query is empty (or ends with `/` or targets a directory), upstream reads
	// the target directory directly via readdir (excluding `.git`), resolves symlinks
	// to check isDirectory, and sorts directories before files, then by case-insensitive
	// name (localeCompare). When query is non-empty without a trailing slash, it falls
	// back to fuzzy/base file search.
	cwd := safeCwd(ctx)
	trimmedQ := strings.TrimSpace(query)
	if cwd != "" && (trimmedQ == "" || strings.HasSuffix(trimmedQ, "/") || trimmedQ == "." || trimmedQ == ".." || trimmedQ == "~") {
		if items := scanMentionDirectory(cwd, trimmedQ); len(items) > 0 {
			return items
		}
	}

	// Non-empty query: reuse base provider's fuzzy file search with omp's `▸` dir / `·` file icons.
	if base != nil && base.GetSuggestions != nil {
		if sugg, err := base.GetSuggestions(ctx, lines, cursorLine, cursorCol, force); err == nil && sugg != nil && len(sugg.Items) > 0 {
			out := make([]sdk.AutocompleteItem, 0, len(sugg.Items))
			for _, it := range sugg.Items {
				isDir := strings.HasSuffix(it.Label, "/") || strings.HasSuffix(it.Value, "/")
				if isDir {
					it.Icon = "▸"
					it.Description = "dir"
				} else {
					if it.Icon == "" {
						it.Icon = "·"
					}
					if it.Description == it.Label || it.Description == strings.TrimSuffix(it.Label, "/") {
						it.Description = ""
					}
				}
				out = append(out, it)
			}
			return out
		}
	}

	// Fallback: direct workspace directory scan filtered by query.
	if cwd == "" {
		return nil
	}
	return scanMentionDirectory(cwd, trimmedQ)
}

// scanMentionDirectory ports upstream mentions/sources/files.ts readdir + sort:
// excludes `.git`, resolves symlinks for isDirectory, sorts directories first
// then case-insensitive name (matching JS localeCompare).
func scanMentionDirectory(cwd, rawQuery string) []sdk.AutocompleteItem {
	q := strings.ReplaceAll(rawQuery, "\\", "/")
	searchDir := cwd
	displayDir := ""
	searchPrefix := q
	switch {
	case q == "" || q == "./" || q == "../" || q == "~" || q == "~/" || q == "/" || strings.HasSuffix(q, "/"):
		expanded := q
		if expanded == "~" {
			if h, err := os.UserHomeDir(); err == nil && h != "" {
				expanded = h
			}
			displayDir = "~/"
		} else if strings.HasPrefix(expanded, "~/") {
			if h, err := os.UserHomeDir(); err == nil && h != "" {
				expanded = filepath.Join(h, expanded[2:])
			}
			displayDir = q
		} else {
			displayDir = q
		}
		if filepath.IsAbs(expanded) {
			searchDir = expanded
		} else if expanded != "" {
			searchDir = filepath.Join(cwd, expanded)
		}
		searchPrefix = ""
	default:
		if idx := strings.LastIndexByte(q, '/'); idx >= 0 {
			dirPart := q[:idx+1]
			searchPrefix = q[idx+1:]
			displayDir = dirPart
			expanded := dirPart
			if strings.HasPrefix(expanded, "~/") {
				if h, err := os.UserHomeDir(); err == nil && h != "" {
					expanded = filepath.Join(h, expanded[2:])
				}
			}
			if filepath.IsAbs(expanded) {
				searchDir = expanded
			} else {
				searchDir = filepath.Join(cwd, expanded)
			}
		}
	}

	entries, err := os.ReadDir(searchDir)
	if err != nil {
		return nil
	}
	type dirEnt struct {
		name  string
		isDir bool
	}
	list := make([]dirEnt, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if name == ".git" {
			continue
		}
		isDir := e.IsDir()
		if e.Type()&os.ModeSymlink != 0 {
			st, err := os.Stat(filepath.Join(searchDir, name))
			if err != nil {
				continue
			}
			isDir = st.IsDir()
		}
		list = append(list, dirEnt{name: name, isDir: isDir})
	}
	slices.SortFunc(list, func(a, b dirEnt) int {
		if a.isDir != b.isDir {
			if a.isDir {
				return -1
			}
			return 1
		}
		al, bl := strings.ToLower(a.name), strings.ToLower(b.name)
		if al != bl {
			return strings.Compare(al, bl)
		}
		return strings.Compare(a.name, b.name)
	})

	lowerPfx := strings.ToLower(searchPrefix)
	var out []sdk.AutocompleteItem
	for _, e := range list {
		if lowerPfx != "" && !strings.HasPrefix(strings.ToLower(e.name), lowerPfx) {
			continue
		}
		relPath := displayDir + e.name
		label := e.name
		icon := "·"
		desc := ""
		if e.isDir {
			label += "/"
			relPath += "/"
			icon = "▸"
			desc = "dir"
		}
		val := "@" + relPath
		if strings.Contains(relPath, " ") {
			if e.isDir {
				val = `@"` + relPath
			} else {
				val = `@"` + relPath + `"`
			}
		}
		out = append(out, sdk.AutocompleteItem{
			Value:       val,
			Label:       label,
			Description: desc,
			Icon:        icon,
		})
		if len(out) >= 1000 {
			break
		}
	}
	return out
}

func mentionModelItems(ctx sdk.Context, query string) []sdk.AutocompleteItem {
	models, err := ctx.ModelRegistry().GetAvailable()
	if err != nil || len(models) == 0 {
		return nil
	}
	lowerQ := strings.ToLower(query)
	var out []sdk.AutocompleteItem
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
		if lowerQ != "" && !strings.Contains(strings.ToLower(qual+" "+name), lowerQ) {
			continue
		}
		label := name
		if label == "" {
			label = id
		}
		out = append(out, sdk.AutocompleteItem{
			Value:       "^" + qual + " ",
			Label:       label,
			Description: qual,
			Icon:        "✦",
		})
		if len(out) >= 20 {
			break
		}
	}
	return out
}

func mentionChatItems(ctx sdk.Context, query string) []sdk.AutocompleteItem {
	// List recent sessions from config home / sessions directory if available.
	ch := safeConfigHome(ctx)
	if ch == "" {
		return nil
	}
	sessDir := filepath.Join(ch, "sessions")
	entries, err := os.ReadDir(sessDir)
	if err != nil {
		return nil
	}
	lowerQ := strings.ToLower(query)
	var out []sdk.AutocompleteItem
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if lowerQ != "" && !strings.Contains(strings.ToLower(name), lowerQ) {
			continue
		}
		out = append(out, sdk.AutocompleteItem{
			Value: "session://" + strings.TrimSuffix(name, ".jsonl") + " ",
			Label: strings.TrimSuffix(name, ".jsonl"),
			Icon:  "≡",
		})
		if len(out) >= 15 {
			break
		}
	}
	return out
}

func mentionGitItems(ctx sdk.Context, query string) []sdk.AutocompleteItem {
	cwd := safeCwd(ctx)
	if cwd == "" {
		return nil
	}
	cmd := exec.Command("git", "log", "-n", "12", "--pretty=format:%h\t%s")
	cmd.Dir = cwd
	raw, err := cmd.Output()
	if err != nil {
		return nil
	}
	lowerQ := strings.ToLower(query)
	var out []sdk.AutocompleteItem
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		sha, subject, ok := strings.Cut(line, "\t")
		if !ok || sha == "" {
			continue
		}
		if lowerQ != "" && !strings.Contains(strings.ToLower(sha+" "+subject), lowerQ) {
			continue
		}
		out = append(out, sdk.AutocompleteItem{
			Value:       "git://commit/" + sha + " ",
			Label:       sha,
			Description: subject,
			Icon:        "⎇",
		})
	}
	return out
}

func mentionMCPItems(ctx sdk.Context, query string) []sdk.AutocompleteItem {
	servers, err := ctx.GetMcpServers()
	if err != nil || len(servers) == 0 {
		return nil
	}
	lowerQ := strings.ToLower(query)
	var out []sdk.AutocompleteItem
	for _, srv := range servers {
		name := strings.TrimSpace(srv.Name)
		if name == "" {
			continue
		}
		if lowerQ != "" && !strings.Contains(strings.ToLower(name), lowerQ) {
			continue
		}
		out = append(out, sdk.AutocompleteItem{
			Value:       "mcp://" + name + "/ ",
			Label:       name,
			Description: "MCP server",
			Icon:        "⌁",
		})
	}
	slices.SortFunc(out, func(a, b sdk.AutocompleteItem) int {
		return strings.Compare(a.Label, b.Label)
	})
	return out
}

func mentionSSHItems(query string) []sdk.AutocompleteItem {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(home, ".ssh", "config"))
	if err != nil {
		return nil
	}
	lowerQ := strings.ToLower(query)
	seen := map[string]bool{}
	var out []sdk.AutocompleteItem
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if len(trimmed) < 5 || !strings.EqualFold(trimmed[:4], "host") || !unicode.IsSpace(rune(trimmed[4])) {
			continue
		}
		for _, host := range strings.Fields(trimmed[4:]) {
			if strings.ContainsAny(host, "*?!") || seen[host] {
				continue
			}
			seen[host] = true
			if lowerQ != "" && !strings.Contains(strings.ToLower(host), lowerQ) {
				continue
			}
			out = append(out, sdk.AutocompleteItem{
				Value: "ssh://" + host + "/ ",
				Label: host,
				Icon:  "⇢",
			})
		}
	}
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

func mentionSecretItems(ctx sdk.Context, query string) []sdk.AutocompleteItem {
	// Read secret names (never values) from project/user secrets files if present.
	var paths []string
	if cwd := safeCwd(ctx); cwd != "" {
		paths = append(paths, filepath.Join(cwd, ".omp", "secrets"), filepath.Join(cwd, ".pig", "secrets"))
	}
	if ch := safeConfigHome(ctx); ch != "" {
		paths = append(paths, filepath.Join(ch, "secrets"))
	}
	lowerQ := strings.ToLower(query)
	seen := map[string]bool{}
	var out []sdk.AutocompleteItem
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			t := strings.TrimSpace(line)
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			key, _, ok := strings.Cut(t, "=")
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			if lowerQ != "" && !strings.Contains(strings.ToLower(key), lowerQ) {
				continue
			}
			out = append(out, sdk.AutocompleteItem{
				Value:       fmt.Sprintf("@s:%s ", key),
				Label:       key,
				Description: "secret",
				Icon:        "🔒",
			})
		}
	}
	return out
}

// nextMentionScopePrefix cycles `@` -> `@m:` -> `@chat:` -> `@git:` -> `@mcp:` -> `@ssh:` -> `@s:` -> `@`.
func nextMentionScopePrefix(currentScope string) string {
	for i, sc := range mentionScopes {
		if sc.id == currentScope {
			next := mentionScopes[(i+1)%len(mentionScopes)]
			return next.prefixes[0]
		}
	}
	return mentionScopes[1].prefixes[0]
}

func safeCwd(ctx sdk.Context) (cwd string) {
	defer func() {
		if recover() != nil {
			cwd = ""
		}
	}()
	return ctx.Cwd()
}

func safeConfigHome(ctx sdk.Context) (home string) {
	defer func() {
		if recover() != nil {
			home = ""
		}
	}()
	ch, err := ctx.ConfigHome()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(ch)
}
