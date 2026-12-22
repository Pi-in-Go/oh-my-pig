package urls

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// upstream: packages/coding-agent/src/internal-urls/git-protocol.ts

//go:embed prompts/git.md
var gitPromptDoc string

//go:embed prompts/git-reference.md
var gitReferenceDoc string

const (
	gitEmptyTreeSHA         = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	gitInlinePatchBytes     = 64 * 1024
	gitOverviewBranchLimit  = 20
	gitOverviewTagLimit     = 20
	gitOverviewCommitLimit  = 15
	gitBranchCommitLimit    = 15
	gitLogLimitDefault      = 30
	gitLogLimitMax          = 200
	gitCompleteBranchLimit  = 50
	gitCompleteCommitLimit  = 20
	gitCompleteTagLimit     = 30
	gitStatsTooLargeMessage = "[Stats unavailable: diff exceeds limits.]"
)

var (
	gitMaxRenderedPatch    = 64 * 1024 * 1024
	gitNumstatMaxBytes     = 8 * 1024 * 1024
	gitShowMaxBlobBytes    = int64(32 * 1024 * 1024)
	gitShowMaxSymlinkBytes = int64(4096)
	errGitOutputTooLarge   = errors.New("git output exceeds limit")
	gitFullSHARe           = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	gitSpillLogRe          = regexp.MustCompile(`^(\d+)\.log$`)
	gitSpillMu             sync.Mutex
)

// GitHandler serves `git://` URLs: repository overview, status, log, commits,
// branches, tags, and diffs.
// upstream: git-protocol.ts GitProtocolHandler.
type GitHandler struct{}

func (GitHandler) Scheme() string { return "git" }

func (GitHandler) Spec() Spec {
	return Spec{
		Backing:   BackingVirtual,
		Selectors: SelectorsLines,
		Immutable: false,
	}
}

func (GitHandler) PromptDoc(_ SchemeHost) string {
	return strings.TrimSpace(gitPromptDoc)
}

func (GitHandler) PromptReference() string {
	return strings.TrimSpace(gitReferenceDoc)
}

type parsedGitURL struct {
	kind   string // "overview", "status", "log", "commit", "branch", "tag", "diff", "rev"
	target string
	rev    string
	name   string
	mode   string // "uncommitted", "staged", "unstaged", "branch", "range", "merge-base"
	base   string
	head   string
}

func decodeGitTargetPath(u URL) (string, error) {
	rawPath := u.Path
	stripped := strings.TrimPrefix(rawPath, "/")
	stripped = strings.TrimRight(stripped, "/")
	if stripped == "" {
		return "", nil
	}
	parts := strings.Split(stripped, "/")
	decoded := make([]string, 0, len(parts))
	for _, seg := range parts {
		d, err := url.PathUnescape(seg)
		if err != nil {
			return "", fmt.Errorf("Invalid git:// URL: malformed percent-encoding in '%s'", rawPath)
		}
		if d == "" {
			return "", fmt.Errorf("Invalid git:// URL: empty path segment in '%s'", rawPath)
		}
		decoded = append(decoded, d)
	}
	return strings.Join(decoded, "/"), nil
}

func parseGitRangeSpec(spec string) (kind, base, head string, ok bool, err error) {
	if idx := strings.Index(spec, "..."); idx != -1 {
		b := spec[:idx]
		h := spec[idx+3:]
		if b == "" || h == "" || strings.Contains(b, "..") || strings.Contains(h, "..") {
			return "", "", "", false, fmt.Errorf("Invalid git range '%s': expected <base>...<head>", spec)
		}
		return "merge-base", b, h, true, nil
	}
	if idx := strings.Index(spec, ".."); idx != -1 {
		b := spec[:idx]
		h := spec[idx+2:]
		if b == "" || h == "" || strings.Contains(b, "..") || strings.Contains(h, "..") {
			return "", "", "", false, fmt.Errorf("Invalid git range '%s': expected <base>..<head>", spec)
		}
		return "range", b, h, true, nil
	}
	if idx := strings.IndexRune(spec, '\u2026'); idx != -1 {
		b := spec[:idx]
		h := spec[idx+len("\u2026"):]
		if b == "" || h == "" || strings.ContainsRune(h, '\u2026') {
			return "", "", "", false, fmt.Errorf("Invalid git range '%s': expected <base>...<head>", spec)
		}
		return "merge-base", b, h, true, nil
	}
	return "", "", "", false, nil
}

func parseGitDiffQuery(u URL) (statOnly bool, files []string, err error) {
	if u.Query.Has("stat") {
		raw := u.Query.Get("stat")
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "1", "true":
			statOnly = true
		case "0", "false":
			statOnly = false
		default:
			return false, nil, fmt.Errorf("Invalid ?stat=%s: expected 1, true, 0, or false", raw)
		}
	}
	for _, entry := range u.Query["path"] {
		if entry != "" {
			files = append(files, entry)
		}
	}
	return statOnly, files, nil
}

func parseGitURL(u URL) (parsedGitURL, error) {
	host := extractRawAuthority(u)
	if decodedHost, err := url.PathUnescape(host); err == nil {
		host = decodedHost
	}
	targetPath, err := decodeGitTargetPath(u)
	if err != nil {
		return parsedGitURL{}, err
	}
	if host == "" && targetPath == "" {
		return parsedGitURL{kind: "overview"}, nil
	}
	switch strings.ToLower(host) {
	case "status":
		if targetPath != "" {
			return parsedGitURL{}, errors.New("Invalid git:// URL: expected git://status")
		}
		return parsedGitURL{kind: "status"}, nil
	case "log":
		return parsedGitURL{kind: "log", target: targetPath}, nil
	case "commit":
		if targetPath == "" {
			return parsedGitURL{}, errors.New("Invalid git:// URL: expected git://commit/<rev>")
		}
		return parsedGitURL{kind: "commit", rev: targetPath}, nil
	case "branch":
		if targetPath == "" {
			return parsedGitURL{}, errors.New("Invalid git:// URL: expected git://branch/<name>")
		}
		return parsedGitURL{kind: "branch", name: targetPath}, nil
	case "tag":
		if targetPath == "" {
			return parsedGitURL{}, errors.New("Invalid git:// URL: expected git://tag/<name>")
		}
		return parsedGitURL{kind: "tag", name: targetPath}, nil
	case "diff":
		if targetPath == "" {
			return parsedGitURL{kind: "diff", mode: "uncommitted"}, nil
		}
		if targetPath == "staged" || targetPath == "unstaged" {
			return parsedGitURL{kind: "diff", mode: targetPath}, nil
		}
		rKind, base, head, ok, err := parseGitRangeSpec(targetPath)
		if err != nil {
			return parsedGitURL{}, err
		}
		if ok {
			return parsedGitURL{kind: "diff", mode: rKind, base: base, head: head}, nil
		}
		return parsedGitURL{kind: "diff", mode: "branch", base: targetPath}, nil
	case "show":
		// Ref names cannot contain `:`, so the first one ends the revision, as in `git show <rev>:<path>`.
		rev, showPath, hasColon := strings.Cut(targetPath, ":")
		if !hasColon || rev == "" {
			return parsedGitURL{}, errors.New("Invalid git:// URL: expected git://show/<rev>:<path>")
		}
		return parsedGitURL{kind: "show", rev: rev, target: showPath}, nil
	case "tree":
		return parsedGitURL{}, errors.New("git://tree/ is not supported. Use git://show/<rev>:<path> instead.")
	default:
		rev := targetPath
		if host != "" {
			if targetPath != "" {
				rev = host + "/" + targetPath
			} else {
				rev = host
			}
		}
		return parsedGitURL{kind: "rev", rev: rev}, nil
	}
}

func validateGitRefArg(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsRune(ref, 0) {
		return fmt.Errorf("invalid git ref %q", ref)
	}
	return nil
}

type gitRepo struct {
	root      string
	gitDir    string
	commonDir string
}

func resolveGitCwd(c Context) string {
	if c.ActiveRepoRoot != "" {
		return c.ActiveRepoRoot
	}
	if c.Cwd != "" {
		return c.Cwd
	}
	if cwd, err := os.Getwd(); err == nil {
		return cwd
	}
	return "."
}

func contextSignal(c Context) context.Context {
	if c.SDK != (sdk.Context{}) {
		var sig context.Context
		func() {
			defer func() { _ = recover() }()
			sig = c.SDK.Signal()
		}()
		if sig != nil {
			return sig
		}
	}
	return context.Background()
}

