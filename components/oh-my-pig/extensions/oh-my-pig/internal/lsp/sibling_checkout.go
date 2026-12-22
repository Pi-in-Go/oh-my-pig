package lsp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Servers rooted at another checkout of the session's repository.
// upstream: packages/coding-agent/src/lsp/client.ts (gitObjectStore, siblingCheckoutRoot, getClientForFile)

func realPathOf(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	// A file that does not exist yet: resolve its directory.
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		return filepath.Join(resolved, filepath.Base(p))
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

// gitCheckoutRoot returns the nearest directory from dir upward holding a
// `.git` entry, or "".
func gitCheckoutRoot(dir string) string {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// gitCommonDir returns the common git directory of the checkout rooted at
// root: `.git` itself, or for a linked worktree the directory its `commondir`
// file names.
func gitCommonDir(root string) string {
	dotGit := filepath.Join(root, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return dotGit
	}
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return ""
	}
	gitDir, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return ""
	}
	gitDir = strings.TrimSpace(gitDir)
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(root, gitDir)
	}
	common, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return gitDir
	}
	commonDir := strings.TrimSpace(string(common))
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(gitDir, commonDir)
	}
	return commonDir
}

// gitObjectStore returns the object store a git checkout reads: the one it
// borrows through `objects/info/alternates` (an isolated copy), else its
// common dir's own. Linked worktrees share a common dir, so every checkout of
// one repository names the same store.
func gitObjectStore(root string) string {
	commonDir := gitCommonDir(root)
	if commonDir == "" {
		return ""
	}
	objects := filepath.Join(commonDir, "objects")
	if raw, err := os.ReadFile(filepath.Join(objects, "info", "alternates")); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if !filepath.IsAbs(line) {
				line = filepath.Join(objects, line)
			}
			objects = line
			break
		}
	}
	resolved, err := filepath.EvalSymlinks(objects)
	if err != nil {
		return ""
	}
	return resolved
}

// siblingCheckoutRoot returns the root for a client serving filePath in place
// of the one rooted at cwd: the checkout holding the file, when it is another
// checkout of the repository holding cwd (a linked worktree, or a copy
// borrowing its objects). Where cwd is a subdirectory of its checkout, the
// same subdirectory of the other checkout, when it holds the file. Unrelated
// checkouts and files outside any checkout get "": no server is started for
// them.
func siblingCheckoutRoot(cwd, filePath string) string {
	realCwd := realPathOf(cwd)
	realFile := realPathOf(filePath)
	if isPathInsideWorkspace(realFile, realCwd) {
		return ""
	}
	ownRoot := gitCheckoutRoot(realCwd)
	checkout := gitCheckoutRoot(filepath.Dir(realFile))
	if ownRoot == "" || checkout == "" || ownRoot == checkout {
		return ""
	}
	ownStore, otherStore := gitObjectStore(ownRoot), gitObjectStore(checkout)
	if ownStore == "" || ownStore != otherStore {
		return ""
	}
	if rel, err := filepath.Rel(ownRoot, realCwd); err == nil && rel != "." {
		if mirrored := filepath.Join(checkout, rel); isPathInsideWorkspace(realFile, mirrored) {
			return mirrored
		}
	}
	return checkout
}

// GetClientForFile returns the client for cfg to serve filePath with: the one
// rooted at cwd, or one rooted at the file's checkout when that is another
// checkout of the same repository (siblingCheckoutRoot). The checkout's client
// is owned, trust-scoped and idle-reaped like any other; its binary is the one
// already resolved for the session, never one from the other checkout.
func (m *ClientManager) GetClientForFile(
	ctx context.Context,
	sessionID string,
	trusted bool,
	idleTimeoutMs int,
	cfg ServerConfig,
	cwd, filePath string,
	initTimeout time.Duration,
) (*Client, error) {
	root := cwd
	if filePath != "" {
		if sibling := siblingCheckoutRoot(cwd, filePath); sibling != "" {
			root = sibling
		}
	}
	return m.GetOrCreateClientForSessionWithTrust(ctx, sessionID, trusted, idleTimeoutMs, cfg, root, initTimeout)
}
