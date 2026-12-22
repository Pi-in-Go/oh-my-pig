package skillshare

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"unicode"
)

// ManagedSkillProvenanceKey is the frontmatter key storing learned-skill provenance.
// upstream: packages/coding-agent/src/autolearn/managed-skills.ts:77
const ManagedSkillProvenanceKey = "x-omp-provenance"

var (
	managedSkillNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	multiTildeRE       = regexp.MustCompile(`~{2,}`)
)

// ManagedSkillProvenance records where a learned skill came from.
// upstream: packages/coding-agent/src/autolearn/managed-skills.ts:92-99
type ManagedSkillProvenance struct {
	Generator string   `json:"generator"`
	Created   string   `json:"created,omitempty"`
	Updated   string   `json:"updated"`
	Sessions  []string `json:"sessions"`
	Projects  []string `json:"projects"`
}

// ManagedSkillEntry describes one managed skill on disk.
// upstream: packages/coding-agent/src/autolearn/managed-skills.ts:366-371
type ManagedSkillEntry struct {
	Name        string
	Description string
	Path        string
	Provenance  *ManagedSkillProvenance
}

func isValidManagedSkillName(name string) bool {
	return managedSkillNameRE.MatchString(name)
}

func stripControlChars(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func isECMASpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ',
		'\u00A0', '\u1680',
		'\u2000', '\u2001', '\u2002', '\u2003', '\u2004', '\u2005', '\u2006', '\u2007', '\u2008', '\u2009', '\u200A',
		'\u2028', '\u2029', '\u202F', '\u205F', '\u3000', '\uFEFF':
		return true
	default:
		return false
	}
}

func sanitizeManagedDescription(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			b.WriteByte(' ')
			continue
		}
		if r == '<' || r == '>' || r == '`' {
			continue
		}
		b.WriteRune(r)
	}
	s := multiTildeRE.ReplaceAllString(b.String(), "~")
	var out strings.Builder
	out.Grow(len(s))
	inSpace := false
	for _, r := range s {
		if isECMASpace(r) {
			if out.Len() > 0 {
				inSpace = true
			}
			continue
		}
		if inSpace {
			out.WriteByte(' ')
			inSpace = false
		}
		out.WriteRune(r)
	}
	return out.String()
}

func provenanceString(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return stripControlChars(s)
}

