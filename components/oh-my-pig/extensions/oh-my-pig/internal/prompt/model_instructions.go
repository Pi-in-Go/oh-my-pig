package prompt

// Per-model prompt instructions: `model-instructions/*.md` files select models by
// glob in their frontmatter and place their body at a named anchor of the system
// prompt.
//
// upstream: packages/coding-agent/src/session/model-instructions.ts
// upstream: packages/coding-agent/src/capability/model-instruction.ts
// upstream: packages/coding-agent/src/discovery/builtin.ts (loadModelInstructionFiles)
// upstream: packages/coding-agent/src/utils/model-patterns.ts (compileModelGlob)

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ompdropin"
)

// AppendAnchor is the `at` value that places an instruction at the end of the
// project block, after the append text.
const AppendAnchor = "append"

// PromptAnchors lists the valid `at` values in template order: the 13 `{% slot %}`
// names of omp's bundled system prompt, then "append".
// upstream: packages/coding-agent/src/prompts/system/system-prompt.md
var PromptAnchors = []string{
	"engineering",
	"skills_rules",
	"tools",
	"general",
	"tool_io",
	"specialized_tools",
	"exploration",
	"delegation",
	"before_editing",
	"verify",
	"cleanup",
	"delivery",
	"critical",
	AppendAnchor,
}

// ModelInstruction is one instruction resolved for the active model.
type ModelInstruction struct {
	// At is a PromptAnchors name.
	At string
	// Text is the file's Markdown body, trimmed.
	Text string
}

// ModelInstructionFile is a parsed `model-instructions/<name>.md` file.
type ModelInstructionFile struct {
	// Name is the file name without `.md`; a project file shadows the user file of the same name.
	Name string
	Path string
	// Models are model globs; any match selects the file.
	Models []string
	// Exclude are model globs that deselect the file.
	Exclude []string
	At      string
	Text    string
	// Project is true for a file under the project's config dir, false for a user file.
	Project bool
}

// anchorSlot is the template placeholder of a system-prompt anchor.
func anchorSlot(name string) string { return "{{slot_" + name + "}}" }

// placeModelInstructions sorts instructions into those whose anchor tmpl carries and
// those it does not (and "append"), which join the project block's end.
// upstream: packages/coding-agent/src/system-prompt.ts (renderBase)
func placeModelInstructions(tmpl string, instructions []ModelInstruction) (placed map[string][]string, unplaced []string) {
	placed = map[string][]string{}
	for _, in := range instructions {
		if in.Text == "" {
			continue
		}
		if in.At != AppendAnchor && slices.Contains(PromptAnchors, in.At) && strings.Contains(tmpl, anchorSlot(in.At)) {
			placed[in.At] = append(placed[in.At], in.Text)
			continue
		}
		unplaced = append(unplaced, in.Text)
	}
	return placed, unplaced
}

var closingTagLine = regexp.MustCompile(`^\s*</[a-z_-]+>$`)

// ParseModelInstructionFile reads the selection and placement of a
// `model-instructions/*.md` file. The error names every problem: missing or
// malformed frontmatter, an unknown key, missing or malformed `models`/`exclude`
// globs, an unknown `at` anchor, or an empty body.
// upstream: packages/coding-agent/src/session/model-instructions.ts (parseModelInstructionFile)
func ParseModelInstructionFile(content, filePath string) (ModelInstructionFile, error) {
	fm, body, fmErr := parseInstructionFrontmatter(strings.TrimPrefix(content, "\uFEFF"))
	if fmErr != nil {
		return ModelInstructionFile{}, fmt.Errorf("%s: %w", filePath, fmErr)
	}
	const globListRule = "must be a glob or a non-empty list of globs, without surrounding spaces"
	var problems []string
	for _, key := range fm.order {
		if key != "models" && key != "exclude" && key != "at" {
			problems = append(problems, "unknown key "+strconv.Quote(key))
		}
	}
	models, modelsOK := globList(fm.values["models"])
	if !modelsOK {
		problems = append(problems, "models "+globListRule)
	}
	var exclude []string
	if raw, has := fm.values["exclude"]; has {
		var ok bool
		if exclude, ok = globList(raw); !ok {
			problems = append(problems, "exclude "+globListRule)
		}
	}
	at := AppendAnchor
	if raw, has := fm.values["at"]; has {
		if raw.isList || !slices.Contains(PromptAnchors, raw.scalar) {
			problems = append(problems, "at must be one of "+strings.Join(PromptAnchors, ", "))
		} else {
			at = raw.scalar
		}
	}
	body = strings.TrimSpace(body)
	if body == "" {
		problems = append(problems, "body must not be empty")
	}
	if len(problems) > 0 {
		return ModelInstructionFile{}, fmt.Errorf("%s: %s", filePath, strings.Join(problems, "; "))
	}
	return ModelInstructionFile{Path: filePath, Models: models, Exclude: exclude, At: at, Text: body}, nil
}

type instructionValue struct {
	isList bool
	scalar string
	list   []string
	// badItem marks a list entry that is not a plain string (nested or empty).
	badItem bool
}

