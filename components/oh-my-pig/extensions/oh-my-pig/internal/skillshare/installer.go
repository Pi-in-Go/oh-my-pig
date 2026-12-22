package skillshare

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const infoVersionLimit = 20

// SkillResolution is the result of resolving a version, tag, or range against a packument.
// upstream: packages/coding-agent/src/skillshare/installer.ts:49-54
type SkillResolution struct {
	Version  string
	Summary  SkillVersionSummary
	Warnings []string
}

// ResolveSkillVersion picks a version from pk:
// - exact version -> that version, even when yanked;
// - dist-tag -> the tagged version;
// - range -> highest non-yanked version satisfying it.
// upstream: packages/coding-agent/src/skillshare/installer.ts:62-81
func ResolveSkillVersion(pk *SkillPackument, request string) (*SkillResolution, error) {
	id := FormatSkillID(pk.Scope, pk.Name)
	var version string
	if m := ExactSemverRE.FindStringSubmatch(request); m != nil {
		exact := m[1]
		if _, ok := pk.Versions[exact]; !ok {
			return nil, fmt.Errorf("%s@%s does not exist", id, exact)
		}
		version = exact
	} else if tagged, ok := pk.DistTags[request]; ok {
		version = tagged
	} else {
		for candidate, summary := range pk.Versions {
			if summary.Yanked {
				continue
			}
			ok, err := SatisfiesSemver(candidate, request)
			if err != nil || !ok {
				continue
			}
			if version == "" {
				version = candidate
				continue
			}
			if cmp, valid := CompareSemverStrings(candidate, version); valid && cmp > 0 {
				version = candidate
			}
		}
		if version == "" {
			return nil, fmt.Errorf("No non-yanked version of %s matches %q", id, request)
		}
	}
	summary, ok := pk.Versions[version]
	if !ok {
		return nil, fmt.Errorf("%s: dist-tag %q points at unknown version %s", id, request, version)
	}
	return &SkillResolution{
		Version:  version,
		Summary:  summary,
		Warnings: versionWarnings(id, summary),
	}, nil
}

func versionWarnings(id string, summary SkillVersionSummary) []string {
	var warnings []string
	if summary.Yanked {
		warnings = append(warnings, fmt.Sprintf("%s@%s is yanked", id, summary.Version))
	}
	if summary.Deprecated != "" {
		warnings = append(warnings, fmt.Sprintf("%s@%s is deprecated: %s", id, summary.Version, summary.Deprecated))
	}
	return warnings
}

// ComputeIntegrity returns the SRI `sha512-<base64>` digest of data.
// upstream: packages/coding-agent/src/skillshare/installer.ts:93-95
func ComputeIntegrity(data []byte) string {
	sum := sha512.Sum512(data)
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

func randomHexSuffix() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return strconv.FormatInt(time.Now().UnixNano(), 16)
}

func downloadAndParseSkillTarball(ctx context.Context, client *Client, scope, name, version, integrity string) ([]TarEntry, error) {
	label := fmt.Sprintf("%s@%s", FormatSkillID(scope, name), version)
	tgz, err := client.Tarball(ctx, scope, name, version)
	if err != nil {
		return nil, err
	}
	actual := ComputeIntegrity(tgz)
	if actual != integrity {
		return nil, fmt.Errorf("%s: integrity mismatch (expected %s, got %s); nothing was installed", label, integrity, actual)
	}
	entries, err := ReadTarGz(tgz)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	hasSkillMD := false
	for _, entry := range entries {
		if entry.Path == StoreIntegrityFile {
			return nil, fmt.Errorf("%s: archive contains reserved path %s", label, StoreIntegrityFile)
		}
		if entry.Path == "SKILL.md" {
			hasSkillMD = true
		}
		if err := AssertTarPath(entry.Path); err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}
	}
	if !hasSkillMD {
		return nil, fmt.Errorf("%s: archive has no SKILL.md", label)
	}
	return entries, nil
}

func tarScriptEntries(entries []TarEntry) []SkillFile {
	var scripts []SkillFile
	for _, entry := range entries {
		if entry.Executable || strings.HasPrefix(entry.Path, "scripts/") {
			sum := sha256.Sum256(entry.Content)
			scripts = append(scripts, SkillFile{
				Path:       entry.Path,
				Size:       int64(len(entry.Content)),
				SHA256:     hex.EncodeToString(sum[:]),
				Executable: entry.Executable,
			})
		}
	}
	return scripts
}