func provenanceList(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		if strs, ok2 := v.([]string); ok2 {
			var out []string
			for _, s := range strs {
				if clean := stripControlChars(s); clean != "" {
					out = append(out, clean)
				}
			}
			return out
		}
		return nil
	}
	var out []string
	for _, item := range raw {
		if clean := provenanceString(item); clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

// ReadManagedSkillProvenance extracts provenance from raw-keyed frontmatter.
// upstream: packages/coding-agent/src/autolearn/managed-skills.ts:126-140
func ReadManagedSkillProvenance(frontmatter map[string]any) *ManagedSkillProvenance {
	if frontmatter == nil {
		return nil
	}
	raw, ok := frontmatter[ManagedSkillProvenanceKey]
	if !ok || raw == nil {
		return nil
	}
	record, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	gen := provenanceString(record["generator"])
	if gen != "manage_skill" && gen != "learn" {
		return nil
	}
	updated := provenanceString(record["updated"])
	if updated == "" {
		return nil
	}
	return &ManagedSkillProvenance{
		Generator: gen,
		Created:   provenanceString(record["created"]),
		Updated:   updated,
		Sessions:  provenanceList(record["sessions"]),
		Projects:  provenanceList(record["projects"]),
	}
}

// ListManagedSkills reads all valid managed skills from `<agentDir>/managed-skills`,
// sorted most recently updated first, then alphabetically by name.
// upstream: packages/coding-agent/src/autolearn/managed-skills.ts:378-410
func ListManagedSkills(agentDir string) ([]ManagedSkillEntry, error) {
	root := filepath.Join(agentDir, "managed-skills")
	dirents, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var entries []ManagedSkillEntry
	for _, dirent := range dirents {
		if !dirent.IsDir() || !isValidManagedSkillName(dirent.Name()) {
			continue
		}
		file := filepath.Join(root, dirent.Name(), "SKILL.md")
		data, err := os.ReadFile(file)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		fm, _, _ := ParseFrontmatter(string(data))
		prov := ReadManagedSkillProvenance(fm)
		desc := sanitizeManagedDescription(provenanceString(fm["description"]))
		entries = append(entries, ManagedSkillEntry{
			Name:        dirent.Name(),
			Description: desc,
			Path:        file,
			Provenance:  prov,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		ui, uj := "", ""
		if entries[i].Provenance != nil {
			ui = entries[i].Provenance.Updated
		}
		if entries[j].Provenance != nil {
			uj = entries[j].Provenance.Updated
		}
		if ui != uj {
			return ui > uj
		}
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}

// ShortenPath replaces a leading user home directory with `~`.
// upstream: packages/coding-agent/src/utils/render-utils.ts:353-360
func ShortenPath(filePath string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filePath
	}
	return ShortenPathWithHome(filePath, home)
}

// ShortenPathWithHome replaces a leading homeDir prefix with `~`.
func ShortenPathWithHome(filePath, homeDir string) string {
	if homeDir == "" || filePath == "" {
		return filePath
	}
	cleanHome := filepath.Clean(homeDir)
	cleanFile := filepath.Clean(filePath)
	if runtime.GOOS == "windows" {
		if strings.EqualFold(cleanFile, cleanHome) {
			return "~"
		}
		prefix := cleanHome
		if !strings.HasSuffix(prefix, `\`) && !strings.HasSuffix(prefix, "/") {
			prefix += string(filepath.Separator)
		}
		if len(cleanFile) > len(prefix) && strings.EqualFold(cleanFile[:len(prefix)], prefix) {
			return "~/" + filepath.ToSlash(cleanFile[len(prefix):])
		}
		return filePath
	}
	if cleanFile == cleanHome {
		return "~"
	}
	if strings.HasPrefix(cleanFile, cleanHome+"/") {
		return "~/" + cleanFile[len(cleanHome)+1:]
	}
	return filePath
}

// Pluralize returns the singular or plural English form of label for count.
// upstream: packages/utils/src/format.ts:143-148
func Pluralize(label string, count int) string {
	if count == 1 {
		return label
	}
	lower := strings.ToLower(label)
	for _, suf := range []string{"ch", "sh", "s", "x", "z"} {
		if strings.HasSuffix(lower, suf) {
			return label + "es"
		}
	}
	if len(lower) >= 2 && lower[len(lower)-1] == 'y' {
		prev := lower[len(lower)-2]
		if prev != 'a' && prev != 'e' && prev != 'i' && prev != 'o' && prev != 'u' {
			return label[:len(label)-1] + "ies"
		}
	}
	return label + "s"
}

// FormatManagedSkills renders the `/skills learned` provenance listing.
// upstream: packages/coding-agent/src/slash-commands/builtin-skills.ts:40-62
func FormatManagedSkills(agentDir string, entries []ManagedSkillEntry) string {
	home, _ := os.UserHomeDir()
	return FormatManagedSkillsWithHome(agentDir, home, entries)
}

// FormatManagedSkillsWithHome renders `/skills learned` using homeDir for `~` path shortening.
func FormatManagedSkillsWithHome(agentDir, homeDir string, entries []ManagedSkillEntry) string {
	root := ShortenPathWithHome(filepath.Join(agentDir, "managed-skills"), homeDir)
	if len(entries) == 0 {
		return fmt.Sprintf("No learned skills in %s.", root)
	}
	lines := []string{fmt.Sprintf("Learned skills (%s):", root)}
	for _, entry := range entries {
		desc := entry.Description
		if desc == "" {
			desc = "(no description)"
		}
		lines = append(lines, fmt.Sprintf("  %s — %s", entry.Name, desc))
		p := entry.Provenance
		if p == nil {
			lines = append(lines, "    no provenance recorded")
			continue
		}
		details := []string{fmt.Sprintf("updated %s via %s", sliceDate(p.Updated), p.Generator)}
		if p.Created != "" {
			details = append(details, fmt.Sprintf("created %s", sliceDate(p.Created)))
		}
		details = append(details, fmt.Sprintf("%d %s", len(p.Sessions), Pluralize("session", len(p.Sessions))))
		lines = append(lines, "    "+strings.Join(details, " · "))
		if len(p.Projects) > 0 {
			shortProjects := make([]string, len(p.Projects))
			for i, proj := range p.Projects {
				shortProjects[i] = ShortenPathWithHome(proj, homeDir)
			}
			lines = append(lines, "    projects: "+strings.Join(shortProjects, ", "))
		}
		if len(p.Sessions) > 0 {
			lines = append(lines, "    latest session: "+p.Sessions[len(p.Sessions)-1])
		}
	}
	return strings.Join(lines, "\n")
}

func sliceDate(s string) string {
	if len(s) <= 10 {
		return s
	}
	return s[:10]
}

// ─── YAML Frontmatter Parser (stdlib-only) ────────────────────────────────────

// ParseFrontmatter extracts leading `---` YAML frontmatter (including nested maps and lists)
// and returns the frontmatter map and markdown body.
func ParseFrontmatter(content string) (map[string]any, string, error) {
	s := strings.TrimPrefix(content, "\uFEFF")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if !strings.HasPrefix(s, "---\n") && s != "---" {
		return map[string]any{}, s, nil
	}
	rest := ""
	if len(s) > 4 {
		rest = s[4:]
	}
	lines := strings.Split(rest, "\n")
	endIdx := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "---" {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return nil, "", errors.New("unterminated YAML frontmatter")
	}
	fmLines := lines[:endIdx]
	body := strings.Join(lines[endIdx+1:], "\n")
	val, _, err := parseYAMLMapping(fmLines, 0, 0)
	if err != nil {
		return nil, "", err
	}
	return val, body, nil
}

func yamlIndent(line string) int {
	n := 0
	for n < len(line) && line[n] == ' ' {
		n++
	}
	return n
}

func findYAMLColon(s string) int {
	inSingle := false
	inDouble := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			if i == 0 || s[i-1] != '\\' {
				inDouble = !inDouble
			}
			continue
		}
		if !inSingle && !inDouble && c == ':' {
			if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
				return i
			}
		}
	}
	return -1
}

func stripYAMLComment(s string) string {
	inSingle := false
	inDouble := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle && (i == 0 || s[i-1] != '\\') {
			inDouble = !inDouble
			continue
		}
		if !inSingle && !inDouble && c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

func unquoteYAMLScalar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		inner := s[1 : len(s)-1]
		var b strings.Builder
		b.Grow(len(inner))
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' && i+1 < len(inner) {
				i++
				switch inner[i] {
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				case '\\':
					b.WriteByte('\\')
				case '"':
					b.WriteByte('"')
				default:
					b.WriteByte(inner[i])
				}
				continue
			}
			b.WriteByte(inner[i])
		}
		return b.String()
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}

func parseYAMLScalarOrFlow(raw string) any {
	s := stripYAMLComment(raw)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		inner := strings.TrimSpace(s[1 : len(s)-1])
		if inner == "" {
			return []any{}
		}
		var out []any
		for _, part := range splitFlowItems(inner) {
			out = append(out, unquoteYAMLScalar(part))
		}
		return out
	}
	return unquoteYAMLScalar(s)
}

func splitFlowItems(s string) []string {
	var out []string
	var cur strings.Builder
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle && (i == 0 || s[i-1] != '\\') {
			inDouble = !inDouble
		} else if c == ',' && !inSingle && !inDouble {
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		out = append(out, strings.TrimSpace(cur.String()))
	}
	return out
}

func nextNonBlankLine(lines []string, start int) (int, bool) {
	for i := start; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t != "" && !strings.HasPrefix(t, "#") {
			return i, true
		}
	}
	return len(lines), false
}

func parseYAMLMapping(lines []string, start, minIndent int) (map[string]any, int, error) {
	out := make(map[string]any)
	i := start
	for i < len(lines) {
		raw := lines[i]
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			i++
			continue
		}
		indent := yamlIndent(raw)
		if indent < minIndent {
			break
		}
		if indent > minIndent && len(out) > 0 {
			break
		}
		if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			break
		}
		colon := findYAMLColon(trimmed)
		if colon < 0 {
			i++
			continue
		}
		key := unquoteYAMLScalar(strings.TrimSpace(trimmed[:colon]))
		valPart := strings.TrimSpace(trimmed[colon+1:])
		i++
		if valPart != "" && !strings.HasPrefix(valPart, "#") {
			out[key] = parseYAMLScalarOrFlow(valPart)
			continue
		}
		nextIdx, ok := nextNonBlankLine(lines, i)
		if !ok {
			out[key] = ""
			i = nextIdx
			continue
		}
		nextIndent := yamlIndent(lines[nextIdx])
		nextTrimmed := strings.TrimSpace(lines[nextIdx])
		if nextIndent > indent {
			if strings.HasPrefix(nextTrimmed, "- ") || nextTrimmed == "-" {
				seq, after := parseYAMLSequence(lines, nextIdx, nextIndent)
				out[key] = seq
				i = after
				continue
			}
			subMap, after, err := parseYAMLMapping(lines, nextIdx, nextIndent)
			if err != nil {
				return nil, i, err
			}
			out[key] = subMap
			i = after
			continue
		}
		if nextIndent == indent && (strings.HasPrefix(nextTrimmed, "- ") || nextTrimmed == "-") {
			seq, after := parseYAMLSequence(lines, nextIdx, nextIndent)
			out[key] = seq
			i = after
			continue
		}
		out[key] = ""
	}
	return out, i, nil
}

func parseYAMLSequence(lines []string, start, minIndent int) ([]any, int) {
	var out []any
	i := start
	for i < len(lines) {
		raw := lines[i]
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			i++
			continue
		}
		indent := yamlIndent(raw)
		if indent < minIndent {
			break
		}
		if !strings.HasPrefix(trimmed, "- ") && trimmed != "-" {
			break
		}
		val := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
		out = append(out, parseYAMLScalarOrFlow(val))
		i++
	}
	return out, i
}