type instructionFrontmatter struct {
	order  []string
	values map[string]instructionValue
}

// globList accepts one glob or a non-empty list of globs; a glob is non-empty and
// carries no surrounding spaces.
func globList(v instructionValue) ([]string, bool) {
	list := v.list
	if !v.isList {
		list = []string{v.scalar}
	}
	if len(list) == 0 || v.badItem {
		return nil, false
	}
	for _, g := range list {
		if g == "" || g != strings.TrimSpace(g) {
			return nil, false
		}
	}
	return list, true
}

// parseInstructionFrontmatter reads the small YAML subset these files use: top-level
// `key: scalar`, `key: [a, b]`, and `key:` followed by `- item` lines. Anything else
// is an error, so a file never applies under a reading its author did not write.
func parseInstructionFrontmatter(content string) (instructionFrontmatter, string, error) {
	fm := instructionFrontmatter{values: map[string]instructionValue{}}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return fm, normalized, nil
	}
	rest := normalized[4:]
	end := -1
	lines := strings.Split(rest, "\n")
	for i, line := range lines {
		if strings.TrimRight(line, " \t") == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return fm, "", fmt.Errorf("frontmatter is not closed by ---")
	}
	body := strings.Join(lines[end+1:], "\n")
	listKey := ""
	for n, line := range lines[:end] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "-") && (line[0] == ' ' || line[0] == '-' || line[0] == '\t') {
			if listKey == "" {
				return fm, "", fmt.Errorf("frontmatter line %d: list item without a key", n+1)
			}
			item, plain := yamlScalar(strings.TrimSpace(strings.TrimPrefix(trimmed, "-")))
			v := fm.values[listKey]
			v.isList = true
			v.list = append(v.list, item)
			if !plain {
				v.badItem = true
			}
			fm.values[listKey] = v
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			return fm, "", fmt.Errorf("frontmatter line %d: unexpected indentation", n+1)
		}
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok {
			return fm, "", fmt.Errorf("frontmatter line %d: expected key: value", n+1)
		}
		key = strings.TrimSpace(key)
		if unq, plain := yamlScalar(key); plain {
			key = unq
		}
		if _, dup := fm.values[key]; dup {
			return fm, "", fmt.Errorf("frontmatter line %d: duplicate key %s", n+1, strconv.Quote(key))
		}
		fm.order = append(fm.order, key)
		val = strings.TrimSpace(val)
		listKey = ""
		switch {
		case val == "":
			listKey = key
			fm.values[key] = instructionValue{isList: true}
		case strings.HasPrefix(val, "["):
			if !strings.HasSuffix(val, "]") {
				return fm, "", fmt.Errorf("frontmatter line %d: unclosed list", n+1)
			}
			v := instructionValue{isList: true}
			inner := strings.TrimSpace(val[1 : len(val)-1])
			if inner != "" {
				for _, part := range splitFlowList(inner) {
					item, plain := yamlScalar(strings.TrimSpace(part))
					v.list = append(v.list, item)
					if !plain {
						v.badItem = true
					}
				}
			}
			fm.values[key] = v
		default:
			item, plain := yamlScalar(val)
			if !plain {
				return fm, "", fmt.Errorf("frontmatter line %d: unsupported value for %s", n+1, strconv.Quote(key))
			}
			fm.values[key] = instructionValue{scalar: item}
		}
	}
	return fm, body, nil
}

// splitFlowList splits a YAML flow list body on commas outside quotes.
func splitFlowList(inner string) []string {
	var parts []string
	var quote byte
	start := 0
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == ',':
			parts = append(parts, inner[start:i])
			start = i + 1
		}
	}
	return append(parts, inner[start:])
}

// yamlScalar unquotes a scalar. plain is false for a value this subset cannot read
// as a string (a nested collection or an empty item).
func yamlScalar(s string) (value string, plain bool) {
	if s == "" {
		return "", false
	}
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1], true
	}
	if s[0] == '[' || s[0] == '{' || s[0] == '"' || s[0] == '\'' {
		return s, false
	}
	// A trailing ` # comment` is not part of an unquoted scalar.
	if i := strings.Index(s, " #"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	return s, s != ""
}

// modelGlobTarget is the provider and id of a model, the fields a model glob reads.
type modelGlobTarget struct {
	provider string
	id       string
}

var providerWildcardRE = regexp.MustCompile(`^([a-z0-9][a-z0-9._-]*)/\*$`)

// compileModelGlob compiles a model glob into a predicate. Matching is
// case-insensitive against both `provider/id` and the bare id. A glob `*` stops at
// `/`, so `provider/*` also takes every model of that provider, slashful ids included.
// upstream: packages/coding-agent/src/utils/model-patterns.ts (compileModelGlob)
func compileModelGlob(pattern string) func(modelGlobTarget) bool {
	lowered := strings.ToLower(pattern)
	provider := ""
	if m := providerWildcardRE.FindStringSubmatch(lowered); m != nil {
		provider = m[1]
	}
	re, err := regexp.Compile("^(?:" + globToRegexp(lowered) + ")$")
	return func(model modelGlobTarget) bool {
		if provider != "" && strings.ToLower(model.provider) == provider {
			return true
		}
		if err != nil {
			return false
		}
		return re.MatchString(strings.ToLower(model.provider+"/"+model.id)) || re.MatchString(strings.ToLower(model.id))
	}
}

