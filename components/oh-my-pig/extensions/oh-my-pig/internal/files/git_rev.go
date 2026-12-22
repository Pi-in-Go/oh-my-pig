package files

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/urls"
)

// upstream: packages/coding-agent/src/tools/git-rev.ts,
//           packages/coding-agent/src/tools/read.ts (#readAtGitRev)

const (
	maxReadTreeBlobBytes  = 32 * 1024 * 1024
	maxSymlinkTargetBytes = 4096
)

type resolvedGitRev struct {
	repoRoot  string
	rev       string
	commitSHA string
}

func runGitFilesCmd(ctx context.Context, dir string, args ...string) ([]byte, error) {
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

// resolveGitRev resolves `rev` against the session's git repository once, failing cleanly if missing.
func resolveGitRev(ctx context.Context, cwd, rev string) (resolvedGitRev, error) {
	trimmed := strings.TrimSpace(rev)
	if trimmed == "" {
		return resolvedGitRev{}, fmt.Errorf("Git revision `rev` must be non-empty.")
	}
	if strings.HasPrefix(trimmed, "-") {
		return resolvedGitRev{}, fmt.Errorf("Invalid git revision `rev`: %s", trimmed)
	}
	if cwd == "" {
		if wd, err := os.Getwd(); err == nil {
			cwd = wd
		} else {
			cwd = "."
		}
	}
	rootOut, err := runGitFilesCmd(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return resolvedGitRev{}, fmt.Errorf("`rev` requires a git repository (not found from '%s')", cwd)
	}
	repoRoot := filepath.Clean(strings.TrimSpace(string(rootOut)))
	shaOut, err := runGitFilesCmd(ctx, repoRoot, "rev-parse", "--verify", trimmed+"^{commit}")
	if err != nil {
		return resolvedGitRev{}, fmt.Errorf("Git revision not found: %s", trimmed)
	}
	return resolvedGitRev{
		repoRoot:  repoRoot,
		rev:       trimmed,
		commitSHA: strings.TrimSpace(string(shaOut)),
	}, nil
}

func canonicalizeWithMissingTail(targetPath string) string {
	var missing []string
	current, err := filepath.Abs(targetPath)
	if err != nil {
		current = filepath.Clean(targetPath)
	}
	for {
		if real, err := filepath.EvalSymlinks(current); err == nil {
			if len(missing) == 0 {
				return real
			}
			parts := make([]string, 0, len(missing)+1)
			parts = append(parts, real)
			for i := len(missing) - 1; i >= 0; i-- {
				parts = append(parts, missing[i])
			}
			return filepath.Join(parts...)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return filepath.Clean(targetPath)
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

// toRepoRelPath computes a POSIX repo-relative path for absPath, rejecting escapes outside repoRoot.
// upstream: packages/coding-agent/src/tools/git-rev.ts:61-100
func toRepoRelPath(repoRoot, absPath string) (string, error) {
	resolvedRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		resolvedRoot = filepath.Clean(repoRoot)
	}
	resolvedTarget, err := filepath.Abs(absPath)
	if err != nil {
		resolvedTarget = filepath.Clean(absPath)
	}
	lexicalRel, relErr := filepath.Rel(resolvedRoot, resolvedTarget)
	if relErr == nil {
		if lexicalRel == "" || lexicalRel == "." {
			return "", nil
		}
		if lexicalRel != ".." && !strings.HasPrefix(lexicalRel, ".."+string(filepath.Separator)) && !filepath.IsAbs(lexicalRel) {
			return filepath.ToSlash(lexicalRel), nil
		}
	}

	// Reconcile root aliases (e.g. macOS /var -> /private/var) by canonicalizing
	// repoRoot and walking existing strict ancestors of resolvedTarget, never
	// calling EvalSymlinks on the target leaf itself.
	realRoot := canonicalizeWithMissingTail(resolvedRoot)
	tail := []string{filepath.Base(resolvedTarget)}
	cur := filepath.Dir(resolvedTarget)
	for {
		if realCur, err := filepath.EvalSymlinks(cur); err == nil {
			if realCur == realRoot {
				return strings.Join(tail, "/"), nil
			}
			subRel, sErr := filepath.Rel(realRoot, realCur)
			if sErr == nil && subRel != "" && subRel != ".." && !strings.HasPrefix(subRel, ".."+string(filepath.Separator)) && !filepath.IsAbs(subRel) {
				parts := append([]string{filepath.ToSlash(subRel)}, tail...)
				return strings.Join(parts, "/"), nil
			}
			if len(tail) == 1 && filepath.Join(realCur, tail[0]) == realRoot {
				return "", nil
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
	}
	return "", fmt.Errorf("Path escapes repository root '%s': %s", resolvedRoot, absPath)
}

func rejectNonLocalPathForRev(rawPath string) error {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return nil
	}
	lower := strings.ToLower(trimmed)
	for _, pfx := range []string{"http://", "https://", "ftp://", "ws://", "wss://"} {
		if strings.HasPrefix(lower, pfx) {
			return fmt.Errorf("Cannot combine `rev` with URL: %s", trimmed)
		}
	}
	if parseReadURLTargetDirect(trimmed) != nil {
		return fmt.Errorf("Cannot combine `rev` with URL: %s", trimmed)
	}
	norm := urls.Normalize(trimmed)
	if urls.CanHandle(norm) {
		return fmt.Errorf("Cannot combine `rev` with internal URL: %s", trimmed)
	}
	return nil
}

func parseReadURLTargetDirect(rawPath string) *parsedURLTarget {
	t, err := parseReadURLTarget(rawPath)
	if err != nil {
		return nil
	}
	return t
}

type gitTreeEntry struct {
	mode string
	kind string // "tree", "blob", "commit"
	oid  string
	size int64
	name string
}

func parseGitLsTreeLine(rec string) (gitTreeEntry, bool) {
	meta, pathPart, ok := strings.Cut(rec, "\t")
	if !ok {
		return gitTreeEntry{}, false
	}
	fields := strings.Fields(meta)
	if len(fields) < 3 {
		return gitTreeEntry{}, false
	}
	var size int64
	if len(fields) >= 4 && fields[3] != "-" {
		parsedSize, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil || parsedSize < 0 {
			return gitTreeEntry{}, false
		}
		size = parsedSize
	}
	return gitTreeEntry{
		mode: fields[0],
		kind: fields[1],
		oid:  fields[2],
		size: size,
		name: pathPart,
	}, true
}

func lookupGitTreeEntry(ctx context.Context, repoRoot, commitSHA, rel string) (gitTreeEntry, bool, error) {
	rel = strings.TrimSuffix(rel, "/")
	if rel == "" {
		return gitTreeEntry{mode: "040000", kind: "tree", oid: commitSHA, name: ""}, true, nil
	}
	out, err := runGitFilesCmd(ctx, repoRoot, "--literal-pathspecs", "ls-tree", "-z", "-l", commitSHA, "--", rel)
	if err != nil {
		return gitTreeEntry{}, false, err
	}
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		if entry, ok := parseGitLsTreeLine(string(rec)); ok && entry.name == rel {
			return entry, true, nil
		}
	}
	return gitTreeEntry{}, false, nil
}

func compareLocaleFiles(a, b string) int {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	if la != lb {
		if la < lb {
			return -1
		}
		return 1
	}
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func readGitTreeDirectoryListing(ctx context.Context, repoRoot, treeOID string) (string, error) {
	out, err := runGitFilesCmd(ctx, repoRoot, "ls-tree", "-z", treeOID)
	if err != nil {
		return "", err
	}
	type dirItem struct {
		name  string
		isDir bool
	}
	var items []dirItem
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		entry, ok := parseGitLsTreeLine(string(rec))
		if !ok {
			continue
		}
		items = append(items, dirItem{
			name:  entry.name,
			isDir: entry.kind == "tree",
		})
	}
	if len(items) == 0 {
		return "(empty directory)", nil
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].isDir != items[j].isDir {
			return items[i].isDir
		}
		return compareLocaleFiles(items[i].name, items[j].name) < 0
	})
	lines := make([]string, len(items))
	for i, it := range items {
		if it.isDir {
			lines[i] = it.name + "/"
		} else {
			lines[i] = it.name
		}
	}
	return strings.Join(lines, "\n"), nil
}

func gitRevContentType(rel string) string {
	if isMarkdownPath(rel) {
		return "text/markdown"
	}
	if strings.EqualFold(filepath.Ext(rel), ".json") {
		return "application/json"
	}
	return "text/plain"
}

// executeReadAtRevWithCtx implements `read` with the `rev` parameter (#22497).
// upstream: packages/coding-agent/src/tools/read.ts #readAtGitRev
func executeReadAtRevWithCtx(ctx sdk.Context, _ *hashline.Store, cwd, rawPath, rev string) (sdk.ToolResult, error) {
	if err := rejectNonLocalPathForRev(rawPath); err != nil {
		return sdk.ToolResult{}, err
	}
	sig := safeRunSignal(ctx)
	gitRev, err := resolveGitRev(sig, cwd, rev)
	if err != nil {
		return sdk.ToolResult{}, err
	}

	// At a revision a selector-shaped suffix is always a selector, never part of a tree entry's name.
	rawBasePath, sel := SplitPathAndSel(rawPath)
	parsed, err := ParseSel(sel)
	if err != nil {
		return sdk.ToolResult{}, err
	}
	if sel != "" && parsed.Kind == SelectorNone {
		return sdk.ToolResult{}, invalidSelectorErr(sel)
	}
	if parsed.Kind == SelectorConflicts {
		return sdk.ToolResult{}, fmt.Errorf("Cannot use :conflicts selector with `rev`.")
	}

	expandedBase := expandPath(rawBasePath)
	absPath := resolveToCwd(expandedBase, cwd)
	rel, err := toRepoRelPath(gitRev.repoRoot, absPath)
	if err != nil {
		return sdk.ToolResult{}, err
	}

	entry, found, err := lookupGitTreeEntry(sig, gitRev.repoRoot, gitRev.commitSHA, rel)
	if err != nil {
		return sdk.ToolResult{}, err
	}
	if !found {
		if beforeColon, _, hasColon := strings.Cut(rawBasePath, ":"); hasColon && archiveFormatFromPath(beforeColon) != "" {
			return sdk.ToolResult{}, fmt.Errorf("Cannot combine `rev` with archive paths: %s", rawBasePath)
		}
		target := rel
		if target == "" {
			target = "."
		}
		return sdk.ToolResult{}, fmt.Errorf("Path not found at git revision %s: %s", gitRev.rev, target)
	}

	switch entry.kind {
	case "tree":
		if parsed.IsMultiRange() {
			return sdk.ToolResult{}, fmt.Errorf("Multi-range line selectors are not supported for directory listings.")
		}
		listing, err := readGitTreeDirectoryListing(sig, gitRev.repoRoot, entry.oid)
		if err != nil {
			return sdk.ToolResult{}, err
		}
		res, err := renderInMemoryText(listing, rel, "directory", parsed, nil, "", 0, false, true, FileDisplayMode{})
		if err != nil {
			return sdk.ToolResult{}, err
		}
		details := ensureDetailsMap(&res)
		details["isDirectory"] = true
		details["rev"] = gitRev.rev
		return res, nil

	case "commit":
		return sdk.ToolResult{
			Content: fmt.Sprintf("Submodule (gitlink) at %s (%s)", rel, gitRev.rev),
			Details: map[string]any{"rev": gitRev.rev},
		}, nil

	case "blob":
		if entry.mode == "120000" {
			if entry.size > maxSymlinkTargetBytes {
				return sdk.ToolResult{}, fmt.Errorf("Symlink '%s' at revision %s has a %s target, exceeding the %s limit.",
					rel, gitRev.rev, formatBytes(entry.size), formatBytes(maxSymlinkTargetBytes))
			}
			blob, err := runGitFilesCmd(sig, gitRev.repoRoot, "cat-file", "blob", entry.oid)
			if err != nil {
				return sdk.ToolResult{}, err
			}
			return sdk.ToolResult{
				Content: fmt.Sprintf("Symlink at %s (%s) -> %s", rel, gitRev.rev, string(blob)),
				Details: map[string]any{"rev": gitRev.rev},
			}, nil
		}

		if entry.size > maxReadTreeBlobBytes {
			return sdk.ToolResult{}, fmt.Errorf("File '%s' at revision %s is %s, exceeding the %s read limit.",
				rel, gitRev.rev, formatBytes(entry.size), formatBytes(maxReadTreeBlobBytes))
		}
		data, err := runGitFilesCmd(sig, gitRev.repoRoot, "cat-file", "blob", entry.oid)
		if err != nil {
			return sdk.ToolResult{}, err
		}
		isPDF := strings.HasSuffix(strings.ToLower(rel), ".pdf")
		isText := !isPDF && utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 && detectImageMIME(data) == ""
		if isText {
			res, err := renderInMemoryText(string(data), rel, "file", parsed, nil, "", 0, false, true, FileDisplayMode{})
			if err != nil {
				return sdk.ToolResult{}, err
			}
			details := ensureDetailsMap(&res)
			details["fileSize"] = entry.size
			details["rev"] = gitRev.rev
			details["contentType"] = gitRevContentType(rel)
			return res, nil
		}

		tmpDir, err := os.MkdirTemp("", "omp-git-rev-*")
		if err != nil {
			return sdk.ToolResult{}, err
		}
		defer os.RemoveAll(tmpDir)
		baseName := filepath.Base(rel)
		if baseName == "" || baseName == "." || baseName == ".." {
			baseName = "blob"
		}
		tmpFile := filepath.Join(tmpDir, baseName)
		if err := os.WriteFile(tmpFile, data, 0o600); err != nil {
			return sdk.ToolResult{}, err
		}
		readArg := tmpFile
		if sel != "" {
			readArg = tmpFile + ":" + sel
		}
		res, err := readFilesystemPath(ctx, nil, cwd, readArg, &locatedURLOpts{immutable: true})
		if err != nil {
			return sdk.ToolResult{}, err
		}
		details := ensureDetailsMap(&res)
		details["rev"] = gitRev.rev
		delete(details, "resolvedPath")
		return res, nil

	default:
		return sdk.ToolResult{}, fmt.Errorf("Unsupported git tree entry kind '%s' at revision %s: %s", entry.kind, gitRev.rev, rel)
	}
}