func runGitCmd(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = err.Error()
		}
		return stdout.Bytes(), fmt.Errorf("%s", errText)
	}
	return stdout.Bytes(), nil
}

// runGitCmdCapped runs git and reads at most maxBytes from stdout.
// When stdout exceeds maxBytes, the child process is terminated and truncated=true is returned.
func runGitCmdCapped(ctx context.Context, dir string, maxBytes int, args ...string) ([]byte, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "git", args...)
	cmd.Dir = dir
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stdoutPipe, int64(maxBytes)+1))
	if len(data) > maxBytes {
		cancel()
		_ = stdoutPipe.Close()
		_ = cmd.Wait()
		return nil, true, nil
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, false, readErr
	}
	if waitErr != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = waitErr.Error()
		}
		return data, false, fmt.Errorf("%s", errText)
	}
	return data, false, nil
}

// formatGitBytes formats a byte count matching upstream packages/utils/src/format.ts formatBytes.
func formatGitBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1fKB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1fMB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.1fGB", float64(n)/(1024*1024*1024))
	}
}

func openGitRepo(ctx context.Context, cwd string) (*gitRepo, error) {
	out, err := runGitCmd(ctx, cwd, "rev-parse", "--show-toplevel", "--git-dir", "--git-common-dir")
	if err != nil {
		return nil, fmt.Errorf("git:// requires a git repository (not found from '%s')", cwd)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	if len(lines) < 3 {
		return nil, fmt.Errorf("git:// requires a git repository (not found from '%s')", cwd)
	}
	resolveDir := func(p string) string {
		p = strings.TrimSpace(p)
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		return filepath.Clean(p)
	}
	return &gitRepo{
		root:      resolveDir(lines[0]),
		gitDir:    resolveDir(lines[1]),
		commonDir: resolveDir(lines[2]),
	}, nil
}

func (r *gitRepo) run(ctx context.Context, args ...string) (string, error) {
	out, err := runGitCmd(ctx, r.root, args...)
	return string(out), err
}

func (r *gitRepo) runBytes(ctx context.Context, args ...string) ([]byte, error) {
	return runGitCmd(ctx, r.root, args...)
}

func (r *gitRepo) runBytesCapped(ctx context.Context, maxBytes int, args ...string) ([]byte, bool, error) {
	return runGitCmdCapped(ctx, r.root, maxBytes, args...)
}

type gitHeadState struct {
	kind   string // "branch", "detached", "unborn"
	branch string
	commit string
}

func (r *gitRepo) head(ctx context.Context) gitHeadState {
	branchOut, branchErr := r.run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	branch := strings.TrimSpace(branchOut)
	shaOut, shaErr := r.run(ctx, "rev-parse", "--verify", "--quiet", "HEAD")
	sha := strings.TrimSpace(shaOut)
	if branchErr == nil && branch != "" {
		if shaErr == nil && sha != "" {
			return gitHeadState{kind: "branch", branch: branch, commit: sha}
		}
		return gitHeadState{kind: "unborn", branch: branch}
	}
	if shaErr == nil && sha != "" {
		return gitHeadState{kind: "detached", commit: sha}
	}
	return gitHeadState{kind: "unborn"}
}

func formatGitHeadLine(head gitHeadState) string {
	if head.branch != "" && head.commit != "" {
		return fmt.Sprintf("- Branch: `%s` (`%s`)", head.branch, shortSHAGit(head.commit))
	}
	if head.branch != "" {
		return fmt.Sprintf("- Branch: `%s` (unborn)", head.branch)
	}
	if head.commit != "" {
		return fmt.Sprintf("- Detached HEAD: `%s`", shortSHAGit(head.commit))
	}
	return fmt.Sprintf("- HEAD: %s", head.kind)
}

func shortSHAGit(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func commitSubjectGit(msg string) string {
	first, _, _ := strings.Cut(strings.ReplaceAll(msg, "\r\n", "\n"), "\n")
	return strings.TrimSpace(first)
}

func (r *gitRepo) resolveRef(ctx context.Context, ref string) (string, error) {
	if err := validateGitRefArg(ref); err != nil {
		return "", err
	}
	out, err := r.run(ctx, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (r *gitRepo) resolveCommitSHA(ctx context.Context, rev string) (string, error) {
	if err := validateGitRefArg(rev); err != nil {
		return "", err
	}
	out, err := r.run(ctx, "rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (r *gitRepo) resolveTreeSHA(ctx context.Context, rev string) (string, error) {
	if err := validateGitRefArg(rev); err != nil {
		return "", err
	}
	out, err := r.run(ctx, "rev-parse", "--verify", "--quiet", rev+"^{tree}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (r *gitRepo) operationKind(ctx context.Context) string {
	// upstream: crates/vcs/src/git/read.rs operation_kind
	if _, err := os.Stat(filepath.Join(r.gitDir, "rebase-merge")); err == nil {
		return "rebase"
	}
	if _, err := os.Stat(filepath.Join(r.gitDir, "rebase-apply")); err == nil {
		if _, err := os.Stat(filepath.Join(r.gitDir, "rebase-apply", "applying")); err == nil {
			return "am"
		}
		return "rebase"
	}
	for _, chk := range []struct {
		file string
		kind string
	}{
		{"MERGE_HEAD", "merge"},
		{"CHERRY_PICK_HEAD", "cherry-pick"},
		{"REVERT_HEAD", "revert"},
	} {
		if _, err := os.Stat(filepath.Join(r.gitDir, chk.file)); err == nil {
			return chk.kind
		}
	}
	if data, err := os.ReadFile(filepath.Join(r.gitDir, "sequencer", "todo")); err == nil {
		for _, rawLine := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
			line := strings.TrimSpace(rawLine)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if strings.HasPrefix(line, "revert ") {
				return "revert"
			}
			if strings.HasPrefix(line, "pick ") {
				return "cherry-pick"
			}
			break
		}
	}
	if _, err := os.Stat(filepath.Join(r.gitDir, "BISECT_LOG")); err == nil {
		return "bisect"
	}
	if out, err := r.run(ctx, "ls-files", "--unmerged"); err == nil && strings.TrimSpace(out) != "" {
		return "unmerged-index"
	}
	return ""
}

func (r *gitRepo) listBranches(ctx context.Context) []string {
	out, err := r.run(ctx, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	if err != nil {
		return nil
	}
	var branches []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			branches = append(branches, line)
		}
	}
	return branches
}

func (r *gitRepo) logOnelines(ctx context.Context, limit int) []string {
	out, err := r.run(ctx, "log", "--no-show-signature", fmt.Sprintf("-n%d", limit), "--format=%h %s")
	if err != nil {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(out, "\r\n"), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

type gitWorktreeEntry struct {
	path   string
	head   string
	branch string
}

func (r *gitRepo) worktrees(ctx context.Context) []gitWorktreeEntry {
	out, err := r.run(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return nil
	}
	var entries []gitWorktreeEntry
	var cur *gitWorktreeEntry
	for _, rawLine := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if rawLine == "" {
			if cur != nil {
				entries = append(entries, *cur)
				cur = nil
			}
			continue
		}
		if path, ok := strings.CutPrefix(rawLine, "worktree "); ok {
			if cur != nil {
				entries = append(entries, *cur)
			}
			cur = &gitWorktreeEntry{path: path}
			continue
		}
		if cur == nil {
			continue
		}
		if head, ok := strings.CutPrefix(rawLine, "HEAD "); ok {
			cur.head = head
		} else if branch, ok := strings.CutPrefix(rawLine, "branch "); ok {
			cur.branch = branch
		}
	}
	if cur != nil {
		entries = append(entries, *cur)
	}
	return entries
}

// CompareGitTagNames orders git tags version-descending (e.g. v0.16, v0.15, v0.2, v0.02, v0.1, release/v1.0),
// matching JS Intl.Collator(undefined, { numeric: true, sensitivity: "base" }) descending with exact text tie-break.
func compareGitTagNames(a, b string) int {
	if cmp := compareNaturalCI(b, a); cmp != 0 {
		return cmp
	}
	if b < a {
		return -1
	}
	if b > a {
		return 1
	}
	return 0
}

func compareNaturalCI(a, b string) int {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		da := unicode.IsDigit(rune(a[ia]))
		db := unicode.IsDigit(rune(b[ib]))
		if da && db {
			ea := ia
			for ea < len(a) && a[ea] >= '0' && a[ea] <= '9' {
				ea++
			}
			eb := ib
			for eb < len(b) && b[eb] >= '0' && b[eb] <= '9' {
				eb++
			}
			na := strings.TrimLeft(a[ia:ea], "0")
			nb := strings.TrimLeft(b[ib:eb], "0")
			if len(na) != len(nb) {
				if len(na) < len(nb) {
					return -1
				}
				return 1
			}
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			ia, ib = ea, eb
			continue
		}
		ca := strings.ToLower(a[ia : ia+1])
		cb := strings.ToLower(b[ib : ib+1])
		if ca != cb {
			if ca < cb {
				return -1
			}
			return 1
		}
		ia++
		ib++
	}
	if ia == len(a) && ib == len(b) {
		return 0
	}
	if ia == len(a) {
		return -1
	}
	return 1
}

func collectLooseTags(dir, prefix string, out map[string]struct{}) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".lock") {
			continue
		}
		rel := name
		if prefix != "" {
			rel = prefix + "/" + name
		}
		fullPath := filepath.Join(dir, name)
		if entry.IsDir() {
			collectLooseTags(fullPath, rel, out)
		} else {
			out[rel] = struct{}{}
		}
	}
	return true
}

func collectPackedTags(packedRefsPath string, out map[string]struct{}) bool {
	data, err := os.ReadFile(packedRefsPath)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	const tagPrefix = "refs/tags/"
	for _, rawLine := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "^") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		refName := fields[1]
		if tagName, ok := strings.CutPrefix(refName, tagPrefix); ok && tagName != "" {
			out[tagName] = struct{}{}
		}
	}
	return true
}

