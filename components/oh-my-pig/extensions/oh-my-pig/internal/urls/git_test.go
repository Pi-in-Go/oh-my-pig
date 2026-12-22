package urls

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// upstream: packages/coding-agent/test/internal-urls/git-protocol.test.ts

type gitTestEnv struct {
	tempDir       string
	repoDir       string
	nonGitDir     string
	initialSHA    string
	mainSecondSHA string
	featureSHA    string
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test Author",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test Author",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func setupGitTestEnv(t *testing.T) gitTestEnv {
	t.Helper()
	tempDir := t.TempDir()
	repoDir := filepath.Join(tempDir, "repo")
	nonGitDir := filepath.Join(tempDir, "plain")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nonGitDir, 0o755); err != nil {
		t.Fatal(err)
	}

	runTestGit(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Demo\nhello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repoDir, "add", "README.md")
	runTestGit(t, repoDir, "commit", "-m", "Initial commit")
	initialSHA := runTestGit(t, repoDir, "rev-parse", "HEAD")

	runTestGit(t, repoDir, "tag", "v0.1")
	runTestGit(t, repoDir, "tag", "v0.2")
	runTestGit(t, repoDir, "tag", "release/v1.0")
	runTestGit(t, repoDir, "tag", "-a", "v0.15", "-m", "Annotated v0.15")

	runTestGit(t, repoDir, "checkout", "-b", "feat/unified-selector")
	if err := os.WriteFile(filepath.Join(repoDir, "feature.ts"), []byte("export const feature = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repoDir, "add", "feature.ts")
	runTestGit(t, repoDir, "commit", "-m", "Add unified selector")
	featureSHA := runTestGit(t, repoDir, "rev-parse", "HEAD")

	runTestGit(t, repoDir, "checkout", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Demo\nhello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repoDir, "add", "README.md")
	runTestGit(t, repoDir, "commit", "-m", "Update README on main")
	mainSecondSHA := runTestGit(t, repoDir, "rev-parse", "HEAD")

	runTestGit(t, repoDir, "update-ref", "refs/remotes/origin/main", mainSecondSHA)
	runTestGit(t, repoDir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	return gitTestEnv{
		tempDir:       tempDir,
		repoDir:       repoDir,
		nonGitDir:     nonGitDir,
		initialSHA:    initialSHA,
		mainSecondSHA: mainSecondSHA,
		featureSHA:    featureSHA,
	}
}

func TestListGitTags(t *testing.T) {
	env := setupGitTestEnv(t)
	runTestGit(t, env.repoDir, "pack-refs", "--all")
	runTestGit(t, env.repoDir, "tag", "v0.16")
	runTestGit(t, env.repoDir, "tag", "v0.02")
	commonDir := filepath.Join(env.repoDir, ".git")
	if err := os.WriteFile(filepath.Join(commonDir, "refs", "tags", "v0.15"), []byte(env.initialSHA+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := ListGitTags(context.Background(), commonDir, env.repoDir)
	want := []string{"v0.16", "v0.15", "v0.2", "v0.02", "v0.1", "release/v1.0"}
	if !slices.Equal(got, want) {
		t.Fatalf("ListGitTags = %v, want %v", got, want)
	}
}

func TestGitProtocolHandlerRoutes(t *testing.T) {
	resetAll(t)
	RegisterExtension(nil)
	env := setupGitTestEnv(t)

	resolve := func(u string, cwd string) (*Resource, error) {
		if cwd == "" {
			cwd = env.repoDir
		}
		return Resolve(Context{Cwd: cwd}, u)
	}

	// Overview
	ov, err := resolve("git://", "")
	if err != nil {
		t.Fatalf("git:// failed: %v", err)
	}
	if ov.ContentType != "text/markdown" || ov.Immutable == nil || *ov.Immutable {
		t.Fatalf("unexpected overview metadata: %+v", ov)
	}
	for _, needle := range []string{"`main`", "`feat/unified-selector`", "`v0.15`", "`release/v1.0`", "Update README on main", "Initial commit"} {
		if !strings.Contains(ov.Content, needle) {
			t.Fatalf("overview missing %q:\n%s", needle, ov.Content)
		}
	}

	// ActiveRepoRoot override when cwd is non-git parent
	if _, err := resolve("git://", env.tempDir); err == nil || !strings.Contains(err.Error(), "git:// requires a git repository") {
		t.Fatalf("expected non-git error from tempDir, got %v", err)
	}
	ovActive, err := Resolve(Context{Cwd: env.tempDir, ActiveRepoRoot: env.repoDir}, "git://")
	if err != nil || !strings.Contains(ovActive.Content, "Update README on main") {
		t.Fatalf("ActiveRepoRoot overview failed: res=%v err=%v", ovActive, err)
	}

	// Diff routes: uncommitted, staged, unstaged, branch
	clean, err := resolve("git://diff", "")
	if err != nil || !strings.Contains(clean.Content, "No changes.") {
		t.Fatalf("clean git://diff failed: res=%v err=%v", clean, err)
	}

	runTestGit(t, env.repoDir, "checkout", "feat/unified-selector")
	branchDiff, err := resolve("git://diff/main", "")
	if err != nil {
		t.Fatalf("git://diff/main failed: %v", err)
	}
	if !strings.Contains(branchDiff.Content, "feature.ts") || strings.Contains(branchDiff.Content, "README.md") {
		t.Fatalf("unexpected branch diff:\n%s", branchDiff.Content)
	}
	runTestGit(t, env.repoDir, "checkout", "main")

	if err := os.WriteFile(filepath.Join(env.repoDir, "README.md"), []byte("# Demo\nstaged edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, env.repoDir, "add", "README.md")
	if err := os.WriteFile(filepath.Join(env.repoDir, "README.md"), []byte("# Demo\nstaged edit\nunstaged edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	allDiff, err := resolve("git://diff", "")
	if err != nil || !strings.Contains(allDiff.Content, "+staged edit") || !strings.Contains(allDiff.Content, "+unstaged edit") {
		t.Fatalf("allDiff unexpected: res=%v err=%v", allDiff, err)
	}
	stagedDiff, err := resolve("git://diff/staged", "")
	if err != nil || !strings.Contains(stagedDiff.Content, "+staged edit") || strings.Contains(stagedDiff.Content, "+unstaged edit") {
		t.Fatalf("stagedDiff unexpected: res=%v err=%v", stagedDiff, err)
	}
	unstagedDiff, err := resolve("git://diff/unstaged", "")
	if err != nil || !strings.Contains(unstagedDiff.Content, "+unstaged edit") || strings.Contains(unstagedDiff.Content, "+staged edit") {
		t.Fatalf("unstagedDiff unexpected: res=%v err=%v", unstagedDiff, err)
	}
	runTestGit(t, env.repoDir, "reset", "--hard", "HEAD")

	// Commit and fallback rev
	fullCommit, err := resolve("git://commit/"+env.featureSHA, "")
	if err != nil {
		t.Fatalf("git://commit/sha failed: %v", err)
	}
	if fullCommit.Immutable == nil || !*fullCommit.Immutable {
		t.Fatalf("expected full SHA commit to be immutable")
	}
	for _, needle := range []string{env.featureSHA, "Test Author <test@example.com>", "Add unified selector", "`feature.ts` (+1 -0)", "+export const feature = 1;"} {
		if !strings.Contains(fullCommit.Content, needle) {
			t.Fatalf("commit missing %q:\n%s", needle, fullCommit.Content)
		}
	}

	headCommit, err := resolve("git://commit/HEAD", "")
	if err != nil || headCommit.Immutable == nil || *headCommit.Immutable || !strings.Contains(headCommit.Content, env.mainSecondSHA) {
		t.Fatalf("HEAD commit unexpected: res=%v err=%v", headCommit, err)
	}

	// Branch
	branchRes, err := resolve("git://branch/feat/unified-selector", "")
	if err != nil {
		t.Fatalf("git://branch failed: %v", err)
	}
	for _, needle := range []string{"# Branch `feat/unified-selector`", "Compared to `main`: 1 ahead, 1 behind", env.featureSHA, "Add unified selector"} {
		if !strings.Contains(branchRes.Content, needle) {
			t.Fatalf("branch missing %q:\n%s", needle, branchRes.Content)
		}
	}
	encodedBranch, err := resolve("git://branch/feat%2Funified-selector", "")
	if err != nil || encodedBranch.Content != branchRes.Content {
		t.Fatalf("encoded branch mismatch: err=%v", err)
	}
	mainBranch, err := resolve("git://branch/main", "")
	if err != nil || !strings.Contains(mainBranch.Content, "Status: current HEAD branch") {
		t.Fatalf("main branch unexpected: res=%v err=%v", mainBranch, err)
	}

	// Tag
	tagRes, err := resolve("git://tag/v0.15", "")
	if err != nil {
		t.Fatalf("git://tag/v0.15 failed: %v", err)
	}
	for _, needle := range []string{"# Tag `v0.15`", env.initialSHA, "Initial commit", "`v0.15`", "`release/v1.0`"} {
		if !strings.Contains(tagRes.Content, needle) {
			t.Fatalf("tag missing %q:\n%s", needle, tagRes.Content)
		}
	}
	nestedTag, err := resolve("git://tag/release/v1.0", "")
	if err != nil || !strings.Contains(nestedTag.Content, "# Tag `release/v1.0`") {
		t.Fatalf("nested tag unexpected: res=%v err=%v", nestedTag, err)
	}

	// Fallback git://<rev>
	byHead, err := resolve("git://HEAD", "")
	if err != nil || (byHead.Immutable != nil && *byHead.Immutable) || !strings.Contains(byHead.Content, env.mainSecondSHA) {
		t.Fatalf("git://HEAD unexpected: res=%v err=%v", byHead, err)
	}
	bySHA, err := resolve("git://"+env.initialSHA, "")
	if err != nil || bySHA.Immutable == nil || !*bySHA.Immutable || !strings.Contains(bySHA.Content, "Initial commit") {
		t.Fatalf("git://<sha> unexpected: res=%v err=%v", bySHA, err)
	}

	// Errors
	for _, tc := range []struct {
		url  string
		cwd  string
		want string
	}{
		{"git://commit/", "", "expected git://commit/<rev>"},
		{"git://branch/nonexistent", "", "Git branch not found: nonexistent"},
		{"git://tag/nonexistent", "", "Git tag not found: nonexistent"},
		{"git://", env.nonGitDir, "requires a git repository"},
		{"git://tree/main/README.md", "", `git://tree/ is not supported. Use git://show/<rev>:<path> instead.`},
		{"git://main/nonexistent.ts", "", "Git commit 'main/nonexistent.ts' could not be resolved"},
		{"git://diff/nonexistent..HEAD", "", `git diff revision: couldn't parse revision, input="nonexistent"`},
		{"git://commit/--exec=bad", "", "could not be resolved"},
	} {
		if _, err := resolve(tc.url, tc.cwd); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("resolve(%q) = %v, want substring %q", tc.url, err, tc.want)
		}
	}
}

func TestGitProtocolStatusLogDiffRangesAndSpill(t *testing.T) {
	resetAll(t)
	RegisterExtension(nil)
	env := setupGitTestEnv(t)

	// Status
	runTestGit(t, env.repoDir, "config", "branch.main.remote", "origin")
	runTestGit(t, env.repoDir, "config", "branch.main.merge", "refs/heads/main")
	cleanStatus, err := Resolve(Context{Cwd: env.repoDir}, "git://status")
	if err != nil || !strings.Contains(cleanStatus.Content, "Clean working tree.") || !strings.Contains(cleanStatus.Content, "Upstream: `origin/main` (0 ahead, 0 behind)") {
		t.Fatalf("clean status unexpected: res=%v err=%v", cleanStatus, err)
	}

	_ = os.WriteFile(filepath.Join(env.repoDir, "README.md"), []byte("# Demo\nstaged line\n"), 0o644)
	runTestGit(t, env.repoDir, "add", "README.md")
	_ = os.WriteFile(filepath.Join(env.repoDir, "README.md"), []byte("# Demo\nstaged line\nunstaged line\n"), 0o644)
	_ = os.WriteFile(filepath.Join(env.repoDir, "notes.txt"), []byte("untracked\n"), 0o644)

	statusRes, err := Resolve(Context{Cwd: env.repoDir}, "git://status")
	if err != nil {
		t.Fatalf("status failed: %v", err)
	}
	for _, needle := range []string{"## Staged (1)", "## Unstaged (1)", "## Untracked (1)", "`notes.txt`"} {
		if !strings.Contains(statusRes.Content, needle) {
			t.Fatalf("status missing %q:\n%s", needle, statusRes.Content)
		}
	}
	noUntracked, err := Resolve(Context{Cwd: env.repoDir}, "git://status?untracked=no")
	if err != nil || strings.Contains(noUntracked.Content, "## Untracked") {
		t.Fatalf("?untracked=no unexpected: res=%v err=%v", noUntracked, err)
	}
	scoped, err := Resolve(Context{Cwd: env.repoDir}, "git://status?path=notes.txt")
	if err != nil || !strings.Contains(scoped.Content, "## Untracked (1)") || strings.Contains(scoped.Content, "## Staged") {
		t.Fatalf("?path=notes.txt unexpected: res=%v err=%v", scoped, err)
	}
	runTestGit(t, env.repoDir, "reset", "--hard", "HEAD")
	_ = os.Remove(filepath.Join(env.repoDir, "notes.txt"))

	// Log
	_ = os.WriteFile(filepath.Join(env.repoDir, "src-file.ts"), []byte("export const x = 1;\n"), 0o644)
	runTestGit(t, env.repoDir, "add", "src-file.ts")
	runTestGit(t, env.repoDir, "commit", "-m", "Add src-file needle")

	limited, err := Resolve(Context{Cwd: env.repoDir}, "git://log?limit=1")
	if err != nil || !strings.Contains(limited.Content, "Add src-file needle") || strings.Contains(limited.Content, "Initial commit") {
		t.Fatalf("log ?limit=1 unexpected: res=%v err=%v", limited, err)
	}
	twoDotLog, err := Resolve(Context{Cwd: env.repoDir}, "git://log/main..feat/unified-selector")
	if err != nil || !strings.Contains(twoDotLog.Content, "Add unified selector") || strings.Contains(twoDotLog.Content, "Update README on main") {
		t.Fatalf("log two-dot unexpected: res=%v err=%v", twoDotLog, err)
	}
	if _, err := Resolve(Context{Cwd: env.repoDir}, "git://log/main...feat/unified-selector"); err == nil || !strings.Contains(err.Error(), "use 'git://log/main..feat/unified-selector' instead") {
		t.Fatalf("expected three-dot log error, got %v", err)
	}
	byPath, err := Resolve(Context{Cwd: env.repoDir}, "git://log?path=src-file.ts")
	if err != nil || !strings.Contains(byPath.Content, "Add src-file needle") || strings.Contains(byPath.Content, "Update README on main") {
		t.Fatalf("log ?path unexpected: res=%v err=%v", byPath, err)
	}
	byGrep, err := Resolve(Context{Cwd: env.repoDir}, "git://log?grep=NEEDLE")
	if err != nil || !strings.Contains(byGrep.Content, "Add src-file needle") || strings.Contains(byGrep.Content, "Update README on main") {
		t.Fatalf("log ?grep unexpected: res=%v err=%v", byGrep, err)
	}

	// Diff ranges, ?stat=1, ?path=, Unicode ellipsis
	_ = os.WriteFile(filepath.Join(env.repoDir, "other.txt"), []byte("other\n"), 0o644)
	runTestGit(t, env.repoDir, "add", "other.txt")
	runTestGit(t, env.repoDir, "commit", "-m", "Add other and keep README")

	twoDotDiff, err := Resolve(Context{Cwd: env.repoDir}, fmt.Sprintf("git://diff/%s..%s", env.initialSHA, env.mainSecondSHA))
	if err != nil || twoDotDiff.Immutable == nil || !*twoDotDiff.Immutable || !strings.Contains(twoDotDiff.Content, "+hello world") {
		t.Fatalf("diff two-dot unexpected: res=%v err=%v", twoDotDiff, err)
	}
	threeDotDiff, err := Resolve(Context{Cwd: env.repoDir}, "git://diff/main...feat/unified-selector")
	if err != nil || (threeDotDiff.Immutable != nil && *threeDotDiff.Immutable) || !strings.Contains(threeDotDiff.Content, "feature.ts") || strings.Contains(threeDotDiff.Content, "README.md") {
		t.Fatalf("diff three-dot unexpected: res=%v err=%v", threeDotDiff, err)
	}
	unicodeDiff, err := Resolve(Context{Cwd: env.repoDir}, "git://diff/main\u2026feat/unified-selector")
	if err != nil || !strings.Contains(unicodeDiff.Content, "feature.ts") || strings.Contains(unicodeDiff.Content, "README.md") {
		t.Fatalf("diff unicode ellipsis unexpected: res=%v err=%v", unicodeDiff, err)
	}
	statOnly, err := Resolve(Context{Cwd: env.repoDir}, fmt.Sprintf("git://diff/%s..%s?stat=1", env.initialSHA, env.mainSecondSHA))
	if err != nil || !strings.Contains(statOnly.Content, "`README.md` (+1 -1)") || strings.Contains(statOnly.Content, "## Patch") {
		t.Fatalf("diff ?stat=1 unexpected: res=%v err=%v", statOnly, err)
	}
	pathFiltered, err := Resolve(Context{Cwd: env.repoDir}, fmt.Sprintf("git://diff/%s..HEAD?path=other.txt", env.initialSHA))
	if err != nil || !strings.Contains(pathFiltered.Content, "other.txt") || strings.Contains(pathFiltered.Content, "README.md") {
		t.Fatalf("diff ?path unexpected: res=%v err=%v", pathFiltered, err)
	}
	commitStatOnly, err := Resolve(Context{Cwd: env.repoDir}, "git://commit/"+env.featureSHA+"?stat=1")
	if err != nil || !strings.Contains(commitStatOnly.Content, "`feature.ts` (+1 -0)") || strings.Contains(commitStatOnly.Content, "## Patch") {
		t.Fatalf("commit ?stat=1 unexpected: res=%v err=%v", commitStatOnly, err)
	}
	commitMissPath, err := Resolve(Context{Cwd: env.repoDir}, "git://commit/"+env.featureSHA+"?path=README.md")
	if err != nil || !strings.Contains(commitMissPath.Content, "No changes matching path filter") || strings.Contains(commitMissPath.Content, "## Patch") {
		t.Fatalf("commit miss path unexpected: res=%v err=%v", commitMissPath, err)
	}

	// Unborn HEAD diff
	unbornDir := filepath.Join(env.tempDir, "unborn")
	_ = os.MkdirAll(unbornDir, 0o755)
	runTestGit(t, unbornDir, "init", "-b", "main")
	_ = os.WriteFile(filepath.Join(unbornDir, "first.txt"), []byte("first line\n"), 0o644)
	runTestGit(t, unbornDir, "add", "first.txt")
	unbornDiff, err := Resolve(Context{Cwd: unbornDir}, "git://diff")
	if err != nil || strings.Contains(unbornDiff.Content, "No changes.") || !strings.Contains(unbornDiff.Content, "+first line") {
		t.Fatalf("unborn diff unexpected: res=%v err=%v", unbornDiff, err)
	}

	// Oversized patch without session allocator -> bounded message
	var bigBuf strings.Builder
	for i := 0; i < 2500; i++ {
		fmt.Fprintf(&bigBuf, "added line %05d abcdef0123456789abcdef0123456789\n", i)
	}
	_ = os.WriteFile(filepath.Join(env.repoDir, "big.txt"), []byte(bigBuf.String()), 0o644)
	runTestGit(t, env.repoDir, "add", "big.txt")

	noSessionDiff, err := Resolve(Context{Cwd: env.repoDir}, "git://diff/staged")
	if err != nil {
		t.Fatalf("staged big diff failed: %v", err)
	}
	if !strings.Contains(noSessionDiff.Content, "[Patch exceeds 64 KiB; stats only. Append ?path=<path> to scope.]") || strings.Contains(noSessionDiff.Content, "```diff") {
		t.Fatalf("expected bounded patch message without session, got:\n%s", noSessionDiff.Content)
	}

	// Oversized patch WITH local root override + live session SDK context -> spills to local://<N>.log
	spillRoot := filepath.Join(env.tempDir, "local-spill")
	SetLocalRootOverrideForTests(func(sdk.Context) (string, error) { return spillRoot, nil })
	defer SetLocalRootOverrideForTests(nil)

	ext := sdk.New("git-spill-test")
	var spilledDiff *Resource
	var spillErr error
	ext.OnEvent(sdk.EventAgentStart, func(c sdk.Context, _ map[string]any) (any, error) {
		spilledDiff, spillErr = Resolve(Context{SDK: c, Cwd: env.repoDir}, "git://diff/staged")
		return nil, nil
	})
	host := startFakeHost(t, ext, fakeHostOpts{SessionID: "spill-test", Cwd: env.repoDir})
	host.fireEvent(sdk.EventAgentStart, map[string]any{})
	err = spillErr
	if err != nil {
		t.Fatalf("spilled staged diff failed: %v", err)
	}
	m := regexp.MustCompile(`local://(\d+)\.log`).FindStringSubmatch(spilledDiff.Content)
	if m == nil {
		t.Fatalf("expected local://<N>.log in spilled diff:\n%s", spilledDiff.Content)
	}
	spillBytes, err := os.ReadFile(filepath.Join(spillRoot, m[1]+".log"))
	if err != nil || !strings.Contains(string(spillBytes), "+added line 00000") {
		t.Fatalf("spill file unexpected: err=%v", err)
	}
}

func TestGitProtocolCompleteAndShallowBoundary(t *testing.T) {
	resetAll(t)
	RegisterExtension(nil)
	env := setupGitTestEnv(t)

	all, ok, err := Complete(Context{Cwd: env.repoDir}, "git", "")
	if err != nil || !ok {
		t.Fatalf("Complete failed: ok=%v err=%v", ok, err)
	}
	var values []string
	for _, c := range all {
		values = append(values, c.Value)
	}
	for _, want := range []string{"status", "log", "diff", "branch/feat/unified-selector", "branch/main", "commit/" + env.mainSecondSHA[:7], "tag/v0.15", "tag/release/v1.0"} {
		if !slices.Contains(values, want) {
			t.Fatalf("Complete missing %q in %v", want, values)
		}
	}

	filtered, ok, err := Complete(Context{Cwd: env.repoDir}, "git", "unified")
	if err != nil || !ok || len(filtered) != 1 || filtered[0].Value != "branch/feat/unified-selector" {
		t.Fatalf("filtered Complete = %+v, ok=%v, err=%v", filtered, ok, err)
	}

	outside, ok, err := Complete(Context{Cwd: env.nonGitDir}, "git", "")
	if err != nil || !ok || len(outside) != 0 {
		t.Fatalf("outside Complete = %+v, ok=%v, err=%v", outside, ok, err)
	}

	// Shallow boundary commit
	shallowDir := filepath.Join(env.tempDir, "shallow")
	runTestGit(t, env.tempDir, "clone", "--depth", "1", "--branch", "main", "file://"+env.repoDir, shallowDir)
	shallowRes, err := Resolve(Context{Cwd: shallowDir}, "git://commit/"+env.mainSecondSHA)
	if err != nil {
		t.Fatalf("shallow commit failed: %v", err)
	}
	if !strings.Contains(shallowRes.Content, "[Stats unavailable: shallow clone boundary, parent commit not fetched.]") ||
		!strings.Contains(shallowRes.Content, "[Patch unavailable: shallow clone boundary, parent commit not fetched.]") ||
		(shallowRes.Immutable != nil && *shallowRes.Immutable) {
		t.Fatalf("shallow boundary unexpected:\n%s", shallowRes.Content)
	}
}

func TestGitProtocolShow(t *testing.T) {
	resetAll(t)
	RegisterExtension(nil)
	env := setupGitTestEnv(t)

	// Add a subdirectory, binary image with '#' in name, and a symlink on feat/unified-selector.
	runTestGit(t, env.repoDir, "checkout", "feat/unified-selector")
	_ = os.MkdirAll(filepath.Join(env.repoDir, "nested"), 0o755)
	_ = os.WriteFile(filepath.Join(env.repoDir, "nested", "x#1.png"), []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00}, 0o644)
	_ = os.Symlink("../README.md", filepath.Join(env.repoDir, "nested", "link-readme"))
	runTestGit(t, env.repoDir, "add", "nested")
	runTestGit(t, env.repoDir, "commit", "-m", "Add nested tree, image, and symlink")
	runTestGit(t, env.repoDir, "checkout", "main")

	// UTF-8 file from another branch without checking it out (branch ref is mutable).
	fileRes, err := Resolve(Context{Cwd: env.repoDir}, "git://show/feat/unified-selector:feature.ts")
	if err != nil {
		t.Fatalf("git://show file failed: %v", err)
	}
	if !strings.Contains(fileRes.Content, "export const feature = 1;") || fileRes.Immutable == nil || *fileRes.Immutable {
		t.Fatalf("unexpected git://show file result: %+v", fileRes)
	}
	shaRes, err := Resolve(Context{Cwd: env.repoDir}, "git://show/"+env.featureSHA+":feature.ts")
	if err != nil {
		t.Fatalf("git://show full SHA failed: %v", err)
	}
	if !strings.Contains(shaRes.Content, "export const feature = 1;") || shaRes.Immutable == nil || !*shaRes.Immutable {
		t.Fatalf("expected full SHA git://show to be immutable, got %+v", shaRes)
	}

	// Root directory listing (`git://show/<rev>:`)
	rootRes, err := Resolve(Context{Cwd: env.repoDir}, "git://show/feat/unified-selector:")
	if err != nil {
		t.Fatalf("git://show root failed: %v", err)
	}
	if !rootRes.IsDirectory || !strings.Contains(rootRes.Content, "nested/") || !strings.Contains(rootRes.Content, "feature.ts") {
		t.Fatalf("unexpected git://show root listing: %+v", rootRes)
	}

	// Subdirectory listing
	subRes, err := Resolve(Context{Cwd: env.repoDir}, "git://show/feat/unified-selector:nested")
	if err != nil {
		t.Fatalf("git://show subdir failed: %v", err)
	}
	if !subRes.IsDirectory || !strings.Contains(subRes.Content, "x#1.png") {
		t.Fatalf("unexpected git://show subdir listing: %+v", subRes)
	}

	// Percent-encoded binary blob
	imgRes, err := Resolve(Context{Cwd: env.repoDir}, "git://show/feat/unified-selector:nested/x%231.png")
	if err != nil {
		t.Fatalf("git://show binary failed: %v", err)
	}
	if len(imgRes.Bytes) == 0 || imgRes.ContentType != "application/octet-stream" {
		t.Fatalf("expected binary bytes for image, got %+v", imgRes)
	}

	// Symlink entry
	linkRes, err := Resolve(Context{Cwd: env.repoDir}, "git://show/feat/unified-selector:nested/link-readme")
	if err != nil {
		t.Fatalf("git://show symlink failed: %v", err)
	}
	if !strings.Contains(linkRes.Content, "Symlink at nested/link-readme (feat/unified-selector) -> ../README.md") {
		t.Fatalf("unexpected git://show symlink result: %+v", linkRes)
	}

	// Error cases
	for _, tc := range []struct {
		url  string
		want string
	}{
		{"git://show/:README.md", "expected git://show/<rev>:<path>"},
		{"git://show/nonexistent:README.md", "Git revision not found: nonexistent"},
		{"git://show/-flag:README.md", "Invalid git revision: -flag"},
		{"git://show/main:feature.ts", "Path not found at git revision main: feature.ts"},
		{"git://show/main", "expected git://show/<rev>:<path>"},
	} {
		if _, err := Resolve(Context{Cwd: env.repoDir}, tc.url); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("Resolve(%q) = %v, want substring %q", tc.url, err, tc.want)
		}
	}
}

func runTestGitWithStdin(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test Author",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test Author",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestGitProtocolAuditRangeAndQueryValidation(t *testing.T) {
	resetAll(t)
	RegisterExtension(nil)
	env := setupGitTestEnv(t)

	for _, tc := range []struct {
		url  string
		want string
	}{
		{"git://diff/a..b..c", "Invalid git range 'a..b..c': expected <base>..<head>"},
		{"git://log/a..b..c", "Invalid git range 'a..b..c': expected <base>..<head>"},
		{"git://diff?stat=%20bad%20", "Invalid ?stat= bad : expected 1, true, 0, or false"},
		{"git://log?limit=%2B5", "Invalid ?limit=+5: expected positive integer"},
		{"git://show/main", "Invalid git:// URL: expected git://show/<rev>:<path>"},
	} {
		if _, err := Resolve(Context{Cwd: env.repoDir}, tc.url); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("Resolve(%q) = %v, want substring %q", tc.url, err, tc.want)
		}
	}
}

func TestGitProtocolAuditShowEdgeCases(t *testing.T) {
	resetAll(t)
	RegisterExtension(nil)
	env := setupGitTestEnv(t)

	// Build a tree with: literal glob filename, PDF with pure ASCII bytes,
	// submodule gitlink, oversize symlink (>4096 bytes), and nested dir.
	globBlob := runTestGitWithStdin(t, env.repoDir, "literal glob content\n", "hash-object", "-w", "--stdin")
	pdfBlob := runTestGitWithStdin(t, env.repoDir, "%PDF-1.4\n%%EOF\n", "hash-object", "-w", "--stdin")
	bigLinkTarget := strings.Repeat("a/", 2100) + "end"
	bigLinkBlob := runTestGitWithStdin(t, env.repoDir, bigLinkTarget, "hash-object", "-w", "--stdin")

	subTree := runTestGitWithStdin(t, env.repoDir,
		"100644 blob "+globBlob+"\ta[1].txt\n",
		"mktree",
	)
	rootTree := runTestGitWithStdin(t, env.repoDir,
		"040000 tree "+subTree+"\tnested\n"+
			"100644 blob "+pdfBlob+"\tascii-doc.bin\n"+
			"120000 blob "+bigLinkBlob+"\tbiglink\n"+
			"160000 commit "+env.initialSHA+"\tsubmod\n",
		"mktree",
	)
	specialCommit := runTestGitWithStdin(t, env.repoDir, "", "commit-tree", rootTree, "-m", "special entries")

	// "." and "nested/." list directories instead of returning the first file entry.
	dotRoot, err := Resolve(Context{Cwd: env.repoDir}, "git://show/"+specialCommit+":.")
	if err != nil || !dotRoot.IsDirectory || !strings.Contains(dotRoot.Content, "nested/") {
		t.Fatalf("git://show/<rev>:. unexpected: res=%+v err=%v", dotRoot, err)
	}
	dotSub, err := Resolve(Context{Cwd: env.repoDir}, "git://show/"+specialCommit+":nested/.")
	if err != nil || !dotSub.IsDirectory || !strings.Contains(dotSub.Content, "a[1].txt") {
		t.Fatalf("git://show/<rev>:nested/. unexpected: res=%+v err=%v", dotSub, err)
	}

	// Traversal segments rejected.
	for _, badPath := range []string{"../README.md", "nested/../ascii-doc.bin"} {
		if _, err := Resolve(Context{Cwd: env.repoDir}, "git://show/"+specialCommit+":"+badPath); err == nil ||
			!strings.Contains(err.Error(), "Path not found at git revision") {
			t.Fatalf("expected traversal rejection for %q, got %v", badPath, err)
		}
	}

	// Non-tree blob SHA as revision fails cleanly with Git revision not found.
	if _, err := Resolve(Context{Cwd: env.repoDir}, "git://show/"+globBlob+":"); err == nil ||
		!strings.Contains(err.Error(), "Git revision not found: "+globBlob) {
		t.Fatalf("expected revision not found for blob SHA, got %v", err)
	}

	// Literal pathspecs: wildcard does not match, literal brackets do match.
	if _, err := Resolve(Context{Cwd: env.repoDir}, "git://show/"+specialCommit+":nested/*"); err == nil ||
		!strings.Contains(err.Error(), "Path not found at git revision") {
		t.Fatalf("expected wildcard path miss, got %v", err)
	}
	litRes, err := Resolve(Context{Cwd: env.repoDir}, "git://show/"+specialCommit+":nested/a[1].txt")
	if err != nil || litRes.Content != "literal glob content\n" {
		t.Fatalf("literal bracket filename failed: res=%+v err=%v", litRes, err)
	}

	// Submodule entry.
	subRes, err := Resolve(Context{Cwd: env.repoDir}, "git://show/"+specialCommit+":submod")
	if err != nil || subRes.Content != fmt.Sprintf("Submodule (gitlink) at submod (%s)", specialCommit) {
		t.Fatalf("submodule entry unexpected: res=%+v err=%v", subRes, err)
	}

	// Oversize symlink rejected with KB formatting.
	if _, err := Resolve(Context{Cwd: env.repoDir}, "git://show/"+specialCommit+":biglink"); err == nil ||
		!strings.Contains(err.Error(), "exceeding the 4.0KB limit.") {
		t.Fatalf("expected oversize symlink error, got %v", err)
	}

	// Oversize blob rejected with upstream byte formatting.
	origMaxBlob := gitShowMaxBlobBytes
	gitShowMaxBlobBytes = 10
	defer func() { gitShowMaxBlobBytes = origMaxBlob }()
	if _, err := Resolve(Context{Cwd: env.repoDir}, "git://show/"+specialCommit+":nested/a[1].txt"); err == nil ||
		!strings.Contains(err.Error(), "exceeding the 10B read limit.") {
		t.Fatalf("expected oversize blob error, got %v", err)
	}
	gitShowMaxBlobBytes = origMaxBlob

	// Pure-ASCII %PDF- blob still returned as Bytes (not text).
	pdfRes, err := Resolve(Context{Cwd: env.repoDir}, "git://show/"+specialCommit+":ascii-doc.bin")
	if err != nil || len(pdfRes.Bytes) == 0 || pdfRes.Content != "" {
		t.Fatalf("expected %%PDF- blob in Bytes, got res=%+v err=%v", pdfRes, err)
	}
}

func TestGitProtocolAuditLogGrepFixedStringsAndOperationAndTags(t *testing.T) {
	resetAll(t)
	RegisterExtension(nil)
	env := setupGitTestEnv(t)

	// Commit with regex metacharacters in subject; ?grep= must use --fixed-strings.
	_ = os.WriteFile(filepath.Join(env.repoDir, "regex.txt"), []byte("x\n"), 0o644)
	runTestGit(t, env.repoDir, "add", "regex.txt")
	runTestGit(t, env.repoDir, "commit", "-m", "Handle foo[bar literal")

	grepRes, err := Resolve(Context{Cwd: env.repoDir}, "git://log?grep=FOO%5Bbar")
	if err != nil || !strings.Contains(grepRes.Content, "Handle foo[bar literal") {
		t.Fatalf("fixed-strings grep failed: res=%+v err=%v", grepRes, err)
	}

	// Tag co-located list sorted version-descending (v0.15 before v0.2 before v0.1).
	tagRes, err := Resolve(Context{Cwd: env.repoDir}, "git://tag/v0.15")
	if err != nil {
		t.Fatalf("git://tag/v0.15 failed: %v", err)
	}
	idx15 := strings.Index(tagRes.Content, "`v0.15`")
	idx2 := strings.Index(tagRes.Content, "`v0.2`")
	idx1 := strings.Index(tagRes.Content, "`v0.1`")
	// Look inside the "Tags at Commit:" line specifically.
	var tagsLine string
	for _, line := range strings.Split(tagRes.Content, "\n") {
		if strings.HasPrefix(line, "- Tags at Commit:") {
			tagsLine = line
			break
		}
	}
	if idx15 < 0 || idx2 < 0 || idx1 < 0 ||
		strings.Index(tagsLine, "`v0.15`") > strings.Index(tagsLine, "`v0.2`") ||
		strings.Index(tagsLine, "`v0.2`") > strings.Index(tagsLine, "`v0.1`") {
		t.Fatalf("expected version-descending tags at commit, got line: %s", tagsLine)
	}

	// defaultBranch falls back to refs/remotes/upstream/HEAD when origin/HEAD is absent.
	runTestGit(t, env.repoDir, "symbolic-ref", "-d", "refs/remotes/origin/HEAD")
	runTestGit(t, env.repoDir, "update-ref", "refs/remotes/upstream/main", env.mainSecondSHA)
	runTestGit(t, env.repoDir, "symbolic-ref", "refs/remotes/upstream/HEAD", "refs/remotes/upstream/main")
	branchRes, err := Resolve(Context{Cwd: env.repoDir}, "git://branch/feat/unified-selector")
	if err != nil || !strings.Contains(branchRes.Content, "Compared to `main`:") {
		t.Fatalf("expected upstream/HEAD default branch fallback, got res=%+v err=%v", branchRes, err)
	}

	// ListGitTags falls back to `git tag --list` when commonDir/reftable exists.
	reftableMarker := filepath.Join(env.repoDir, ".git", "reftable")
	if err := os.MkdirAll(reftableMarker, 0o755); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(reftableMarker)
	rtTags := ListGitTags(context.Background(), filepath.Join(env.repoDir, ".git"), env.repoDir)
	if !slices.Contains(rtTags, "v0.15") || !slices.Contains(rtTags, "release/v1.0") {
		t.Fatalf("reftable ListGitTags fallback unexpected: %v", rtTags)
	}

	// operationKind distinguishes rebase-apply/applying ("am") and sequencer/todo ("revert").
	repo, err := openGitRepo(context.Background(), env.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	rebaseApplyDir := filepath.Join(repo.gitDir, "rebase-apply")
	_ = os.MkdirAll(rebaseApplyDir, 0o755)
	_ = os.WriteFile(filepath.Join(rebaseApplyDir, "applying"), []byte("1\n"), 0o644)
	if got := repo.operationKind(context.Background()); got != "am" {
		t.Fatalf("operationKind with rebase-apply/applying = %q, want am", got)
	}
	_ = os.RemoveAll(rebaseApplyDir)

	seqDir := filepath.Join(repo.gitDir, "sequencer")
	_ = os.MkdirAll(seqDir, 0o755)
	_ = os.WriteFile(filepath.Join(seqDir, "todo"), []byte("# comment\nrevert "+env.initialSHA+"\n"), 0o644)
	if got := repo.operationKind(context.Background()); got != "revert" {
		t.Fatalf("operationKind with sequencer/todo revert = %q, want revert", got)
	}
	_ = os.RemoveAll(seqDir)
}

func TestGitProtocolAuditShallowStatOnlyAndOutputCaps(t *testing.T) {
	resetAll(t)
	RegisterExtension(nil)
	env := setupGitTestEnv(t)

	// Shallow boundary commit: preserves Parents metadata and omits ## Patch on ?stat=1.
	shallowDir := filepath.Join(env.tempDir, "shallow-stat")
	runTestGit(t, env.tempDir, "clone", "--depth", "1", "--branch", "main", "file://"+env.repoDir, shallowDir)
	statRes, err := Resolve(Context{Cwd: shallowDir}, "git://commit/"+env.mainSecondSHA+"?stat=1")
	if err != nil {
		t.Fatalf("shallow ?stat=1 failed: %v", err)
	}
	if !strings.Contains(statRes.Content, "- Parents: `"+env.initialSHA[:7]+"`") {
		t.Fatalf("expected real parent preserved on shallow commit:\n%s", statRes.Content)
	}
	if !strings.Contains(statRes.Content, "[Stats unavailable: shallow clone boundary, parent commit not fetched.]") {
		t.Fatalf("expected stats unavailable notice:\n%s", statRes.Content)
	}
	if strings.Contains(statRes.Content, "## Patch") {
		t.Fatalf("expected no ## Patch section when ?stat=1 on shallow commit:\n%s", statRes.Content)
	}

	// Oversized patch exceeding gitMaxRenderedPatch with spill capability returns 64 MiB notice.
	origMaxPatch := gitMaxRenderedPatch
	gitMaxRenderedPatch = 64
	defer func() { gitMaxRenderedPatch = origMaxPatch }()

	ext := sdk.New("git-cap-test")
	var cappedRes *Resource
	var cappedErr error
	ext.OnEvent(sdk.EventAgentStart, func(c sdk.Context, _ map[string]any) (any, error) {
		cappedRes, cappedErr = Resolve(Context{SDK: c, Cwd: env.repoDir}, "git://commit/"+env.featureSHA)
		return nil, nil
	})
	host := startFakeHost(t, ext, fakeHostOpts{SessionID: "cap-test", Cwd: env.repoDir})
	host.fireEvent(sdk.EventAgentStart, map[string]any{})
	if cappedErr != nil {
		t.Fatalf("capped commit failed: %v", cappedErr)
	}
	if !strings.Contains(cappedRes.Content, "[Patch exceeds 64 MiB; stats only.]") ||
		!slices.Contains(cappedRes.Notes, "Patch omitted: larger than 64 MiB") {
		t.Fatalf("expected 64 MiB omission notice, got content=%q notes=%v", cappedRes.Content, cappedRes.Notes)
	}
	gitMaxRenderedPatch = origMaxPatch

	// Oversized numstat exceeding gitNumstatMaxBytes returns stats unavailable notice.
	origNumstatMax := gitNumstatMaxBytes
	gitNumstatMaxBytes = 4
	defer func() { gitNumstatMaxBytes = origNumstatMax }()
	numstatRes, err := Resolve(Context{Cwd: env.repoDir}, "git://commit/"+env.featureSHA+"?stat=1")
	if err != nil {
		t.Fatalf("capped numstat commit failed: %v", err)
	}
	if !strings.Contains(numstatRes.Content, gitStatsTooLargeMessage) {
		t.Fatalf("expected stats unavailable notice, got:\n%s", numstatRes.Content)
	}
}

func TestParseGitShowLsTreeRecordSizeValidation(t *testing.T) {
	rec := "100644 blob " + strings.Repeat("a", 40) + " 42\tREADME.md"
	entry, ok := parseGitShowLsTreeRecord(rec)
	if !ok || entry.size != 42 || entry.name != "README.md" {
		t.Fatalf("valid ls-tree record = (%+v, %v)", entry, ok)
	}
	for _, bad := range []string{
		"100644 blob " + strings.Repeat("a", 40) + " notanumber\tREADME.md",
		"100644 blob " + strings.Repeat("a", 40) + " -5\tREADME.md",
	} {
		if entry, ok := parseGitShowLsTreeRecord(bad); ok {
			t.Fatalf("expected malformed size %q to fail closed, got %+v", bad, entry)
		}
	}
}