// globToRegexp translates a path-style glob: `*` and `?` stop at `/`, `**` crosses
// it, `[...]` is a character class, `{a,b}` is alternation.
func globToRegexp(glob string) string {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(glob); i++ {
		c := glob[i]
		switch c {
		case '*':
			if i+1 < len(glob) && glob[i+1] == '*' {
				for i+1 < len(glob) && glob[i+1] == '*' {
					i++
				}
				b.WriteString(".*")
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			end := strings.IndexByte(glob[i+1:], ']')
			if end <= 0 {
				b.WriteString(`\[`)
				continue
			}
			class := glob[i+1 : i+1+end]
			neg := ""
			if class[0] == '!' || class[0] == '^' {
				neg = "^"
				class = class[1:]
			}
			b.WriteString("[" + neg + strings.NewReplacer(`\`, `\\`, `[`, `\[`).Replace(class) + "]")
			i += end + 1
		case '{':
			depth++
			b.WriteString("(?:")
		case '}':
			if depth > 0 {
				depth--
				b.WriteString(")")
			} else {
				b.WriteString(`\}`)
			}
		case ',':
			if depth > 0 {
				b.WriteString("|")
			} else {
				b.WriteString(",")
			}
		case '\\':
			if i+1 < len(glob) {
				i++
				b.WriteString(regexp.QuoteMeta(string(glob[i])))
			} else {
				b.WriteString(`\\`)
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	for ; depth > 0; depth-- {
		b.WriteString(")")
	}
	return b.String()
}

// DiscoverModelInstructionFiles loads `model-instructions/*.md` from the project's
// config dirs (`<cwd>/.pig`, `<cwd>/.omp`) and the user agentDir. A project file
// shadows the user file of the same name. Files that fail to parse are skipped and
// reported in warnings.
//
// Project files are read only when projectTrusted is true: their text goes into the
// system prompt, so an untrusted checkout must not supply it. omp reads them
// without a trust check.
// upstream: packages/coding-agent/src/discovery/builtin.ts (loadModelInstructionFiles, getConfigDirs)
func DiscoverModelInstructionFiles(cwd, agentDir, home string, projectTrusted bool) (files []ModelInstructionFile, warnings []string) {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	seen := map[string]bool{}
	load := func(dir string, project bool) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".md")
			if seen[name] {
				continue
			}
			full := filepath.Join(dir, e.Name())
			info, err := os.Stat(full)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			data, err := os.ReadFile(full)
			if err != nil {
				warnings = append(warnings, full+": "+err.Error())
				continue
			}
			file, err := ParseModelInstructionFile(string(data), full)
			if err != nil {
				warnings = append(warnings, err.Error())
				continue
			}
			seen[name] = true
			file.Name = name
			file.Project = project
			files = append(files, file)
		}
	}
	// The project's config dir is cwd's own, never an ancestor's, and never home's
	// (that one is user config).
	if cwd != "" && projectTrusted && !sameCanonicalPath(cwd, home) {
		load(filepath.Join(cwd, ".pig", "model-instructions"), true)
		if !ompdropin.HarnessDiscoveryDisabledFor(cwd, agentDir, nil) {
			load(filepath.Join(cwd, ".omp", "model-instructions"), true)
		}
	}
	if agentDir != "" {
		load(filepath.Join(agentDir, "model-instructions"), false)
	}
	return files, warnings
}

// ResolveModelInstructions returns the instructions of every file selecting model
// (`provider/id`), user files first, then by name, so the rendered order is stable.
// upstream: packages/coding-agent/src/session/model-instructions.ts (compileModelInstructions, resolveModelInstructions)
func ResolveModelInstructions(files []ModelInstructionFile, model string) []ModelInstruction {
	if model == "" || len(files) == 0 {
		return nil
	}
	target := modelGlobTarget{id: model}
	if provider, id, ok := strings.Cut(model, "/"); ok {
		target = modelGlobTarget{provider: provider, id: id}
	}
	sorted := append([]ModelInstructionFile(nil), files...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Project != sorted[j].Project {
			return !sorted[i].Project
		}
		return sorted[i].Name < sorted[j].Name
	})
	matches := func(globs []string) bool {
		for _, g := range globs {
			if compileModelGlob(g)(target) {
				return true
			}
		}
		return false
	}
	var out []ModelInstruction
	for _, f := range sorted {
		if matches(f.Models) && !matches(f.Exclude) {
			out = append(out, ModelInstruction{At: f.At, Text: f.Text})
		}
	}
	return out
}

// sameCanonicalPath compares two directories by their real paths, so a home reached
// through a symlink still matches a resolved cwd.
func sameCanonicalPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return pathKey(canonicalPath(a)) == pathKey(canonicalPath(b))
}

func canonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return filepath.Clean(abs)
}