// ListGitTags lists tags directly from loose refs (`refs/tags`) and `packed-refs`,
// falling back to `git tag --list` for reftable repos or IO failures.
// upstream: git-protocol.ts listGitTags.
func ListGitTags(ctx context.Context, commonDir, repoDir string) []string {
	isReftable := false
	if commonDir != "" {
		if fi, err := os.Stat(filepath.Join(commonDir, "reftable")); err == nil && fi.IsDir() {
			isReftable = true
		}
	}
	if commonDir != "" && !isReftable {
		tags := map[string]struct{}{}
		looseOK := collectLooseTags(filepath.Join(commonDir, "refs", "tags"), "", tags)
		packedOK := collectPackedTags(filepath.Join(commonDir, "packed-refs"), tags)
		if looseOK || packedOK {
			list := make([]string, 0, len(tags))
			for t := range tags {
				list = append(list, t)
			}
			sort.Slice(list, func(i, j int) bool {
				return compareGitTagNames(list[i], list[j]) < 0
			})
			return list
		}
	}
	out, err := runGitCmd(ctx, repoDir, "tag", "--list")
	if err != nil {
		return nil
	}
	var list []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			list = append(list, line)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		return compareGitTagNames(list[i], list[j]) < 0
	})
	return list
}

type gitNumstatEntry struct {
	path    string
	added   int
	removed int
	binary  bool
}

func (r *gitRepo) numstat(ctx context.Context, args []string) ([]gitNumstatEntry, error) {
	cmdArgs := append([]string{"diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv"}, args...)
	out, truncated, err := r.runBytesCapped(ctx, gitNumstatMaxBytes, cmdArgs...)
	if err != nil {
		return nil, err
	}
	if truncated {
		return nil, errGitOutputTooLarge
	}
	var entries []gitNumstatEntry
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		parts := strings.SplitN(string(rec), "\t", 3)
		if len(parts) != 3 {
			continue
		}
		if parts[0] == "-" && parts[1] == "-" {
			entries = append(entries, gitNumstatEntry{path: parts[2], binary: true})
			continue
		}
		added, errA := strconv.Atoi(parts[0])
		removed, errR := strconv.Atoi(parts[1])
		if errA != nil || errR != nil {
			entries = append(entries, gitNumstatEntry{path: parts[2], binary: true})
			continue
		}
		entries = append(entries, gitNumstatEntry{
			path:    parts[2],
			added:   added,
			removed: removed,
		})
	}
	return entries, nil
}

func formatGitNumstat(entries []gitNumstatEntry) []string {
	if len(entries) == 0 {
		return nil
	}
	totalAdded := 0
	totalRemoved := 0
	lines := make([]string, 0, len(entries)+2)
	for _, e := range entries {
		if e.binary {
			lines = append(lines, fmt.Sprintf("- `%s` (binary)", e.path))
			continue
		}
		totalAdded += e.added
		totalRemoved += e.removed
		lines = append(lines, fmt.Sprintf("- `%s` (+%d -%d)", e.path, e.added, e.removed))
	}
	header := fmt.Sprintf("Files changed: %d (+%d -%d)", len(entries), totalAdded, totalRemoved)
	return append([]string{header, ""}, lines...)
}

type gitCommitDetails struct {
	sha     string
	author  string
	email   string
	date    string
	parents []string
	message string
}

func (r *gitRepo) commitDetails(ctx context.Context, rev string) (gitCommitDetails, error) {
	sha, err := r.resolveCommitSHA(ctx, rev)
	if err != nil {
		return gitCommitDetails{}, err
	}
	out, err := r.run(ctx, "log", "--no-show-signature", "-1", "--format=%H%x00%an%x00%ae%x00%aI%x00%P%x00%B", sha)
	if err != nil {
		return gitCommitDetails{}, err
	}
	parts := strings.SplitN(out, "\x00", 6)
	if len(parts) < 6 {
		return gitCommitDetails{}, fmt.Errorf("unexpected git log output for %s", rev)
	}
	var parents []string
	for _, p := range strings.Fields(parts[4]) {
		if p != "" {
			parents = append(parents, p)
		}
	}
	resolvedSHA := strings.TrimSpace(parts[0])
	// git log omits grafted parents at a shallow-clone boundary; read raw commit
	// headers so parents and shallow-boundary diff fallback match upstream gix.
	if len(parents) == 0 && r.isShallowBoundary(resolvedSHA) {
		if rawObj, err := r.run(ctx, "cat-file", "commit", resolvedSHA); err == nil {
			for _, line := range strings.Split(strings.ReplaceAll(rawObj, "\r\n", "\n"), "\n") {
				if line == "" {
					break
				}
				if p, ok := strings.CutPrefix(line, "parent "); ok {
					if p = strings.TrimSpace(p); p != "" {
						parents = append(parents, p)
					}
				}
			}
		}
	}
	return gitCommitDetails{
		sha:     resolvedSHA,
		author:  parts[1],
		email:   parts[2],
		date:    strings.TrimSpace(parts[3]),
		parents: parents,
		message: parts[5],
	}, nil
}

func formatGitCommitMetadata(d gitCommitDetails) []string {
	lines := []string{
		fmt.Sprintf("- Commit: `%s`", d.sha),
		fmt.Sprintf("- Author: %s <%s>", d.author, d.email),
	}
	if d.date != "" {
		lines = append(lines, fmt.Sprintf("- Date: %s", d.date))
	}
	if len(d.parents) > 0 {
		pFormatted := make([]string, len(d.parents))
		for i, p := range d.parents {
			pFormatted[i] = fmt.Sprintf("`%s`", shortSHAGit(p))
		}
		lines = append(lines, "- Parents: "+strings.Join(pFormatted, ", "))
	}
	lines = append(lines, "", strings.TrimRight(d.message, " \t\r\n"))
	return lines
}

func buildGitResource(u URL, content string, immutable bool, notes []string) *Resource {
	normalized := content
	if !strings.HasSuffix(normalized, "\n") {
		normalized += "\n"
	}
	urlStr := u.RawHref
	if urlStr == "" {
		urlStr = u.Href
	}
	imm := immutable
	return &Resource{
		URL:         urlStr,
		Content:     normalized,
		ContentType: "text/markdown",
		Notes:       notes,
		Immutable:   &imm,
	}
}

