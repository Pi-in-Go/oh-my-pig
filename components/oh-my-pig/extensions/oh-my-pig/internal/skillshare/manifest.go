package skillshare

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// SkillsManifest represents `skills.json`: `@scope/name` -> semver range, exact version, or dist-tag.
// upstream: packages/coding-agent/src/skillshare/manifest.ts:20-22
type SkillsManifest struct {
	Skills map[string]string `json:"skills"`
}

// SkillsLockEntry represents one locked package in `skills.lock.json`.
// upstream: packages/coding-agent/src/skillshare/manifest.ts:24-30
type SkillsLockEntry struct {
	Version   string `json:"version"`
	Integrity string `json:"integrity"`
	Resolved  string `json:"resolved"`
}

// SkillsLock represents `skills.lock.json`: exact versions installed for every manifest entry.
// upstream: packages/coding-agent/src/skillshare/manifest.ts:33-36
type SkillsLock struct {
	Version int                        `json:"version"`
	Skills  map[string]SkillsLockEntry `json:"skills"`
}

// SkillsInstallPaths holds the directory and file paths for `skills.json` and `skills.lock.json`.
// upstream: packages/coding-agent/src/skillshare/manifest.ts:38-43
type SkillsInstallPaths struct {
	Dir      string
	Manifest string
	Lock     string
}

// CeilingsOverride overrides discovery ceiling directories in tests.
var CeilingsOverride func() []string

// FormatSkillID returns `@scope/name`.
func FormatSkillID(scope, name string) string {
	return "@" + scope + "/" + name
}

// ParseSkillID splits a validated `@scope/name` id.
// upstream: packages/coding-agent/src/skillshare/manifest.ts:59-63
func ParseSkillID(id string) (scope, name string, ok bool) {
	if !SkillIDRE.MatchString(id) {
		return "", "", false
	}
	slash := strings.IndexByte(id, '/')
	return id[1:slash], id[slash+1:], true
}

func installPathsIn(dir string) SkillsInstallPaths {
	return SkillsInstallPaths{
		Dir:      dir,
		Manifest: filepath.Join(dir, SkillsManifestFile),
		Lock:     filepath.Join(dir, SkillsLockFile),
	}
}

// GlobalSkillsInstallPaths returns the manifest and lock paths for user-global installs (`<agentDir>`).
// upstream: packages/coding-agent/src/skillshare/manifest.ts:66-68
func GlobalSkillsInstallPaths(agentDir string) SkillsInstallPaths {
	return installPathsIn(agentDir)
}

