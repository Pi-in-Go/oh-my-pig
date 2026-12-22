package skillshare

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// StrictSemver2RE matches strict SemVer 2.0.0 (`semver.org` regex).
// upstream: packages/coding-agent/src/skillshare/pack.ts:48-49
var StrictSemver2RE = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*))?(?:\+([0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*))?$`)

// PackedFile describes one file included in a Skillshare package.
type PackedFile struct {
	Path       string
	Size       int64
	Executable bool
}

// PackResult is the output of PackSkill.
type PackResult struct {
	Name        string
	Version     string
	Description string
	Files       []PackedFile
	Tgz         []byte
	Integrity   string
	HasScripts  bool
}

// IgnoreRule represents one parsed `.skillignore` / gitignore-subset rule.
type IgnoreRule struct {
	regex    *regexp.Regexp
	negate   bool
	dirOnly  bool
	anchored bool
}

func escapeRegexByte(b byte) string {
	switch b {
	case '.', '*', '+', '?', '^', '$', '(', ')', '[', ']', '{', '}', '|', '\\', '/':
		return `\` + string(b)
	default:
		return string(b)
	}
}

func globToRegExp(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteByte('^')
	for i := 0; i < len(glob); i++ {
		ch := glob[i]
		switch ch {
		case '*':
			if i+1 < len(glob) && glob[i+1] == '*' && (i == 0 || glob[i-1] == '/') {
				if i+2 < len(glob) && glob[i+2] == '/' {
					b.WriteString("(?:.*/)?")
					i += 2
					continue
				}
				if i+2 == len(glob) {
					b.WriteString(".*")
					i++
					continue
				}
			}
			b.WriteString("[^/]*")
			for i+1 < len(glob) && glob[i+1] == '*' {
				i++
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			closeIdx := -1
			if i+2 < len(glob) {
				if idx := strings.IndexByte(glob[i+2:], ']'); idx >= 0 {
					closeIdx = i + 2 + idx
				}
			}
			if closeIdx < 0 {
				b.WriteString(`\[`)
				continue
			}
			body := glob[i+1 : closeIdx]
			if strings.HasPrefix(body, "!") {
				body = "^" + body[1:]
			}
			b.WriteByte('[')
			b.WriteString(body)
			b.WriteByte(']')
			i = closeIdx
		case '\\':
			if i+1 < len(glob) {
				i++
				b.WriteString(escapeRegexByte(glob[i]))
			} else {
				b.WriteString(`\\`)
			}
		default:
			b.WriteString(escapeRegexByte(ch))
		}
	}
	b.WriteByte('$')
	return regexp.Compile(b.String())
}

// ParseIgnoreRules parses gitignore-style lines (`#` comments, `!` negation, trailing `/` dir-only, `/` anchored).
// upstream: packages/coding-agent/src/skillshare/pack.ts:203-226
func ParseIgnoreRules(lines []string) []IgnoreRule {
	var rules []IgnoreRule
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		// Trim unescaped trailing spaces/tabs.
		for len(line) > 0 {
			last := line[len(line)-1]
			if last != ' ' && last != '\t' {
				break
			}
			if len(line) >= 2 && line[len(line)-2] == '\\' {
				break
			}
			line = line[:len(line)-1]
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		negate := false
		if strings.HasPrefix(line, "!") {
			negate = true
			line = line[1:]
		} else if strings.HasPrefix(line, `\!`) || strings.HasPrefix(line, `\#`) {
			line = line[1:]
		}
		dirOnly := false
		for strings.HasSuffix(line, "/") {
			dirOnly = true
			line = line[:len(line)-1]
		}
		if line == "" {
			continue
		}
		anchored := strings.Contains(line, "/")
		for strings.HasPrefix(line, "/") {
			line = line[1:]
		}
		re, err := globToRegExp(line)
		if err != nil {
			continue
		}
		rules = append(rules, IgnoreRule{
			regex:    re,
			negate:   negate,
			dirOnly:  dirOnly,
			anchored: anchored,
		})
	}
	return rules
}

func isIgnored(rules []IgnoreRule, relPath, baseName string, isDir bool) bool {
	ignored := false
	for _, rule := range rules {
		if rule.dirOnly && !isDir {
			continue
		}
		target := baseName
		if rule.anchored {
			target = relPath
		}
		if rule.regex.MatchString(target) {
			ignored = !rule.negate
		}
	}
	return ignored
}

func loadIgnoreRules(dir string) ([]IgnoreRule, error) {
	lines := append([]string(nil), SkillDefaultIgnores...)
	data, err := os.ReadFile(filepath.Join(dir, ".skillignore"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		lines = append(lines, strings.Split(string(data), "\n")...)
	}
	return ParseIgnoreRules(lines), nil
}

// PackSkill validates SKILL.md, walks dir honoring `.skillignore` and SkillLimits,
// and creates a deterministic `.tgz` plus its SRI integrity.
// upstream: packages/coding-agent/src/skillshare/pack.ts:332-373
func PackSkill(dir string) (*PackResult, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	skillBytes, err := os.ReadFile(filepath.Join(root, "SKILL.md"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("no SKILL.md in %s", root)
		}
		return nil, err
	}
	fm, _, err := ParseFrontmatter(string(skillBytes))
	if err != nil {
		return nil, fmt.Errorf("SKILL.md: malformed YAML frontmatter: %w", err)
	}
	name, _ := fm["name"].(string)
	if !SkillNameRE.MatchString(name) || len(name) > SkillNameMax {
		return nil, fmt.Errorf("SKILL.md: registry names must be ASCII kebab-case (a-z, 0-9, single hyphens), at most %d characters; got %q", SkillNameMax, name)
	}
	desc, _ := fm["description"].(string)
	if strings.TrimSpace(desc) == "" {
		return nil, errors.New(`SKILL.md: "description" is required`)
	}
	if len(desc) > SkillLimits.DescriptionLength {
		return nil, fmt.Errorf(`SKILL.md: "description" exceeds %d characters`, SkillLimits.DescriptionLength)
	}
	meta, _ := fm["metadata"].(map[string]any)
	version, _ := meta["version"].(string)
	if version == "" {
		return nil, errors.New(`SKILL.md: "metadata.version" is required to publish`)
	}
	if !StrictSemver2RE.MatchString(version) {
		return nil, fmt.Errorf(`SKILL.md: "metadata.version" must be a semantic version (x.y.z); got %q`, version)
	}

	rules, err := loadIgnoreRules(root)
	if err != nil {
		return nil, err
	}

	type walked struct {
		PackedFile
		abs string
	}
	var walkedFiles []walked
	var unpackedBytes int64
	var walk func(relDir string) error
	walk = func(relDir string) error {
		absDir := root
		if relDir != "" {
			absDir = filepath.Join(root, filepath.FromSlash(relDir))
		}
		entries, err := os.ReadDir(absDir)
		if err != nil {
			return err
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			relPath := entry.Name()
			if relDir != "" {
				relPath = relDir + "/" + entry.Name()
			}
			isDir := entry.IsDir()
			if isIgnored(rules, relPath, entry.Name(), isDir) {
				continue
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("symlinks are not allowed in skill packages: %s", relPath)
			}
			if isDir {
				if err := walk(relPath); err != nil {
					return err
				}
				continue
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("unsupported file type in skill package: %s", relPath)
			}
			if strings.ContainsRune(entry.Name(), '\\') {
				return fmt.Errorf("file names may not contain backslashes: %s", relPath)
			}
			if len(relPath) > SkillLimits.PathLength {
				return fmt.Errorf("path exceeds %d bytes: %s", SkillLimits.PathLength, relPath)
			}
			absFile := filepath.Join(absDir, entry.Name())
			info, err := os.Lstat(absFile)
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("symlinks are not allowed in skill packages: %s", relPath)
			}
			walkedFiles = append(walkedFiles, walked{
				PackedFile: PackedFile{
					Path:       relPath,
					Size:       info.Size(),
					Executable: (info.Mode() & 0o111) != 0,
				},
				abs: absFile,
			})
			if len(walkedFiles) > SkillLimits.Files {
				return fmt.Errorf("skill package exceeds %d files", SkillLimits.Files)
			}
			unpackedBytes += info.Size()
			if unpackedBytes > int64(SkillLimits.UnpackedBytes) {
				return fmt.Errorf("skill package exceeds %d bytes unpacked", SkillLimits.UnpackedBytes)
			}
		}
		return nil
	}
	if err := walk(""); err != nil {
		return nil, err
	}

	hasSkillMD := false
	for _, wf := range walkedFiles {
		if wf.Path == "SKILL.md" {
			hasSkillMD = true
			break
		}
	}
	if !hasSkillMD {
		return nil, errors.New("SKILL.md is excluded by .skillignore; it must be part of the package")
	}

	tarEntries := make([]TarEntry, 0, len(walkedFiles))
	files := make([]PackedFile, 0, len(walkedFiles))
	hasScripts := false
	for _, wf := range walkedFiles {
		data, err := os.ReadFile(wf.abs)
		if err != nil {
			return nil, err
		}
		tarEntries = append(tarEntries, TarEntry{
			Path:       wf.Path,
			Content:    data,
			Executable: wf.Executable,
		})
		files = append(files, wf.PackedFile)
		if wf.Executable || strings.HasPrefix(wf.Path, "scripts/") {
			hasScripts = true
		}
	}
	tgz, err := WriteTarGz(tarEntries)
	if err != nil {
		return nil, err
	}
	if len(tgz) > SkillLimits.TarballBytes {
		return nil, fmt.Errorf("skill package is %d bytes compressed; the limit is %d", len(tgz), SkillLimits.TarballBytes)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	return &PackResult{
		Name:        name,
		Version:     version,
		Description: desc,
		Files:       files,
		Tgz:         tgz,
		Integrity:   ComputeIntegrity(tgz),
		HasScripts:  hasScripts,
	}, nil
}

// NextVersion computes the next SemVer 2.0.0 version for patch/minor/major or explicit bump.
// upstream: packages/coding-agent/src/skillshare/pack.ts:379-401
func NextVersion(current, kind string) (string, error) {
	if kind != "patch" && kind != "minor" && kind != "major" {
		explicit := strings.TrimPrefix(kind, "v")
		if !StrictSemver2RE.MatchString(explicit) {
			return "", fmt.Errorf("expected patch, minor, major, or a semantic version; got %q", kind)
		}
		if current != "" && StrictSemver2RE.MatchString(current) {
			if cmp, ok := CompareSemverStrings(explicit, current); ok && cmp <= 0 {
				return "", fmt.Errorf("new version %s must be greater than the current %s", explicit, current)
			}
		}
		return explicit, nil
	}
	if current == "" {
		switch kind {
		case "patch":
			return "0.0.1", nil
		case "minor":
			return "0.1.0", nil
		default:
			return "1.0.0", nil
		}
	}
	m := StrictSemver2RE.FindStringSubmatch(current)
	if m == nil {
		return "", fmt.Errorf(`current "metadata.version" is not a semantic version: %q`, current)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	patch, _ := strconv.Atoi(m[3])
	pre := m[4] != ""
	switch kind {
	case "major":
		if pre && minor == 0 && patch == 0 {
			return fmt.Sprintf("%d.0.0", major), nil
		}
		return fmt.Sprintf("%d.0.0", major+1), nil
	case "minor":
		if pre && patch == 0 {
			return fmt.Sprintf("%d.%d.0", major, minor), nil
		}
		return fmt.Sprintf("%d.%d.0", major, minor+1), nil
	default:
		if pre {
			return fmt.Sprintf("%d.%d.%d", major, minor, patch), nil
		}
		return fmt.Sprintf("%d.%d.%d", major, minor, patch+1), nil
	}
}