func allocateGitSpillArtifact(c Context, rawPatch string) (string, bool) {
	if c.SDK == (sdk.Context{}) {
		return "", false
	}
	root, err := LocalRoot(c.SDK)
	if err != nil || root == "" {
		return "", false
	}
	gitSpillMu.Lock()
	defer gitSpillMu.Unlock()
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", false
	}
	nextIdx := 0
	if entries, err := os.ReadDir(root); err == nil {
		for _, entry := range entries {
			if m := gitSpillLogRe.FindStringSubmatch(entry.Name()); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil && n >= nextIdx {
					nextIdx = n + 1
				}
			}
		}
	}
	for attempt := 0; attempt < 64; attempt++ {
		name := fmt.Sprintf("%d.log", nextIdx+attempt)
		path := filepath.Join(root, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", false
		}
		_, writeErr := f.WriteString(rawPatch)
		closeErr := f.Close()
		if writeErr != nil || closeErr != nil {
			_ = os.Remove(path)
			return "", false
		}
		return "local://" + name, true
	}
	return "", false
}

func renderGitPatchSection(ctx context.Context, r *gitRepo, diffArgs []string, c Context) ([]string, []string, error) {
	canSpill := c.SDK != (sdk.Context{})
	maxBytes := gitInlinePatchBytes
	if canSpill {
		maxBytes = gitMaxRenderedPatch
	}
	cmdArgs := append([]string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/"}, diffArgs...)
	rawBytes, truncated, err := r.runBytesCapped(ctx, maxBytes, cmdArgs...)
	if err != nil {
		return nil, nil, err
	}
	if truncated {
		if canSpill {
			return []string{
				"",
				"[Patch exceeds 64 MiB; stats only.]",
				"- Scope to a file/dir: append `?path=<path>` to this `git://` URL",
			}, []string{"Patch omitted: larger than 64 MiB"}, nil
		}
		return []string{
			"",
			"[Patch exceeds 64 KiB; stats only. Append ?path=<path> to scope.]",
		}, []string{"Patch omitted: larger than 64 KiB"}, nil
	}
	rawPatch := string(rawBytes)
	patch := strings.TrimRight(rawPatch, " \t\r\n")
	if patch == "" {
		return nil, nil, nil
	}
	patchBytes := len(patch)
	if patchBytes > gitInlinePatchBytes {
		if canSpill {
			if spillURL, ok := allocateGitSpillArtifact(c, rawPatch); ok {
				lineCount := 1 + strings.Count(patch, "\n")
				return []string{
					"",
					"## Patch",
					fmt.Sprintf("Full patch (%s, %d lines) saved to `%s`.", formatGitBytes(int64(patchBytes)), lineCount, spillURL),
					"- Scope to a file/dir: append `?path=<path>` to this `git://` URL",
				}, []string{"Full patch saved to " + spillURL}, nil
			}
			return []string{
				"",
				fmt.Sprintf("[Patch (%s) exceeds the 64 KiB inline limit and could not be saved to an artifact; stats only. Append ?path=<path> to scope.]", formatGitBytes(int64(patchBytes))),
			}, []string{"Patch omitted: larger than 64 KiB and the artifact could not be saved"}, nil
		}
		return []string{
			"",
			"[Patch exceeds 64 KiB; stats only. Append ?path=<path> to scope.]",
		}, []string{"Patch omitted: larger than 64 KiB"}, nil
	}
	return []string{"", "## Patch", "```diff", patch, "```"}, nil, nil
}

func (r *gitRepo) isShallowBoundary(sha string) bool {
	data, err := os.ReadFile(filepath.Join(r.commonDir, "shallow"))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == sha {
			return true
		}
	}
	return false
}

func (r *gitRepo) statusSummary(ctx context.Context) (staged, unstaged, untracked int, ok bool) {
	out, err := r.runBytes(ctx, "status", "--porcelain=v1", "-z", "-unormal")
	if err != nil {
		return 0, 0, 0, false
	}
	tokens := bytes.Split(out, []byte{0})
	for i := 0; i < len(tokens); i++ {
		entry := tokens[i]
		if len(entry) < 4 {
			continue
		}
		x, y := entry[0], entry[1]
		xy := string(entry[:2])
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
		if xy == "??" {
			untracked++
			continue
		}
		if xy == "!!" {
			continue
		}
		if x != ' ' {
			staged++
		}
		if y != ' ' {
			unstaged++
		}
	}
	return staged, unstaged, untracked, true
}

func (r *gitRepo) resolveOverview(ctx context.Context, u URL) (*Resource, error) {
	head := r.head(ctx)
	branches := r.listBranches(ctx)
	tags := ListGitTags(ctx, r.commonDir, r.root)
	recentCommits := r.logOnelines(ctx, gitOverviewCommitLimit)
	staged, unstaged, untracked, statusOK := r.statusSummary(ctx)
	opKind := r.operationKind(ctx)
	worktrees := r.worktrees(ctx)

	lines := []string{"# Git Repository", "", "## HEAD", formatGitHeadLine(head), "", "## Working Tree"}
	if statusOK {
		dirty := staged > 0 || unstaged > 0 || untracked > 0
		if dirty {
			lines = append(lines, fmt.Sprintf("- Status: %d staged, %d unstaged, %d untracked", staged, unstaged, untracked))
		} else {
			lines = append(lines, "- Status: clean")
		}
		if opKind != "" {
			lines = append(lines, "- Operation: "+opKind)
		}
		if dirty {
			lines = append(lines, "- Details: `git://status`, `git://diff`")
		} else {
			lines = append(lines, "- Details: `git://status`")
		}
	} else {
		if opKind != "" {
			lines = append(lines, "- Operation: "+opKind)
		}
		lines = append(lines, "- Details: `git://status`")
	}
	lines = append(lines, "")

	lines = append(lines, fmt.Sprintf("## Local Branches (%d)", len(branches)))
	if len(branches) == 0 {
		lines = append(lines, "- (none)")
	} else {
		var visible []string
		if len(branches) <= gitOverviewBranchLimit {
			visible = branches
		} else {
			headIdx := -1
			if head.branch != "" {
				for i, b := range branches {
					if b == head.branch {
						headIdx = i
						break
					}
				}
			}
			if headIdx >= gitOverviewBranchLimit {
				visible = append(append([]string(nil), branches[:gitOverviewBranchLimit-1]...), head.branch)
			} else {
				visible = branches[:gitOverviewBranchLimit]
			}
		}
		for _, b := range visible {
			marker := ""
			if head.branch == b {
				marker = " *(HEAD)*"
			}
			lines = append(lines, fmt.Sprintf("- `%s`%s", b, marker))
		}
		if len(branches) > len(visible) {
			lines = append(lines, fmt.Sprintf("- … (+%d more)", len(branches)-len(visible)))
		}
	}
	lines = append(lines, "")

	if len(worktrees) > 1 {
		lines = append(lines, fmt.Sprintf("## Worktrees (%d)", len(worktrees)))
		for _, wt := range worktrees {
			refLabel := "detached"
			if wt.branch != "" {
				refLabel = strings.TrimPrefix(wt.branch, "refs/heads/")
			} else if wt.head != "" {
				refLabel = shortSHAGit(wt.head)
			}
			lines = append(lines, fmt.Sprintf("- `%s` (`%s`)", wt.path, refLabel))
		}
		lines = append(lines, "")
	}

	lines = append(lines, fmt.Sprintf("## Tags (%d)", len(tags)))
	if len(tags) == 0 {
		lines = append(lines, "- (none)")
	} else {
		limit := min(len(tags), gitOverviewTagLimit)
		for _, tag := range tags[:limit] {
			lines = append(lines, fmt.Sprintf("- `%s`", tag))
		}
		if len(tags) > limit {
			lines = append(lines, fmt.Sprintf("- … (+%d more)", len(tags)-limit))
		}
	}
	lines = append(lines, "")

	lines = append(lines, fmt.Sprintf("## Recent Commits (%d)", len(recentCommits)))
	if len(recentCommits) == 0 {
		lines = append(lines, "- (none)")
	} else {
		for _, entry := range recentCommits {
			if sha, rest, ok := strings.Cut(entry, " "); ok {
				lines = append(lines, fmt.Sprintf("- `%s` %s", sha, rest))
			} else {
				lines = append(lines, fmt.Sprintf("- `%s`", entry))
			}
		}
	}

	return buildGitResource(u, strings.Join(lines, "\n"), false, nil), nil
}