func verifyManifestFiles(label string, entries []TarEntry, manifestFiles []SkillFile) error {
	if len(manifestFiles) == 0 {
		return nil
	}
	byPath := make(map[string]TarEntry, len(entries))
	for _, e := range entries {
		byPath[e.Path] = e
	}
	declared := make(map[string]SkillFile, len(manifestFiles))
	hasSkillMD := false
	for _, mf := range manifestFiles {
		if mf.Path == "SKILL.md" {
			hasSkillMD = true
		}
		declared[mf.Path] = mf
		entry, ok := byPath[mf.Path]
		if !ok {
			return fmt.Errorf("%s: manifest file %q is missing from archive", label, mf.Path)
		}
		if mf.Size > 0 && int64(len(entry.Content)) != mf.Size {
			return fmt.Errorf("%s: archive file %q size %d differs from manifest (%d)", label, mf.Path, len(entry.Content), mf.Size)
		}
		if entry.Executable != mf.Executable {
			return fmt.Errorf("%s: archive file %q executable=%v differs from manifest (%v)", label, mf.Path, entry.Executable, mf.Executable)
		}
		if mf.SHA256 != "" {
			sum := sha256.Sum256(entry.Content)
			got := hex.EncodeToString(sum[:])
			if !strings.EqualFold(got, mf.SHA256) {
				return fmt.Errorf("%s: archive file %q sha256 %s differs from manifest (%s)", label, mf.Path, got, mf.SHA256)
			}
		}
	}
	for _, e := range entries {
		if _, ok := declared[e.Path]; ok {
			continue
		}
		// Full manifests include SKILL.md; partial script-only manifests in fixtures omit
		// SKILL.md but must still reject undeclared executables or scripts/ files.
		if hasSkillMD || e.Executable || strings.HasPrefix(e.Path, "scripts/") {
			return fmt.Errorf("%s: archive contains undeclared file %q", label, e.Path)
		}
	}
	return nil
}

var renameStoreDirFn = os.Rename