func normalizePathForComparison(p string) string {
	abs, err := filepath.Abs(p)
	if err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

func discoveryCeilings() map[string]struct{} {
	out := make(map[string]struct{})
	add := func(p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		out[normalizePathForComparison(p)] = struct{}{}
		if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != "" {
			out[normalizePathForComparison(resolved)] = struct{}{}
		}
	}
	if CeilingsOverride != nil {
		for _, c := range CeilingsOverride() {
			add(c)
		}
		return out
	}
	if home, err := os.UserHomeDir(); err == nil {
		add(home)
	}
	add(os.TempDir())
	if runtime.GOOS != "windows" {
		add("/tmp")
		add("/var/tmp")
	}
	return out
}

func isUserConfigRoot(root, agentDir string) bool {
	if agentDir == "" {
		return false
	}
	normAgent := normalizePathForComparison(agentDir)
	normAgentParent := normalizePathForComparison(filepath.Dir(agentDir))
	ompDir := normalizePathForComparison(filepath.Join(root, ".omp"))
	pigDir := normalizePathForComparison(filepath.Join(root, ".pig"))
	if ompDir == normAgentParent || pigDir == normAgentParent {
		return true
	}
	if normalizePathForComparison(filepath.Join(root, ".omp", "agent")) == normAgent {
		return true
	}
	if normalizePathForComparison(filepath.Join(root, ".pig", "agent")) == normAgent {
		return true
	}
	return false
}

func isForeignUserConfigRoot(root, configDirName, agentDir string) bool {
	cand := filepath.Join(root, configDirName, "agent")
	st, err := os.Stat(cand)
	if err != nil || !st.IsDir() {
		return false
	}
	if agentDir == "" {
		return true
	}
	return normalizePathForComparison(cand) != normalizePathForComparison(agentDir)
}

func isCeiling(dir string, ceilings map[string]struct{}) bool {
	_, ok := ceilings[normalizePathForComparison(dir)]
	return ok
}

// ProjectSkillsInstallPaths resolves the project `.omp/` directory walking up from cwd,
// else the git root's `.omp/`, else `<cwd>/.omp/`. Returns an error when cwd is a
// discovery ceiling or user config root rather than a project root.
// upstream: packages/coding-agent/src/skillshare/manifest.ts:75-82
func ProjectSkillsInstallPaths(cwd, agentDir string) (SkillsInstallPaths, error) {
	if strings.TrimSpace(cwd) == "" {
		return SkillsInstallPaths{}, errors.New("This directory is not a project root; pass --global to install for your user.")
	}
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		absCwd = filepath.Clean(cwd)
	}
	ceilings := discoveryCeilings()

	// Pass 1: find nearest git root and git anchor below ceilings.
	var nearestGitRoot, gitAnchor string
	dir := absCwd
	for !isCeiling(dir, ceilings) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			if nearestGitRoot == "" {
				nearestGitRoot = dir
			}
			if !isUserConfigRoot(dir, agentDir) {
				gitAnchor = dir
				break
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	// Pass 2: walk up looking for existing `.omp/`.
	aboveGitRoot := nearestGitRoot == ""
	dir = absCwd
	for !isCeiling(dir, ceilings) {
		ompDir := filepath.Join(dir, ".omp")
		if st, err := os.Stat(ompDir); err == nil && st.IsDir() {
			if !isUserConfigRoot(dir, agentDir) && (!aboveGitRoot || !isForeignUserConfigRoot(dir, ".omp", agentDir)) {
				return installPathsIn(ompDir), nil
			}
		}
		if dir == nearestGitRoot {
			aboveGitRoot = true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	if gitAnchor != "" {
		return installPathsIn(filepath.Join(gitAnchor, ".omp")), nil
	}

	if isCeiling(absCwd, ceilings) || isUserConfigRoot(absCwd, agentDir) || isForeignUserConfigRoot(absCwd, ".omp", agentDir) {
		return SkillsInstallPaths{}, errors.New("This directory is not a project root; pass --global to install for your user.")
	}
	return installPathsIn(filepath.Join(absCwd, ".omp")), nil
}

// SkillsInstallPathsFor returns either global or project manifest/lock paths.
func SkillsInstallPathsFor(global bool, cwd, agentDir string) (SkillsInstallPaths, error) {
	if global {
		return GlobalSkillsInstallPaths(agentDir), nil
	}
	return ProjectSkillsInstallPaths(cwd, agentDir)
}

// SkillshareStoreDir returns the root of the unpacked package store, next to agentDir.
// upstream: packages/coding-agent/src/skillshare/manifest.ts:93-95
func SkillshareStoreDir(agentDir string) string {
	return filepath.Join(filepath.Dir(agentDir), "skillshare")
}

// SkillStorePath returns the unpacked directory of one installed version.
// upstream: packages/coding-agent/src/skillshare/manifest.ts:98-103
func SkillStorePath(agentDir, scope, name, version string) (string, error) {
	if _, _, ok := ParseSkillID(FormatSkillID(scope, name)); !ok || !StrictSemverRE.MatchString(version) || strings.Contains(version, "..") {
		return "", fmt.Errorf("Invalid skill store coordinates: @%s/%s@%s", scope, name, version)
	}
	return filepath.Join(SkillshareStoreDir(agentDir), "@"+scope, name, version), nil
}

// ReadStoredIntegrity returns the integrity marker recorded inside dir, or "" when missing.
// upstream: packages/coding-agent/src/skillshare/manifest.ts:112-119
func ReadStoredIntegrity(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, StoreIntegrityFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		// Handle ENOTDIR when a path component is a regular file.
		var pathErr *os.PathError
		if errors.As(err, &pathErr) && strings.Contains(strings.ToLower(pathErr.Err.Error()), "not a directory") {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// ParseSkillsManifest parses `skills.json` content.
// upstream: packages/coding-agent/src/skillshare/manifest.ts:136-142
func ParseSkillsManifest(text, file string) (*SkillsManifest, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return nil, fmt.Errorf("%s: invalid JSON (%w)", file, err)
	}
	if raw == nil {
		return nil, fmt.Errorf("%s: expected JSON object", file)
	}
	out := &SkillsManifest{Skills: make(map[string]string)}
	skillsRaw, ok := raw["skills"]
	if !ok || string(skillsRaw) == "null" {
		return out, nil
	}
	var skillsMap map[string]any
	if err := json.Unmarshal(skillsRaw, &skillsMap); err != nil || skillsMap == nil {
		return nil, fmt.Errorf("%s: \"skills\" must be an object of non-empty strings", file)
	}
	for id, val := range skillsMap {
		if _, _, ok := ParseSkillID(id); !ok {
			return nil, fmt.Errorf("%s: invalid skill id %q (expected @scope/name)", file, id)
		}
		s, ok := val.(string)
		if !ok || s == "" {
			return nil, fmt.Errorf("%s: %q must map to a non-empty string", file, id)
		}
		out.Skills[id] = s
	}
	return out, nil
}

// ParseSkillsLock parses `skills.lock.json` content.
// upstream: packages/coding-agent/src/skillshare/manifest.ts:145-155
func ParseSkillsLock(text, file string) (*SkillsLock, error) {
	var raw struct {
		Version *int                       `json:"version"`
		Skills  map[string]json.RawMessage `json:"skills"`
	}
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return nil, fmt.Errorf("%s: invalid JSON (%w)", file, err)
	}
	if raw.Version == nil || *raw.Version != SkillsLockVersion {
		ver := 0
		if raw.Version != nil {
			ver = *raw.Version
		}
		return nil, fmt.Errorf("%s: unsupported lockfile version %d", file, ver)
	}
	out := &SkillsLock{
		Version: SkillsLockVersion,
		Skills:  make(map[string]SkillsLockEntry),
	}
	for id, entryRaw := range raw.Skills {
		if _, _, ok := ParseSkillID(id); !ok {
			return nil, fmt.Errorf("%s: invalid skill id %q (expected @scope/name)", file, id)
		}
		var entry struct {
			Version   *string `json:"version"`
			Integrity *string `json:"integrity"`
			Resolved  *string `json:"resolved"`
		}
		if err := json.Unmarshal(entryRaw, &entry); err != nil {
			return nil, fmt.Errorf("%s: %q has invalid lock entry (%w)", file, id, err)
		}
		if entry.Version == nil || *entry.Version == "" || entry.Integrity == nil || *entry.Integrity == "" || entry.Resolved == nil {
			return nil, fmt.Errorf("%s: %q is missing required lock fields", file, id)
		}
		if !StrictSemverRE.MatchString(*entry.Version) {
			return nil, fmt.Errorf("%s: %q has invalid version %q", file, id, *entry.Version)
		}
		out.Skills[id] = SkillsLockEntry{
			Version:   *entry.Version,
			Integrity: *entry.Integrity,
			Resolved:  *entry.Resolved,
		}
	}
	return out, nil
}

// ReadSkillsManifest reads `skills.json`; a missing file returns an empty manifest.
func ReadSkillsManifest(file string) (*SkillsManifest, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &SkillsManifest{Skills: make(map[string]string)}, nil
		}
		return nil, err
	}
	return ParseSkillsManifest(string(data), file)
}

// ReadSkillsLock reads `skills.lock.json`; a missing file returns an empty lock.
func ReadSkillsLock(file string) (*SkillsLock, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &SkillsLock{Version: SkillsLockVersion, Skills: make(map[string]SkillsLockEntry)}, nil
		}
		return nil, err
	}
	return ParseSkillsLock(string(data), file)
}

func writeJSONAtomic(file string, value any) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	var randBuf [8]byte
	_, _ = rand.Read(randBuf[:])
	tmp := fmt.Sprintf("%s.%d.%s.tmp", file, os.Getpid(), hex.EncodeToString(randBuf[:]))
	if err := os.WriteFile(tmp, encoded, 0o644); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// WriteSkillsManifest writes `skills.json` atomically with sorted keys.
func WriteSkillsManifest(file string, manifest *SkillsManifest) error {
	if manifest == nil {
		manifest = &SkillsManifest{Skills: map[string]string{}}
	}
	if manifest.Skills == nil {
		manifest.Skills = map[string]string{}
	}
	return writeJSONAtomic(file, manifest)
}

// WriteSkillsLock writes `skills.lock.json` atomically with sorted keys.
func WriteSkillsLock(file string, lock *SkillsLock) error {
	if lock == nil {
		lock = &SkillsLock{Version: SkillsLockVersion, Skills: map[string]SkillsLockEntry{}}
	}
	if lock.Skills == nil {
		lock.Skills = map[string]SkillsLockEntry{}
	}
	return writeJSONAtomic(file, &SkillsLock{
		Version: SkillsLockVersion,
		Skills:  lock.Skills,
	})
}