func (r *gitRepo) resolveUpstreamStatus(ctx context.Context, head gitHeadState) (label string, ahead, behind int, ok bool) {
	if head.branch == "" || head.commit == "" {
		return "", 0, 0, false
	}
	remoteOut, err := r.run(ctx, "config", "--get", "branch."+head.branch+".remote")
	if err != nil {
		return "", 0, 0, false
	}
	mergeOut, err := r.run(ctx, "config", "--get", "branch."+head.branch+".merge")
	if err != nil {
		return "", 0, 0, false
	}
	remote := strings.TrimSpace(remoteOut)
	merge := strings.TrimSpace(mergeOut)
	if remote == "" || merge == "" {
		return "", 0, 0, false
	}
	mergeShort := strings.TrimPrefix(merge, "refs/heads/")
	trackingRef := fmt.Sprintf("refs/remotes/%s/%s", remote, mergeShort)
	label = fmt.Sprintf("%s/%s", remote, mergeShort)
	if remote == "." {
		trackingRef = merge
		label = mergeShort
	}
	upstreamSHA, err := r.resolveRef(ctx, trackingRef)
	if err != nil || upstreamSHA == "" {
		return "", 0, 0, false
	}
	aheadOut, errA := r.run(ctx, "rev-list", "--count", upstreamSHA+".."+head.commit)
	behindOut, errB := r.run(ctx, "rev-list", "--count", head.commit+".."+upstreamSHA)
	if errA != nil || errB != nil {
		return "", 0, 0, false
	}
	ahead, _ = strconv.Atoi(strings.TrimSpace(aheadOut))
	behind, _ = strconv.Atoi(strings.TrimSpace(behindOut))
	return label, ahead, behind, true
}

func (r *gitRepo) resolveStatus(ctx context.Context, u URL) (*Resource, error) {
	untracked := "normal"
	if u.Query.Has("untracked") {
		raw := u.Query.Get("untracked")
		lowered := strings.ToLower(strings.TrimSpace(raw))
		if lowered != "no" && lowered != "normal" && lowered != "all" {
			return nil, fmt.Errorf("Invalid ?untracked=%s: expected no, normal, or all", raw)
		}
		untracked = lowered
	}
	var pathspecs []string
	for _, p := range u.Query["path"] {
		if p != "" {
			pathspecs = append(pathspecs, p)
		}
	}

	head := r.head(ctx)
	opKind := r.operationKind(ctx)
	args := []string{"status", "--porcelain=v1", "-z", "-u" + untracked}
	if len(pathspecs) > 0 {
		args = append(args, "--")
		args = append(args, pathspecs...)
	}
	porcelain, err := r.runBytes(ctx, args...)
	if err != nil {
		return nil, err
	}
	upLabel, ahead, behind, hasUp := r.resolveUpstreamStatus(ctx, head)

	var unmerged, staged, unstaged, untrackedPaths []string
	tokens := bytes.Split(porcelain, []byte{0})
	for i := 0; i < len(tokens); i++ {
		entry := tokens[i]
		if len(entry) < 4 {
			continue
		}
		x, y := entry[0], entry[1]
		xy := string(entry[:2])
		filePath := string(entry[3:])
		var origPath string
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			if i+1 < len(tokens) {
				i++
				origPath = string(tokens[i])
			}
		}
		if xy == "??" {
			untrackedPaths = append(untrackedPaths, filePath)
			continue
		}
		if xy == "!!" {
			continue
		}
		if x == 'U' || y == 'U' || xy == "AA" || xy == "DD" {
			unmerged = append(unmerged, fmt.Sprintf("- `%s` `%s`", xy, filePath))
			continue
		}
		if x != ' ' {
			label := fmt.Sprintf("`%s`", filePath)
			if origPath != "" && (x == 'R' || x == 'C') {
				label = fmt.Sprintf("`%s` → `%s`", origPath, filePath)
			}
			staged = append(staged, fmt.Sprintf("- `%c` %s", x, label))
		}
		if y != ' ' {
			label := fmt.Sprintf("`%s`", filePath)
			if origPath != "" && (y == 'R' || y == 'C') {
				label = fmt.Sprintf("`%s` → `%s`", origPath, filePath)
			}
			unstaged = append(unstaged, fmt.Sprintf("- `%c` %s", y, label))
		}
	}

	lines := []string{"# Git Status", "", "## HEAD", formatGitHeadLine(head)}
	if hasUp {
		lines = append(lines, fmt.Sprintf("- Upstream: `%s` (%d ahead, %d behind)", upLabel, ahead, behind))
	}
	if opKind != "" {
		lines = append(lines, "- Operation: "+opKind)
	}
	lines = append(lines, "")

	if len(unmerged) == 0 && len(staged) == 0 && len(unstaged) == 0 && len(untrackedPaths) == 0 {
		if len(pathspecs) > 0 {
			lines = append(lines, "No matching changes.")
		} else {
			lines = append(lines, "Clean working tree.")
		}
		return buildGitResource(u, strings.Join(lines, "\n"), false, nil), nil
	}

	if len(unmerged) > 0 {
		lines = append(lines, fmt.Sprintf("## Unmerged (%d)", len(unmerged)))
		lines = append(lines, unmerged...)
		lines = append(lines, "")
	}
	if len(staged) > 0 {
		lines = append(lines, fmt.Sprintf("## Staged (%d)", len(staged)))
		lines = append(lines, staged...)
		lines = append(lines, "")
	}
	if len(unstaged) > 0 {
		lines = append(lines, fmt.Sprintf("## Unstaged (%d)", len(unstaged)))
		lines = append(lines, unstaged...)
		lines = append(lines, "")
	}
	if len(untrackedPaths) > 0 {
		lines = append(lines, fmt.Sprintf("## Untracked (%d)", len(untrackedPaths)))
		for _, p := range untrackedPaths {
			lines = append(lines, fmt.Sprintf("- `%s`", p))
		}
		lines = append(lines, "")
	}
	lines = append(lines, "## Diffs")
	if len(staged) > 0 {
		lines = append(lines, "- Staged: `git://diff/staged`")
	}
	if len(unstaged) > 0 {
		lines = append(lines, "- Unstaged: `git://diff/unstaged`")
	}
	lines = append(lines, "- All uncommitted: `git://diff`")
	return buildGitResource(u, strings.Join(lines, "\n"), false, nil), nil
}

func parsePositiveDecimalIntGit(raw string) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func (r *gitRepo) resolveLog(ctx context.Context, target string, u URL) (*Resource, error) {
	limit := gitLogLimitDefault
	if u.Query.Has("limit") {
		raw := u.Query.Get("limit")
		parsed, ok := parsePositiveDecimalIntGit(raw)
		if !ok {
			return nil, fmt.Errorf("Invalid ?limit=%s: expected positive integer", raw)
		}
		if parsed > gitLogLimitMax {
			parsed = gitLogLimitMax
		}
		limit = parsed
	}
	var pathParams []string
	for _, p := range u.Query["path"] {
		if p != "" {
			pathParams = append(pathParams, p)
		}
	}
	if len(pathParams) > 1 {
		return nil, errors.New("git://log supports a single ?path=<p> filter")
	}
	grepText := u.Query.Get("grep")

	headingTarget := "HEAD"
	revSpec := ""
	if target != "" {
		headingTarget = target
		rKind, base, head, ok, err := parseGitRangeSpec(target)
		if err != nil {
			return nil, err
		}
		if ok {
			if rKind == "merge-base" {
				return nil, fmt.Errorf(
					"git://log/%s: symmetric-difference '...' is not supported; use 'git://log/%s..%s' instead",
					target, base, head,
				)
			}
			if err := validateGitRefArg(base); err != nil {
				return nil, err
			}
			if err := validateGitRefArg(head); err != nil {
				return nil, err
			}
			revSpec = base + ".." + head
		} else {
			if err := validateGitRefArg(target); err != nil {
				return nil, err
			}
			revSpec = target
		}
	}

	args := []string{"log", "--no-show-signature", fmt.Sprintf("-n%d", limit), "--format=%h%x00%aI%x00%an%x00%s%x1e"}
	if grepText != "" {
		args = append(args, "--fixed-strings", "--regexp-ignore-case", "--grep="+grepText)
	}
	if revSpec != "" {
		args = append(args, revSpec)
	}
	args = append(args, "--")
	if len(pathParams) == 1 {
		args = append(args, pathParams[0])
	}

	out, err := r.run(ctx, args...)
	if err != nil {
		// Unborn HEAD with no explicit target returns empty log rather than erroring.
		if target == "" && r.head(ctx).commit == "" {
			lines := []string{fmt.Sprintf("# Git Log: `%s`", headingTarget), "", "No commits matched."}
			return buildGitResource(u, strings.Join(lines, "\n"), false, nil), nil
		}
		return nil, err
	}

	lines := []string{fmt.Sprintf("# Git Log: `%s`", headingTarget), ""}
	var count int
	for _, rec := range strings.Split(out, "\x1e") {
		rec = strings.TrimLeft(rec, "\r\n")
		if rec == "" {
			continue
		}
		fields := strings.SplitN(rec, "\x00", 4)
		if len(fields) < 4 {
			continue
		}
		shortSHA := fields[0]
		dateOnly := fields[1]
		if len(dateOnly) >= 10 {
			dateOnly = dateOnly[:10]
		}
		authorName := fields[2]
		subject := strings.TrimSpace(fields[3])
		if subject != "" {
			lines = append(lines, fmt.Sprintf("- `%s` (%s, %s) %s", shortSHA, dateOnly, authorName, subject))
		} else {
			lines = append(lines, fmt.Sprintf("- `%s` (%s, %s)", shortSHA, dateOnly, authorName))
		}
		count++
	}
	if count == 0 {
		lines = append(lines, "No commits matched.")
	}
	return buildGitResource(u, strings.Join(lines, "\n"), false, nil), nil
}