func finalizeParsedSkillVersion(dir, label, version, integrity string, entries []TarEntry) (string, error) {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	staging, err := os.MkdirTemp(parent, "."+version+".tmp-")
	if err != nil {
		return "", err
	}
	cleanupStaging := true
	defer func() {
		if cleanupStaging {
			_ = os.RemoveAll(staging)
		}
	}()

	for _, entry := range entries {
		if err := AssertTarPath(entry.Path); err != nil {
			return "", fmt.Errorf("%s: %w", label, err)
		}
		parts := strings.Split(entry.Path, "/")
		target := filepath.Join(append([]string{staging}, parts...)...)
		rel, err := filepath.Rel(staging, target)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return "", fmt.Errorf("%s: path escapes staging directory: %s", label, entry.Path)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", err
		}
		mode := os.FileMode(0o644)
		if entry.Executable {
			mode = 0o755
		}
		f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return "", err
		}
		_, writeErr := f.Write(entry.Content)
		closeErr := f.Close()
		if writeErr != nil {
			return "", writeErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		if err := os.Chmod(target, mode); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(filepath.Join(staging, StoreIntegrityFile), []byte(integrity+"\n"), 0o644); err != nil {
		return "", err
	}

	var backup string
	if _, statErr := os.Lstat(dir); statErr == nil {
		cand := filepath.Join(parent, "."+version+".bak-"+randomHexSuffix())
		if rerr := renameStoreDirFn(dir, cand); rerr != nil {
			if !errors.Is(rerr, os.ErrNotExist) {
				return "", rerr
			}
		} else {
			backup = cand
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}

	if err := renameStoreDirFn(staging, dir); err != nil {
		if backup != "" {
			_ = renameStoreDirFn(backup, dir)
		}
		// A concurrent install may have won the rename with the same bytes.
		if stored, rerr := ReadStoredIntegrity(dir); rerr == nil && stored == integrity {
			return dir, nil
		}
		return "", err
	}
	cleanupStaging = false
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return dir, nil
}

// StoreSkillVersion downloads one version, verifies its integrity BEFORE unpacking,
// validates archive paths (no traversal, symlinks, or reserved marker), and atomically
// places it into the shared store.
// upstream: packages/coding-agent/src/skillshare/installer.ts:102-148
func StoreSkillVersion(ctx context.Context, client *Client, agentDir, scope, name, version, integrity string) (string, error) {
	dir, err := SkillStorePath(agentDir, scope, name, version)
	if err != nil {
		return "", err
	}
	if stored, err := ReadStoredIntegrity(dir); err == nil && stored == integrity && integrity != "" {
		return dir, nil
	}
	label := fmt.Sprintf("%s@%s", FormatSkillID(scope, name), version)
	entries, err := downloadAndParseSkillTarball(ctx, client, scope, name, version, integrity)
	if err != nil {
		return "", err
	}
	return finalizeParsedSkillVersion(dir, label, version, integrity, entries)
}

func pruneReleased(released []struct{ id, version string }, cwd, agentDir string, current *SkillsLock, currentPaths SkillsInstallPaths) error {
	if len(released) == 0 {
		return nil
	}
	globalPaths := GlobalSkillsInstallPaths(agentDir)
	var otherLockPath string
	if normalizePathForComparison(globalPaths.Lock) != normalizePathForComparison(currentPaths.Lock) {
		otherLockPath = globalPaths.Lock
	} else if proj, err := ProjectSkillsInstallPaths(cwd, agentDir); err == nil {
		otherLockPath = proj.Lock
	}
	locks := []*SkillsLock{current}
	if otherLockPath != "" && normalizePathForComparison(otherLockPath) != normalizePathForComparison(currentPaths.Lock) {
		if other, err := ReadSkillsLock(otherLockPath); err == nil {
			locks = append(locks, other)
		}
	}
	referenced := make(map[string]struct{})
	for _, lock := range locks {
		for id, entry := range lock.Skills {
			referenced[id+"@"+entry.Version] = struct{}{}
		}
	}
	for _, item := range released {
		if _, ok := referenced[item.id+"@"+item.version]; ok {
			continue
		}
		scope, name, ok := ParseSkillID(item.id)
		if !ok {
			continue
		}
		dir, err := SkillStorePath(agentDir, scope, name, item.version)
		if err != nil {
			continue
		}
		_ = os.RemoveAll(dir)
		// Drop now-empty name/ and @scope/ parent dirs.
		nameDir := filepath.Dir(dir)
		scopeDir := filepath.Dir(nameDir)
		if err := os.Remove(nameDir); err == nil {
			_ = os.Remove(scopeDir)
		}
	}
	return nil
}

// ScriptApprovalRequest describes a script-bearing package awaiting user approval.
// upstream: packages/coding-agent/src/skillshare/installer.ts:193-198
type ScriptApprovalRequest struct {
	ID      string
	Version string
	Files   []SkillFile
}

// InstallHooks supplies confirmation and warning callbacks to the installer.
// upstream: packages/coding-agent/src/skillshare/installer.ts:200-204
type InstallHooks struct {
	ConfirmScripts func(req ScriptApprovalRequest) (bool, error)
	Warn           func(message string)
}

// SkillChange summarizes one applied package change.
// upstream: packages/coding-agent/src/skillshare/installer.ts:206-215
type SkillChange struct {
	ID       string
	From     string
	HasFrom  bool
	To       string
	Range    string
	Restored bool
}

type plannedInstall struct {
	scope       string
	name        string
	id          string
	specRange   string
	version     string
	integrity   string
	hasScripts  bool
	verManifest *SkillVersionManifest
}

// FormatScriptApproval renders the script-bearing files listing for confirmation prompts.
// upstream: packages/coding-agent/src/skillshare/installer.ts:236-240
func FormatScriptApproval(req ScriptApprovalRequest) string {
	lines := []string{fmt.Sprintf("%s@%s ships scripts:", req.ID, req.Version)}
	for _, file := range req.Files {
		suffix := ""
		if file.Executable {
			suffix = " (executable)"
		}
		lines = append(lines, fmt.Sprintf("  %s%s", file.Path, suffix))
	}
	return strings.Join(lines, "\n")
}

func fetchPackument(ctx context.Context, client *Client, scope, name string) (*SkillPackument, error) {
	pk, err := client.Packument(ctx, scope, name)
	if err != nil {
		if IsNotFound(err) {
			return nil, fmt.Errorf("%s was not found in the registry", FormatSkillID(scope, name))
		}
		return nil, err
	}
	return pk, nil
}

func planFromResolution(scope, name, specRange string, res *SkillResolution, hooks InstallHooks) plannedInstall {
	if hooks.Warn != nil {
		for _, w := range res.Warnings {
			hooks.Warn(w)
		}
	}
	return plannedInstall{
		scope:      scope,
		name:       name,
		id:         FormatSkillID(scope, name),
		specRange:  specRange,
		version:    res.Version,
		integrity:  res.Summary.Integrity,
		hasScripts: res.Summary.HasScripts,
	}
}

func applyPlans(
	ctx context.Context,
	client *Client,
	plans []plannedInstall,
	paths SkillsInstallPaths,
	manifest *SkillsManifest,
	lock *SkillsLock,
	cwd, agentDir string,
	yes bool,
	hooks InstallHooks,
) ([]SkillChange, error) {
	type workItem struct {
		plan            plannedInstall
		storePath       string
		stored          bool
		verManifest     *SkillVersionManifest
		approvedScripts map[string]bool
		entries         []TarEntry
	}
	var work []workItem
	for _, plan := range plans {
		locked, hasLocked := lock.Skills[plan.id]
		if hasLocked && locked.Version == plan.version && locked.Integrity != plan.integrity {
			return nil, fmt.Errorf(
				"%s@%s: registry integrity %s differs from the lock (%s)",
				plan.id, plan.version, plan.integrity, locked.Integrity,
			)
		}
		storePath, err := SkillStorePath(agentDir, plan.scope, plan.name, plan.version)
		if err != nil {
			return nil, err
		}
		storedIntegrity, err := ReadStoredIntegrity(storePath)
		if err != nil {
			return nil, err
		}
		stored := storedIntegrity == plan.integrity && plan.integrity != ""
		if stored && hasLocked && locked.Version == plan.version && manifest.Skills[plan.id] == plan.specRange {
			continue
		}
		verManifest := plan.verManifest
		var approvedScripts map[string]bool
		if !stored && plan.hasScripts && !yes {
			if verManifest == nil {
				verManifest, err = client.Version(ctx, plan.scope, plan.name, plan.version)
				if err != nil {
					return nil, err
				}
			}
			var scriptFiles []SkillFile
			for _, f := range verManifest.Files {
				if f.Executable || strings.HasPrefix(f.Path, "scripts/") {
					scriptFiles = append(scriptFiles, f)
				}
			}
			if hooks.ConfirmScripts == nil {
				return nil, fmt.Errorf("Installation of %s@%s was declined", plan.id, plan.version)
			}
			approved, err := hooks.ConfirmScripts(ScriptApprovalRequest{
				ID:      plan.id,
				Version: plan.version,
				Files:   scriptFiles,
			})
			if err != nil {
				return nil, err
			}
			if !approved {
				return nil, fmt.Errorf("Installation of %s@%s was declined", plan.id, plan.version)
			}
			approvedScripts = make(map[string]bool, len(scriptFiles))
			for _, f := range scriptFiles {
				approvedScripts[f.Path] = true
			}
		}
		work = append(work, workItem{
			plan:            plan,
			storePath:       storePath,
			stored:          stored,
			verManifest:     verManifest,
			approvedScripts: approvedScripts,
		})
	}
	if len(work) == 0 {
		return nil, nil
	}

	for i := range work {
		if work[i].stored {
			continue
		}
		plan := work[i].plan
		label := fmt.Sprintf("%s@%s", plan.id, plan.version)
		entries, err := downloadAndParseSkillTarball(ctx, client, plan.scope, plan.name, plan.version, plan.integrity)
		if err != nil {
			return nil, err
		}
		verManifest := work[i].verManifest
		if verManifest == nil {
			vm, verr := client.Version(ctx, plan.scope, plan.name, plan.version)
			if verr == nil {
				verManifest = vm
			} else if !IsNotFound(verr) {
				return nil, verr
			}
		}
		if verManifest != nil && len(verManifest.Files) > 0 {
			if err := verifyManifestFiles(label, entries, verManifest.Files); err != nil {
				return nil, err
			}
		}
		if !yes {
			tarScripts := tarScriptEntries(entries)
			if len(tarScripts) > 0 {
				var unapproved []SkillFile
				for _, sf := range tarScripts {
					if !work[i].approvedScripts[sf.Path] {
						unapproved = append(unapproved, sf)
					}
				}
				if len(unapproved) > 0 {
					if hooks.ConfirmScripts == nil {
						return nil, fmt.Errorf("Installation of %s@%s was declined", plan.id, plan.version)
					}
					approved, err := hooks.ConfirmScripts(ScriptApprovalRequest{
						ID:      plan.id,
						Version: plan.version,
						Files:   tarScripts,
					})
					if err != nil {
						return nil, err
					}
					if !approved {
						return nil, fmt.Errorf("Installation of %s@%s was declined", plan.id, plan.version)
					}
				}
			}
		}
		work[i].entries = entries
	}

	for _, item := range work {
		if !item.stored {
			label := fmt.Sprintf("%s@%s", item.plan.id, item.plan.version)
			if _, err := finalizeParsedSkillVersion(item.storePath, label, item.plan.version, item.plan.integrity, item.entries); err != nil {
				return nil, err
			}
		}
	}

	var changes []SkillChange
	var released []struct{ id, version string }
	for _, item := range work {
		plan := item.plan
		prev, hasPrev := lock.Skills[plan.id]
		if hasPrev && prev.Version != plan.version {
			released = append(released, struct{ id, version string }{id: plan.id, version: prev.Version})
		}
		manifest.Skills[plan.id] = plan.specRange
		lock.Skills[plan.id] = SkillsLockEntry{
			Version:   plan.version,
			Integrity: plan.integrity,
			Resolved:  RouteTarball(plan.scope, plan.name, plan.version),
		}
		ch := SkillChange{
			ID:       plan.id,
			To:       plan.version,
			Range:    plan.specRange,
			Restored: !item.stored && hasPrev && prev.Version == plan.version,
		}
		if hasPrev {
			ch.From = prev.Version
			ch.HasFrom = true
		}
		changes = append(changes, ch)
	}
	if err := WriteSkillsManifest(paths.Manifest, manifest); err != nil {
		return nil, err
	}
	if err := WriteSkillsLock(paths.Lock, lock); err != nil {
		return nil, err
	}
	_ = pruneReleased(released, cwd, agentDir, lock, paths)
	return changes, nil
}

// InstallOptions configures InstallSkillPackages.
type InstallOptions struct {
	Specs    []string
	Global   bool
	Yes      bool
	Cwd      string
	AgentDir string
}

// InstallSkillPackages resolves, verifies, unpacks, and records packages in skills.json and skills.lock.json.
// upstream: packages/coding-agent/src/skillshare/installer.ts:350-403
func InstallSkillPackages(ctx context.Context, client *Client, opts InstallOptions, hooks InstallHooks) ([]SkillChange, error) {
	paths, err := SkillsInstallPathsFor(opts.Global, opts.Cwd, opts.AgentDir)
	if err != nil {
		return nil, err
	}
	manifest, err := ReadSkillsManifest(paths.Manifest)
	if err != nil {
		return nil, err
	}
	lock, err := ReadSkillsLock(paths.Lock)
	if err != nil {
		return nil, err
	}

	var plans []plannedInstall
	for _, spec := range opts.Specs {
		parsed, ok := ParseSkillSpec(spec)
		if !ok {
			return nil, fmt.Errorf("Invalid skill spec %q: expected @scope/name[@version|range|tag]", spec)
		}
		pk, err := fetchPackument(ctx, client, parsed.Scope, parsed.Name)
		if err != nil {
			return nil, err
		}
		if !parsed.HasRange && pk.DistTags["latest"] == "" {
			return nil, fmt.Errorf("%s has no \"latest\" version; specify a version, range, or tag", FormatSkillID(parsed.Scope, parsed.Name))
		}
		req := parsed.Range
		if !parsed.HasRange {
			req = "latest"
		}
		res, err := ResolveSkillVersion(pk, req)
		if err != nil {
			return nil, err
		}
		specRange := parsed.Range
		if !parsed.HasRange {
			specRange = "^" + res.Version
		}
		plans = append(plans, planFromResolution(parsed.Scope, parsed.Name, specRange, res, hooks))
	}

	if len(opts.Specs) == 0 {
		ids := make([]string, 0, len(manifest.Skills))
		for id := range manifest.Skills {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			scope, name, ok := ParseSkillID(id)
			if !ok {
				continue
			}
			specRange := manifest.Skills[id]
			locked, hasLocked := lock.Skills[id]
			if !hasLocked {
				pk, err := fetchPackument(ctx, client, scope, name)
				if err != nil {
					return nil, err
				}
				res, err := ResolveSkillVersion(pk, specRange)
				if err != nil {
					return nil, err
				}
				plans = append(plans, planFromResolution(scope, name, specRange, res, hooks))
				continue
			}
			storePath, err := SkillStorePath(opts.AgentDir, scope, name, locked.Version)
			if err != nil {
				return nil, err
			}
			if stored, err := ReadStoredIntegrity(storePath); err == nil && stored == locked.Integrity {
				continue
			}
			verManifest, err := client.Version(ctx, scope, name, locked.Version)
			if err != nil {
				return nil, err
			}
			if hooks.Warn != nil {
				for _, w := range versionWarnings(id, verManifest.SkillVersionSummary) {
					hooks.Warn(w)
				}
			}
			plans = append(plans, plannedInstall{
				scope:       scope,
				name:        name,
				id:          id,
				specRange:   specRange,
				version:     locked.Version,
				integrity:   verManifest.Integrity,
				hasScripts:  verManifest.HasScripts,
				verManifest: verManifest,
			})
		}
	}

	return applyPlans(ctx, client, plans, paths, manifest, lock, opts.Cwd, opts.AgentDir, opts.Yes, hooks)
}

// UpdateOptions configures UpdateSkillPackages.
type UpdateOptions struct {
	Names    []string
	Global   bool
	Yes      bool
	Cwd      string
	AgentDir string
}

// UpdateSkillPackages re-resolves manifest ranges and installs versions that changed,
// and restores locked versions whose store directory went missing.
// upstream: packages/coding-agent/src/skillshare/installer.ts:418-436
func UpdateSkillPackages(ctx context.Context, client *Client, opts UpdateOptions, hooks InstallHooks) ([]SkillChange, error) {
	paths, err := SkillsInstallPathsFor(opts.Global, opts.Cwd, opts.AgentDir)
	if err != nil {
		return nil, err
	}
	manifest, err := ReadSkillsManifest(paths.Manifest)
	if err != nil {
		return nil, err
	}
	lock, err := ReadSkillsLock(paths.Lock)
	if err != nil {
		return nil, err
	}
	ids := opts.Names
	if len(ids) == 0 {
		ids = make([]string, 0, len(manifest.Skills))
		for id := range manifest.Skills {
			ids = append(ids, id)
		}
		sort.Strings(ids)
	}
	var plans []plannedInstall
	for _, id := range ids {
		scope, name, ok := ParseSkillID(id)
		if !ok {
			return nil, fmt.Errorf("Invalid skill name %q: expected @scope/name", id)
		}
		specRange, ok := manifest.Skills[id]
		if !ok {
			return nil, fmt.Errorf("%s is not listed in %s", id, paths.Manifest)
		}
		pk, err := fetchPackument(ctx, client, scope, name)
		if err != nil {
			return nil, err
		}
		res, err := ResolveSkillVersion(pk, specRange)
		if err != nil {
			return nil, err
		}
		plans = append(plans, planFromResolution(scope, name, specRange, res, hooks))
	}
	return applyPlans(ctx, client, plans, paths, manifest, lock, opts.Cwd, opts.AgentDir, opts.Yes, hooks)
}

// UninstallOptions configures UninstallSkillPackages.
type UninstallOptions struct {
	Names    []string
	Global   bool
	Cwd      string
	AgentDir string
}

// UninstallSkillPackages removes packages from the manifest and lockfile and prunes unreferenced store directories.
// upstream: packages/coding-agent/src/skillshare/installer.ts:439-463
func UninstallSkillPackages(opts UninstallOptions) ([]string, error) {
	paths, err := SkillsInstallPathsFor(opts.Global, opts.Cwd, opts.AgentDir)
	if err != nil {
		return nil, err
	}
	manifest, err := ReadSkillsManifest(paths.Manifest)
	if err != nil {
		return nil, err
	}
	lock, err := ReadSkillsLock(paths.Lock)
	if err != nil {
		return nil, err
	}
	for _, id := range opts.Names {
		if _, _, ok := ParseSkillID(id); !ok {
			return nil, fmt.Errorf("Invalid skill name %q: expected @scope/name", id)
		}
		_, inManifest := manifest.Skills[id]
		_, inLock := lock.Skills[id]
		if !inManifest && !inLock {
			return nil, fmt.Errorf("%s is not installed (%s)", id, paths.Manifest)
		}
	}
	var released []struct{ id, version string }
	for _, id := range opts.Names {
		if locked, ok := lock.Skills[id]; ok {
			released = append(released, struct{ id, version string }{id: id, version: locked.Version})
		}
		delete(manifest.Skills, id)
		delete(lock.Skills, id)
	}
	if err := WriteSkillsManifest(paths.Manifest, manifest); err != nil {
		return nil, err
	}
	if err := WriteSkillsLock(paths.Lock, lock); err != nil {
		return nil, err
	}
	_ = pruneReleased(released, opts.Cwd, opts.AgentDir, lock, paths)
	return opts.Names, nil
}

// InstalledSkillInfo describes one skill entry in a project or user manifest/lockfile.
// upstream: packages/coding-agent/src/skillshare/installer.ts:465-474
type InstalledSkillInfo struct {
	ID      string
	Range   string
	Version string
	Scope   string // "project" or "user"
	Stored  bool
}

// ListInstalledSkills returns both project (when cwd is inside one) and user-global installed skills.
// upstream: packages/coding-agent/src/skillshare/installer.ts:477-498
func ListInstalledSkills(cwd, agentDir string) ([]InstalledSkillInfo, error) {
	type source struct {
		scope string
		paths SkillsInstallPaths
	}
	var sources []source
	globalPaths := GlobalSkillsInstallPaths(agentDir)
	if projPaths, err := ProjectSkillsInstallPaths(cwd, agentDir); err == nil {
		if normalizePathForComparison(projPaths.Lock) != normalizePathForComparison(globalPaths.Lock) {
			sources = append(sources, source{scope: "project", paths: projPaths})
		}
	}
	sources = append(sources, source{scope: "user", paths: globalPaths})

	var out []InstalledSkillInfo
	for _, src := range sources {
		manifest, err := ReadSkillsManifest(src.paths.Manifest)
		if err != nil {
			return nil, err
		}
		lock, err := ReadSkillsLock(src.paths.Lock)
		if err != nil {
			return nil, err
		}
		idSet := make(map[string]struct{}, len(manifest.Skills)+len(lock.Skills))
		for id := range manifest.Skills {
			idSet[id] = struct{}{}
		}
		for id := range lock.Skills {
			idSet[id] = struct{}{}
		}
		ids := make([]string, 0, len(idSet))
		for id := range idSet {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			locked, hasLocked := lock.Skills[id]
			stored := false
			if hasLocked {
				if scope, name, ok := ParseSkillID(id); ok {
					if storePath, err := SkillStorePath(agentDir, scope, name, locked.Version); err == nil {
						if si, err := ReadStoredIntegrity(storePath); err == nil && si == locked.Integrity {
							stored = true
						}
					}
				}
			}
			out = append(out, InstalledSkillInfo{
				ID:      id,
				Range:   manifest.Skills[id],
				Version: locked.Version,
				Scope:   src.scope,
				Stored:  stored,
			})
		}
	}
	return out, nil
}

// ─── Formatting ───────────────────────────────────────────────────────────────

func trim1(n float64) string {
	s := fmt.Sprintf("%.1f", n)
	return strings.TrimSuffix(s, ".0")
}

// FormatNumber formats compact counts (`999`, `1K`, `1.5K`, `1M`, `1.5B`).
// upstream: packages/utils/src/format.ts:39-51
func FormatNumber(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	f := float64(n)
	if n < 10_000 {
		return trim1(f/1000) + "K"
	}
	if n < 1_000_000 {
		return fmt.Sprintf("%dK", int(math.Round(f/1000)))
	}
	if n < 10_000_000 {
		return trim1(f/1_000_000) + "M"
	}
	if n < 1_000_000_000 {
		return fmt.Sprintf("%dM", int(math.Round(f/1_000_000)))
	}
	if n < 10_000_000_000 {
		return trim1(f/1_000_000_000) + "B"
	}
	return fmt.Sprintf("%dB", int(math.Round(f/1_000_000_000)))
}

// FormatAge formats age in seconds to human-readable form.
// upstream: packages/utils/src/format.ts:106-122
func FormatAge(ageSeconds int64) string {
	if ageSeconds <= 0 {
		return ""
	}
	mins := ageSeconds / 60
	hours := mins / 60
	days := hours / 24
	weeks := days / 7
	months := days / 30
	years := days / 365
	switch {
	case years > 0:
		return fmt.Sprintf("%dy ago", years)
	case months > 0:
		return fmt.Sprintf("%dmo ago", months)
	case weeks > 0:
		return fmt.Sprintf("%dw ago", weeks)
	case days > 0:
		return fmt.Sprintf("%dd ago", days)
	case hours > 0:
		return fmt.Sprintf("%dh ago", hours)
	case mins > 0:
		return fmt.Sprintf("%dm ago", mins)
	default:
		return "just now"
	}
}

func formatAgoMs(timestampMs int64, now time.Time) string {
	diffSec := (now.UnixMilli() - timestampMs) / 1000
	if diffSec < 1 {
		diffSec = 1
	}
	return FormatAge(diffSec)
}

// FormatSkillSearch formats a SkillSearchResponse matching upstream `formatSkillSearch`.
// upstream: packages/coding-agent/src/skillshare/installer.ts:520-538
func FormatSkillSearch(resp *SkillSearchResponse) string {
	return FormatSkillSearchAt(resp, time.Now())
}

// FormatSkillSearchAt formats a SkillSearchResponse relative to now.
func FormatSkillSearchAt(resp *SkillSearchResponse, now time.Time) string {
	if resp == nil || len(resp.Hits) == 0 {
		return "No skills found."
	}
	var lines []string
	for _, hit := range resp.Hits {
		lines = append(lines, fmt.Sprintf("%s %s", FormatSkillID(hit.Scope, hit.Name), hit.Version))
		if hit.Description != "" {
			lines = append(lines, "  "+hit.Description)
		}
		meta := []string{
			fmt.Sprintf("%s weekly downloads", FormatNumber(hit.WeeklyDownloads)),
			"updated " + formatAgoMs(hit.UpdatedAt, now),
			"by " + hit.Publisher.Username,
		}
		if len(hit.Keywords) > 0 {
			meta = append(meta, strings.Join(hit.Keywords, ", "))
		}
		lines = append(lines, "  "+strings.Join(meta, " · "))
		if hit.Deprecated != "" {
			lines = append(lines, "  deprecated: "+hit.Deprecated)
		}
	}
	shown := (resp.Page-1)*resp.PerPage + len(resp.Hits)
	if resp.Total > shown {
		lines = append(lines, fmt.Sprintf("… %d more (page %d)", resp.Total-shown, resp.Page))
	}
	return strings.Join(lines, "\n")
}

// FormatSkillChanges formats applied install/update changes.
// upstream: packages/coding-agent/src/skillshare/installer.ts:589-600
func FormatSkillChanges(changes []SkillChange) string {
	lines := make([]string, 0, len(changes))
	for _, ch := range changes {
		label := fmt.Sprintf("%s@%s", ch.ID, ch.To)
		switch {
		case !ch.HasFrom:
			lines = append(lines, "+ "+label)
		case ch.From != ch.To:
			lines = append(lines, fmt.Sprintf("%s %s → %s", ch.ID, ch.From, ch.To))
		case ch.Restored:
			lines = append(lines, fmt.Sprintf("✓ %s (restored)", label))
		default:
			lines = append(lines, fmt.Sprintf("✓ %s (%s)", label, ch.Range))
		}
	}
	return strings.Join(lines, "\n")
}

// FormatInstalledSkills formats the list of installed registry skills.
// upstream: packages/coding-agent/src/skillshare/installer.ts:602-612
func FormatInstalledSkills(skills []InstalledSkillInfo) string {
	if len(skills) == 0 {
		return "No registry skills installed."
	}
	lines := make([]string, 0, len(skills))
	for _, skill := range skills {
		version := skill.Version
		if version == "" {
			version = "not installed"
		}
		rangeNote := "not in manifest"
		if skill.Range != "" {
			rangeNote = "range " + skill.Range
		}
		notes := []string{skill.Scope, rangeNote}
		if skill.Version != "" && !skill.Stored {
			notes = append(notes, "missing from store; run update")
		}
		lines = append(lines, fmt.Sprintf("%s %s (%s)", skill.ID, version, strings.Join(notes, ", ")))
	}
	return strings.Join(lines, "\n")
}