func (r *gitRepo) resolveCommit(ctx context.Context, rev string, u URL, c Context) (*Resource, error) {
	details, err := r.commitDetails(ctx, rev)
	if err != nil {
		return nil, fmt.Errorf("Git commit '%s' could not be resolved: %v.", rev, err)
	}
	statOnly, files, err := parseGitDiffQuery(u)
	if err != nil {
		return nil, err
	}

	diffBase := gitEmptyTreeSHA
	if len(details.parents) > 0 {
		diffBase = details.parents[0]
	}
	diffArgs := []string{diffBase, details.sha}
	if len(files) > 0 {
		diffArgs = append(diffArgs, "--")
		diffArgs = append(diffArgs, files...)
	}

	var stats []gitNumstatEntry
	var statsErr error
	var statsTooLarge bool
	var patchLines, patchNotes []string
	var patchErr error
	stats, statsErr = r.numstat(ctx, diffArgs)
	if errors.Is(statsErr, errGitOutputTooLarge) {
		statsTooLarge = true
		statsErr = nil
	}
	if !statOnly {
		patchLines, patchNotes, patchErr = renderGitPatchSection(ctx, r, diffArgs, c)
	}
	failure := statsErr
	if failure == nil {
		failure = patchErr
	}
	shallowBoundary := failure != nil && ctx.Err() == nil && len(details.parents) > 0 && r.isShallowBoundary(details.sha)
	if failure != nil && !shallowBoundary {
		return nil, failure
	}

	const unavailable = "unavailable: shallow clone boundary, parent commit not fetched"
	subject := commitSubjectGit(details.message)
	heading := fmt.Sprintf("# Commit `%s`", shortSHAGit(details.sha))
	if subject != "" {
		heading = fmt.Sprintf("# Commit `%s`: %s", shortSHAGit(details.sha), subject)
	}
	lines := append([]string{heading, ""}, formatGitCommitMetadata(details)...)

	var notes []string
	if statsErr != nil {
		lines = append(lines, "", "## Stats", fmt.Sprintf("[Stats %s.]", unavailable))
		notes = append(notes, "Stats "+unavailable)
	} else if statsTooLarge {
		lines = append(lines, "", "## Stats", gitStatsTooLargeMessage)
	} else {
		statLines := formatGitNumstat(stats)
		if len(statLines) > 0 {
			lines = append(lines, "", "## Stats")
			lines = append(lines, statLines...)
		} else if len(files) > 0 {
			quoted := make([]string, len(files))
			for i, f := range files {
				quoted[i] = fmt.Sprintf("`%s`", f)
			}
			lines = append(lines, "", fmt.Sprintf("No changes matching path filter: %s.", strings.Join(quoted, ", ")))
		}
	}

	if patchErr == nil {
		notes = append(notes, patchNotes...)
		lines = append(lines, patchLines...)
	} else {
		lines = append(lines, "", "## Patch", fmt.Sprintf("[Patch %s.]", unavailable))
		notes = append(notes, "Patch "+unavailable)
	}

	immutable := gitFullSHARe.MatchString(rev) && !shallowBoundary
	return buildGitResource(u, strings.Join(lines, "\n"), immutable, notes), nil
}

func (r *gitRepo) resolveDiff(ctx context.Context, parsed parsedGitURL, u URL, c Context) (*Resource, error) {
	statOnly, files, err := parseGitDiffQuery(u)
	if err != nil {
		return nil, err
	}
	var diffArgs []string
	var heading string
	immutable := false

	switch parsed.mode {
	case "uncommitted":
		headCommit := r.head(ctx).commit
		base := headCommit
		if base == "" {
			base = gitEmptyTreeSHA
			heading = "Uncommitted changes (unborn HEAD → working tree)"
		} else {
			heading = "Uncommitted changes (HEAD → working tree)"
		}
		diffArgs = []string{base}
	case "staged":
		diffArgs = []string{"--cached"}
		heading = "Staged changes (HEAD → index)"
	case "unstaged":
		diffArgs = nil
		heading = "Unstaged changes (index → working tree)"
	case "branch":
		target := parsed.base
		if target == "" {
			target = "HEAD"
		}
		if err := validateGitRefArg(target); err != nil {
			return nil, fmt.Errorf("git://diff/%s: %v", target, err)
		}
		mbOut, err := r.run(ctx, "merge-base", target, "HEAD")
		mergeBase := strings.TrimSpace(mbOut)
		if err != nil || mergeBase == "" {
			return nil, fmt.Errorf("git://diff/%s: no merge base between '%s' and HEAD", target, target)
		}
		diffArgs = []string{mergeBase, "HEAD"}
		heading = fmt.Sprintf("Changes on HEAD since `%s` (merge base `%s` → HEAD)", target, shortSHAGit(mergeBase))
	case "range":
		if parsed.base == "" || parsed.head == "" {
			return nil, errors.New("Invalid git://diff/<base>..<head> range")
		}
		if err := r.verifyDiffEndpoint(ctx, parsed.base); err != nil {
			return nil, fmt.Errorf("git diff revision: couldn't parse revision, input=%q (%v)", parsed.base, err)
		}
		if err := r.verifyDiffEndpoint(ctx, parsed.head); err != nil {
			return nil, fmt.Errorf("git diff revision: couldn't parse revision, input=%q (%v)", parsed.head, err)
		}
		diffArgs = []string{parsed.base, parsed.head}
		heading = fmt.Sprintf("Diff: `%s` → `%s`", parsed.base, parsed.head)
		immutable = gitFullSHARe.MatchString(parsed.base) && gitFullSHARe.MatchString(parsed.head)
	case "merge-base":
		if parsed.base == "" || parsed.head == "" {
			return nil, errors.New("Invalid git://diff/<base>...<head> range")
		}
		if err := validateGitRefArg(parsed.base); err != nil {
			return nil, err
		}
		if err := validateGitRefArg(parsed.head); err != nil {
			return nil, err
		}
		mbOut, err := r.run(ctx, "merge-base", parsed.base, parsed.head)
		mergeBase := strings.TrimSpace(mbOut)
		if err != nil || mergeBase == "" {
			return nil, fmt.Errorf("git://diff/%s...%s: no merge base between '%s' and '%s'", parsed.base, parsed.head, parsed.base, parsed.head)
		}
		diffArgs = []string{mergeBase, parsed.head}
		heading = fmt.Sprintf("Changes on `%s` since `%s` (merge base `%s` → `%s`)", parsed.head, parsed.base, shortSHAGit(mergeBase), parsed.head)
	}

	if len(files) > 0 {
		diffArgs = append(diffArgs, "--")
		diffArgs = append(diffArgs, files...)
	}

	stats, err := r.numstat(ctx, diffArgs)
	statsTooLarge := false
	if errors.Is(err, errGitOutputTooLarge) {
		statsTooLarge = true
		err = nil
	}
	if err != nil {
		return nil, err
	}
	lines := []string{"# " + heading, ""}
	if statsTooLarge {
		lines = append(lines, gitStatsTooLargeMessage)
	} else if len(stats) == 0 {
		lines = append(lines, "No changes.")
		return buildGitResource(u, strings.Join(lines, "\n"), immutable, nil), nil
	} else {
		lines = append(lines, formatGitNumstat(stats)...)
	}
	if statOnly {
		return buildGitResource(u, strings.Join(lines, "\n"), immutable, nil), nil
	}
	patchLines, patchNotes, err := renderGitPatchSection(ctx, r, diffArgs, c)
	if err != nil {
		return nil, err
	}
	lines = append(lines, patchLines...)
	return buildGitResource(u, strings.Join(lines, "\n"), immutable, patchNotes), nil
}

func (r *gitRepo) verifyDiffEndpoint(ctx context.Context, rev string) error {
	if err := validateGitRefArg(rev); err != nil {
		return err
	}
	_, err := r.run(ctx, "rev-parse", "--verify", "--quiet", rev+"^{tree}")
	return err
}

func (r *gitRepo) defaultBranch(ctx context.Context) string {
	// upstream: crates/vcs/src/git/read.rs default_branch
	for _, remote := range []string{"origin", "upstream"} {
		out, err := r.run(ctx, "symbolic-ref", "--quiet", "refs/remotes/"+remote+"/HEAD")
		if err == nil {
			ref := strings.TrimSpace(out)
			if short, ok := strings.CutPrefix(ref, "refs/remotes/"+remote+"/"); ok && short != "" {
				return short
			}
		}
	}
	return ""
}

func (r *gitRepo) resolveDefaultBaseRef(ctx context.Context, branchName string) (label, sha string, ok bool) {
	def := r.defaultBranch(ctx)
	if def == "" || def == branchName {
		return "", "", false
	}
	if s, err := r.resolveRef(ctx, "refs/heads/"+def); err == nil && s != "" {
		return def, s, true
	}
	if s, err := r.resolveRef(ctx, def); err == nil && s != "" {
		return def, s, true
	}
	if s, err := r.resolveRef(ctx, "origin/"+def); err == nil && s != "" {
		return def, s, true
	}
	return "", "", false
}

func (r *gitRepo) revListRange(ctx context.Context, base, head string) ([]string, error) {
	out, err := r.run(ctx, "rev-list", "--reverse", base+".."+head)
	if err != nil {
		return nil, err
	}
	var shas []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			shas = append(shas, line)
		}
	}
	return shas, nil
}

func (r *gitRepo) resolveBranch(ctx context.Context, name string, u URL) (*Resource, error) {
	if err := validateGitRefArg(name); err != nil {
		return nil, fmt.Errorf("Git branch not found: %s", name)
	}
	resolved, err := r.resolveRef(ctx, "refs/heads/"+name)
	if err != nil || resolved == "" {
		resolved, err = r.resolveRef(ctx, name)
	}
	if err != nil || resolved == "" {
		return nil, fmt.Errorf("Git branch not found: %s", name)
	}
	details, err := r.commitDetails(ctx, resolved)
	if err != nil {
		return nil, err
	}
	head := r.head(ctx)
	baseLabel, baseSHA, hasBase := r.resolveDefaultBaseRef(ctx, name)

	lines := []string{fmt.Sprintf("# Branch `%s`", name), ""}
	if head.branch == name {
		lines = append(lines, "- Status: current HEAD branch")
	}
	if hasBase {
		aheadList, _ := r.revListRange(ctx, baseSHA, resolved)
		behindList, _ := r.revListRange(ctx, resolved, baseSHA)
		lines = append(lines, fmt.Sprintf("- Compared to `%s`: %d ahead, %d behind", baseLabel, len(aheadList), len(behindList)))
	}
	lines = append(lines, "", "## Tip Commit")
	lines = append(lines, formatGitCommitMetadata(details)...)

	var commitLines []string
	if head.commit != "" && head.commit == resolved {
		for _, entry := range r.logOnelines(ctx, gitBranchCommitLimit) {
			if sha, rest, ok := strings.Cut(entry, " "); ok {
				commitLines = append(commitLines, fmt.Sprintf("- `%s` %s", sha, rest))
			} else {
				commitLines = append(commitLines, fmt.Sprintf("- `%s`", entry))
			}
		}
	} else {
		rangeBase := head.commit
		if hasBase {
			rangeBase = baseSHA
		}
		if rangeBase != "" && rangeBase != resolved {
			rangeSHAs, _ := r.revListRange(ctx, rangeBase, resolved)
			start := max(0, len(rangeSHAs)-gitBranchCommitLimit)
			for i := len(rangeSHAs) - 1; i >= start; i-- {
				item, err := r.commitDetails(ctx, rangeSHAs[i])
				if err != nil {
					continue
				}
				subj := commitSubjectGit(item.message)
				if subj != "" {
					commitLines = append(commitLines, fmt.Sprintf("- `%s` %s", shortSHAGit(item.sha), subj))
				} else {
					commitLines = append(commitLines, fmt.Sprintf("- `%s`", shortSHAGit(item.sha)))
				}
			}
		}
	}
	if len(commitLines) > 0 {
		lines = append(lines, "", fmt.Sprintf("## Recent Commits (%d)", len(commitLines)))
		lines = append(lines, commitLines...)
	}
	return buildGitResource(u, strings.Join(lines, "\n"), false, nil), nil
}

func (r *gitRepo) resolveTag(ctx context.Context, name string, u URL) (*Resource, error) {
	if err := validateGitRefArg(name); err != nil {
		return nil, fmt.Errorf("Git tag not found: %s", name)
	}
	resolved, err := r.resolveRef(ctx, "refs/tags/"+name)
	if err != nil || resolved == "" {
		resolved, err = r.resolveRef(ctx, name)
	}
	if err != nil || resolved == "" {
		return nil, fmt.Errorf("Git tag not found: %s", name)
	}
	details, err := r.commitDetails(ctx, resolved)
	if err != nil {
		return nil, fmt.Errorf("Git tag '%s' does not resolve to a commit: %v", name, err)
	}
	tagsOut, _ := r.run(ctx, "tag", "--points-at", details.sha)
	var tagsAtCommit []string
	for _, t := range strings.Split(strings.TrimSpace(tagsOut), "\n") {
		if t = strings.TrimSpace(t); t != "" {
			tagsAtCommit = append(tagsAtCommit, t)
		}
	}
	sort.Slice(tagsAtCommit, func(i, j int) bool {
		return compareGitTagNames(tagsAtCommit[i], tagsAtCommit[j]) < 0
	})
	lines := []string{fmt.Sprintf("# Tag `%s`", name), ""}
	if resolved != details.sha {
		lines = append(lines, fmt.Sprintf("- Tag Object: `%s`", resolved))
	}
	if len(tagsAtCommit) > 0 {
		quoted := make([]string, len(tagsAtCommit))
		for i, t := range tagsAtCommit {
			quoted[i] = fmt.Sprintf("`%s`", t)
		}
		lines = append(lines, "- Tags at Commit: "+strings.Join(quoted, ", "))
	}
	lines = append(lines, "", "## Target Commit")
	lines = append(lines, formatGitCommitMetadata(details)...)
	lines = append(lines, "", fmt.Sprintf("Full diff: `git://commit/%s`", details.sha))
	return buildGitResource(u, strings.Join(lines, "\n"), false, nil), nil
}

type gitShowTreeEntry struct {
	mode string
	kind string
	oid  string
	size int64
	name string
}

func parseGitShowLsTreeRecord(rec string) (gitShowTreeEntry, bool) {
	meta, pathPart, ok := strings.Cut(rec, "\t")
	if !ok {
		return gitShowTreeEntry{}, false
	}
	fields := strings.Fields(meta)
	if len(fields) < 3 {
		return gitShowTreeEntry{}, false
	}
	var size int64
	if len(fields) >= 4 && fields[3] != "-" {
		parsedSize, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil || parsedSize < 0 {
			return gitShowTreeEntry{}, false
		}
		size = parsedSize
	}
	return gitShowTreeEntry{
		mode: fields[0],
		kind: fields[1],
		oid:  fields[2],
		size: size,
		name: pathPart,
	}, true
}

// normalizeGitTreePath cleans a repo-relative tree path matching upstream
// crates/vcs/src/git/read.rs normalize_tree_path: collapses empty and "."
// segments, and rejects ".." traversal.
func normalizeGitTreePath(entryPath string) (string, bool) {
	var parts []string
	for _, seg := range strings.Split(entryPath, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", false
		}
		parts = append(parts, seg)
	}
	return strings.Join(parts, "/"), true
}

func hasGitImageMagic(data []byte) bool {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
		return true
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return true
	}
	if len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a") {
		return true
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return true
	}
	return false
}

func (r *gitRepo) lookupShowTreeEntry(ctx context.Context, treeSHA, cleanPath string) (gitShowTreeEntry, bool, error) {
	if cleanPath == "" {
		return gitShowTreeEntry{mode: "040000", kind: "tree", oid: treeSHA, name: ""}, true, nil
	}
	out, err := r.runBytes(ctx, "--literal-pathspecs", "ls-tree", "-z", "-l", treeSHA, "--", cleanPath)
	if err != nil {
		return gitShowTreeEntry{}, false, err
	}
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		if entry, ok := parseGitShowLsTreeRecord(string(rec)); ok && entry.name == cleanPath {
			return entry, true, nil
		}
	}
	return gitShowTreeEntry{}, false, nil
}

func (r *gitRepo) readShowTreeListing(ctx context.Context, treeOID string) (string, error) {
	out, err := r.runBytes(ctx, "ls-tree", "-z", treeOID)
	if err != nil {
		return "", err
	}
	var items []dirListEntry
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		if entry, ok := parseGitShowLsTreeRecord(string(rec)); ok {
			items = append(items, dirListEntry{
				name:  entry.name,
				isDir: entry.kind == "tree",
			})
		}
	}
	return formatDirectoryListing(items), nil
}

// resolveShow resolves `git://show/<rev>:<path>` to a historical tree entry
// without checking it out.
// upstream: packages/coding-agent/src/internal-urls/git-protocol.ts resolveShow (#de03322b35)
func (r *gitRepo) resolveShow(ctx context.Context, rev, entryPath string, u URL) (*Resource, error) {
	if strings.HasPrefix(rev, "-") {
		return nil, fmt.Errorf("Invalid git revision: %s", rev)
	}
	treeSHA, err := r.resolveTreeSHA(ctx, rev)
	if err != nil || treeSHA == "" {
		return nil, fmt.Errorf("Git revision not found: %s", rev)
	}
	cleanPath, ok := normalizeGitTreePath(entryPath)
	if !ok {
		return nil, fmt.Errorf("Path not found at git revision %s: %s", rev, entryPath)
	}
	shown := cleanPath
	if shown == "" {
		shown = "."
	}
	entry, found, err := r.lookupShowTreeEntry(ctx, treeSHA, cleanPath)
	if err != nil {
		return nil, fmt.Errorf("Path not found at git revision %s: %s", rev, shown)
	}
	if !found {
		return nil, fmt.Errorf("Path not found at git revision %s: %s", rev, shown)
	}
	urlStr := u.RawHref
	if urlStr == "" {
		urlStr = u.Href
	}
	imm := gitFullSHARe.MatchString(rev)

	switch entry.kind {
	case "tree":
		listing, err := r.readShowTreeListing(ctx, entry.oid)
		if err != nil {
			return nil, err
		}
		return &Resource{
			URL:         urlStr,
			Content:     listing,
			ContentType: "text/plain",
			Immutable:   &imm,
			IsDirectory: true,
		}, nil
	case "commit":
		return &Resource{
			URL:         urlStr,
			Content:     fmt.Sprintf("Submodule (gitlink) at %s (%s)", shown, rev),
			ContentType: "text/plain",
			Immutable:   &imm,
		}, nil
	case "blob":
		if entry.mode == "120000" {
			if entry.size > gitShowMaxSymlinkBytes {
				return nil, fmt.Errorf("Symlink '%s' at git revision %s has a %s target, exceeding the %s limit.",
					shown, rev, formatGitBytes(entry.size), formatGitBytes(gitShowMaxSymlinkBytes))
			}
			data, err := r.runBytes(ctx, "cat-file", "blob", entry.oid)
			if err != nil {
				return nil, err
			}
			return &Resource{
				URL:         urlStr,
				Content:     fmt.Sprintf("Symlink at %s (%s) -> %s", shown, rev, string(data)),
				ContentType: "text/plain",
				Immutable:   &imm,
			}, nil
		}
		if entry.size > gitShowMaxBlobBytes {
			return nil, fmt.Errorf("File '%s' at git revision %s is %s, exceeding the %s read limit.",
				shown, rev, formatGitBytes(entry.size), formatGitBytes(gitShowMaxBlobBytes))
		}
		data, err := r.runBytes(ctx, "cat-file", "blob", entry.oid)
		if err != nil {
			return nil, err
		}
		isPDF := strings.EqualFold(filepath.Ext(cleanPath), ".pdf") || bytes.HasPrefix(data, []byte("%PDF-"))
		if !isPDF && !hasGitImageMagic(data) && utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
			return &Resource{
				URL:         urlStr,
				Content:     string(data),
				ContentType: contentTypeForPath(cleanPath),
				Immutable:   &imm,
			}, nil
		}
		if data == nil {
			data = []byte{}
		}
		return &Resource{
			URL:         urlStr,
			Bytes:       data,
			ContentType: "application/octet-stream",
			Immutable:   &imm,
		}, nil
	default:
		return nil, fmt.Errorf("Unsupported git tree entry kind '%s' at git revision %s: %s", entry.kind, rev, shown)
	}
}

func (GitHandler) Resolve(c Context, u URL) (*Resource, error) {
	parsed, err := parseGitURL(u)
	if err != nil {
		return nil, err
	}
	ctx := contextSignal(c)
	repo, err := openGitRepo(ctx, resolveGitCwd(c))
	if err != nil {
		return nil, err
	}
	switch parsed.kind {
	case "overview":
		return repo.resolveOverview(ctx, u)
	case "status":
		return repo.resolveStatus(ctx, u)
	case "log":
		return repo.resolveLog(ctx, parsed.target, u)
	case "commit", "rev":
		rev := parsed.rev
		return repo.resolveCommit(ctx, rev, u, c)
	case "branch":
		return repo.resolveBranch(ctx, parsed.name, u)
	case "tag":
		return repo.resolveTag(ctx, parsed.name, u)
	case "diff":
		return repo.resolveDiff(ctx, parsed, u, c)
	case "show":
		return repo.resolveShow(ctx, parsed.rev, parsed.target, u)
	default:
		return nil, fmt.Errorf("Invalid git:// URL: %s", u.Href)
	}
}

func (GitHandler) Complete(c Context, query string) ([]Completion, error) {
	ctx := contextSignal(c)
	repo, err := openGitRepo(ctx, resolveGitCwd(c))
	if err != nil {
		return nil, nil
	}
	branches := repo.listBranches(ctx)
	commits := repo.logOnelines(ctx, gitCompleteCommitLimit)
	tags := ListGitTags(ctx, repo.commonDir, repo.root)

	candidates := []Completion{
		{Value: "status", Label: "status", Description: "working-tree status"},
		{Value: "log", Label: "log", Description: "commit history"},
		{Value: "diff", Label: "diff", Description: "uncommitted changes"},
		{Value: "diff/staged", Label: "diff/staged", Description: "staged changes"},
		{Value: "diff/unstaged", Label: "diff/unstaged", Description: "unstaged changes"},
	}
	for i, b := range branches {
		if i >= gitCompleteBranchLimit {
			break
		}
		candidates = append(candidates, Completion{
			Value:       "branch/" + b,
			Label:       b,
			Description: "branch",
		})
	}
	for _, entry := range commits {
		sha, subject, _ := strings.Cut(entry, " ")
		if sha == "" {
			continue
		}
		desc := subject
		if desc == "" {
			desc = "commit"
		}
		candidates = append(candidates, Completion{
			Value:       "commit/" + sha,
			Label:       sha,
			Description: desc,
		})
	}
	for i, t := range tags {
		if i >= gitCompleteTagLimit {
			break
		}
		candidates = append(candidates, Completion{
			Value:       "tag/" + t,
			Label:       t,
			Description: "tag",
		})
	}

	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return candidates, nil
	}
	var filtered []Completion
	for _, cand := range candidates {
		if strings.Contains(strings.ToLower(cand.Value), q) ||
			strings.Contains(strings.ToLower(cand.Label), q) ||
			strings.Contains(strings.ToLower(cand.Description), q) {
			filtered = append(filtered, cand)
		}
	}
	return filtered, nil
}
