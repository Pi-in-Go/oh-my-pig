package files

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/urls"
)

// upstream: packages/coding-agent/test/read-tool.test.ts ("ReadTool with rev")

const tinyPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg=="

func runRevTestGit(t *testing.T, dir string, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func setupReadRevRepo(t *testing.T) (tempDir, repoDir string) {
	t.Helper()
	tempDir = t.TempDir()
	repoDir = filepath.Join(tempDir, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runRevTestGit(t, repoDir, "", "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runRevTestGit(t, repoDir, "", "add", "README.md")
	runRevTestGit(t, repoDir, "", "commit", "-m", "initial")

	runRevTestGit(t, repoDir, "", "checkout", "-b", "feat/unified-selector")
	if err := os.MkdirAll(filepath.Join(repoDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "feature.ts"), []byte("export const feature = 1;\nexport const two = 2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "nested", "sub.txt"), []byte("from subdir\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pngBytes, err := base64.StdEncoding.DecodeString(tinyPNGBase64)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "nested", "tiny.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	runRevTestGit(t, repoDir, "", "add", ".")
	runRevTestGit(t, repoDir, "", "commit", "-m", "feature commit")
	runRevTestGit(t, repoDir, "", "checkout", "main")
	return tempDir, repoDir
}

func TestReadAtRevFilesSelectorsDirsAndImages(t *testing.T) {
	_, repoDir := setupReadRevRepo(t)
	store := hashline.NewStore()
	var zero sdk.Context

	// Text file + selector on another branch, no hashline tag and no EditStore entry.
	res, err := executeReadAtRevWithCtx(zero, store, repoDir, "feature.ts:1-1", "feat/unified-selector")
	if err != nil {
		t.Fatalf("read feature.ts:1-1 at rev failed: %v", err)
	}
	if !strings.Contains(res.Content, "export const feature = 1;") {
		t.Fatalf("missing content: %q", res.Content)
	}
	if regexp.MustCompile(`#[0-9A-Z]{4}`).MatchString(res.Content) {
		t.Fatalf("unexpected hashline tag in rev output: %q", res.Content)
	}
	d, _ := res.Details.(map[string]any)
	if d["rev"] != "feat/unified-selector" {
		t.Fatalf("details.rev = %#v, want feat/unified-selector", d["rev"])
	}
	if _, ok := store.Head(hashline.CanonicalPathKey(filepath.Join(repoDir, "feature.ts"))); ok {
		t.Fatalf("expected no EditStore entry recorded for rev read")
	}

	// Directory listing at rev
	rootRes, err := executeReadAtRevWithCtx(zero, store, repoDir, ".", "feat/unified-selector")
	if err != nil {
		t.Fatalf("read . at rev failed: %v", err)
	}
	if !strings.Contains(rootRes.Content, "nested/") || !strings.Contains(rootRes.Content, "feature.ts") {
		t.Fatalf("unexpected root listing:\n%s", rootRes.Content)
	}
	rootDetails, _ := rootRes.Details.(map[string]any)
	if rootDetails["isDirectory"] != true || rootDetails["rev"] != "feat/unified-selector" {
		t.Fatalf("unexpected root details: %#v", rootDetails)
	}

	// Binary PNG image at rev
	pngRes, err := executeReadAtRevWithCtx(zero, store, repoDir, "nested/tiny.png", "feat/unified-selector")
	if err != nil {
		t.Fatalf("read PNG at rev failed: %v", err)
	}
	if len(pngRes.Images) != 1 || pngRes.Images[0].MimeType != "image/png" {
		t.Fatalf("expected 1 image/png, got %+v", pngRes.Images)
	}
}

func TestReadAtRevSubdirCwdAndErrors(t *testing.T) {
	tempDir, repoDir := setupReadRevRepo(t)
	subCwd := filepath.Join(repoDir, "nested")
	if err := os.MkdirAll(subCwd, 0o755); err != nil {
		t.Fatal(err)
	}
	var zero sdk.Context

	subRes, err := executeReadAtRevWithCtx(zero, nil, subCwd, "sub.txt", "feat/unified-selector")
	if err != nil || !strings.Contains(subRes.Content, "from subdir") {
		t.Fatalf("sub.txt at rev failed: res=%+v err=%v", subRes, err)
	}

	if _, err := executeReadAtRevWithCtx(zero, nil, subCwd, "does-not-exist.ts", "feat/unified-selector"); err == nil ||
		!strings.Contains(err.Error(), "Path not found at git revision feat/unified-selector") {
		t.Fatalf("expected missing path error, got %v", err)
	}

	if _, err := executeReadAtRevWithCtx(zero, nil, subCwd, "../../outside.txt", "feat/unified-selector"); err == nil ||
		!strings.Contains(err.Error(), "Path escapes repository root") {
		t.Fatalf("expected escape error, got %v", err)
	}

	if _, err := executeReadAtRevWithCtx(zero, nil, repoDir, "README.md", "-flag"); err == nil ||
		!strings.Contains(err.Error(), "Invalid git revision `rev`: -flag") {
		t.Fatalf("expected flag rev error, got %v", err)
	}

	if _, err := executeReadAtRevWithCtx(zero, nil, repoDir, "README.md", "   "); err == nil ||
		!strings.Contains(err.Error(), "Git revision `rev` must be non-empty.") {
		t.Fatalf("expected empty rev error, got %v", err)
	}

	if _, err := executeReadAtRevWithCtx(zero, nil, repoDir, "README.md", "no-such-branch"); err == nil ||
		!strings.Contains(err.Error(), "Git revision not found: no-such-branch") {
		t.Fatalf("expected missing rev error, got %v", err)
	}

	nonGit := filepath.Join(tempDir, "plain")
	_ = os.MkdirAll(nonGit, 0o755)
	if _, err := executeReadAtRevWithCtx(zero, nil, nonGit, "README.md", "HEAD"); err == nil ||
		!strings.Contains(err.Error(), "`rev` requires a git repository") {
		t.Fatalf("expected non-git error, got %v", err)
	}

	if _, err := executeReadAtRevWithCtx(zero, nil, repoDir, "https://example.com/a.txt", "HEAD"); err == nil ||
		!strings.Contains(err.Error(), "Cannot combine `rev` with URL:") {
		t.Fatalf("expected URL+rev error, got %v", err)
	}

	if _, err := executeReadAtRevWithCtx(zero, nil, repoDir, "README.md:conflicts", "HEAD"); err == nil ||
		!strings.Contains(err.Error(), "Cannot use :conflicts selector with `rev`.") {
		t.Fatalf("expected :conflicts+rev error, got %v", err)
	}
}

func TestParseGitLsTreeLineSizeValidation(t *testing.T) {
	rec := "100644 blob " + strings.Repeat("a", 40) + " 128\tREADME.md"
	entry, ok := parseGitLsTreeLine(rec)
	if !ok || entry.size != 128 || entry.name != "README.md" {
		t.Fatalf("valid ls-tree line = (%+v, %v)", entry, ok)
	}
	for _, bad := range []string{
		"100644 blob " + strings.Repeat("a", 40) + " bogus\tREADME.md",
		"100644 blob " + strings.Repeat("a", 40) + " -1\tREADME.md",
	} {
		if entry, ok := parseGitLsTreeLine(bad); ok {
			t.Fatalf("expected malformed size %q to fail closed, got %+v", bad, entry)
		}
	}
}

func TestReadAtRevSpecialNamesAndSelectors(t *testing.T) {
	_, repoDir := setupReadRevRepo(t)
	var zero sdk.Context

	// Hash-named PNG at rev
	runRevTestGit(t, repoDir, "", "checkout", "feat/unified-selector")
	pngBytes, _ := base64.StdEncoding.DecodeString(tinyPNGBase64)
	if err := os.WriteFile(filepath.Join(repoDir, "nested", "x#1.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	runRevTestGit(t, repoDir, "", "add", "nested/x#1.png")
	runRevTestGit(t, repoDir, "", "commit", "-m", "add hash-named image")
	runRevTestGit(t, repoDir, "", "checkout", "main")

	hashImg, err := executeReadAtRevWithCtx(zero, nil, repoDir, "nested/x#1.png", "feat/unified-selector")
	if err != nil {
		t.Fatalf("read nested/x#1.png failed: %v", err)
	}
	if len(hashImg.Images) != 1 {
		t.Fatalf("expected image block, got %+v", hashImg)
	}
	d, _ := hashImg.Details.(map[string]any)
	if d["rev"] != "feat/unified-selector" {
		t.Fatalf("details.rev = %#v", d["rev"])
	}
	if _, hasResolved := d["resolvedPath"]; hasResolved {
		t.Fatalf("expected resolvedPath omitted on rev binary read, got %#v", d["resolvedPath"])
	}

	// Literal tree entry named like an archive member (`backup.zip:notes`)
	blob := runRevTestGit(t, repoDir, "member text\n", "hash-object", "-w", "--stdin")
	tree := runRevTestGit(t, repoDir, "100644 blob "+blob+"\tbackup.zip:notes\n", "mktree")
	commit := runRevTestGit(t, repoDir, "", "commit-tree", tree, "-m", "archive-like literal name")

	litRes, err := executeReadAtRevWithCtx(zero, nil, repoDir, "backup.zip:notes", commit)
	if err != nil || !strings.Contains(litRes.Content, "member text") {
		t.Fatalf("literal archive-like tree entry failed: res=%+v err=%v", litRes, err)
	}

	// Selector-shaped suffix at rev ALWAYS parses as selector even if literal `notes:1` exists
	notesBlob := runRevTestGit(t, repoDir, "first\nsecond\n", "hash-object", "-w", "--stdin")
	litColonBlob := runRevTestGit(t, repoDir, "literal entry\n", "hash-object", "-w", "--stdin")
	tree2 := runRevTestGit(t, repoDir,
		"100644 blob "+notesBlob+"\tnotes\n100644 blob "+litColonBlob+"\tnotes:1\n",
		"mktree",
	)
	commit2 := runRevTestGit(t, repoDir, "", "commit-tree", tree2, "-m", "selector-shaped literal name")

	selRes, err := executeReadAtRevWithCtx(zero, nil, repoDir, "notes:1", commit2)
	if err != nil {
		t.Fatalf("notes:1 at rev failed: %v", err)
	}
	if !strings.Contains(selRes.Content, "first") || strings.Contains(selRes.Content, "literal entry") {
		t.Fatalf("expected selector to win over literal notes:1, got %q", selRes.Content)
	}

	// Symlink entry at rev
	symBlob := runRevTestGit(t, repoDir, "README.md", "hash-object", "-w", "--stdin")
	tree3 := runRevTestGit(t, repoDir, "120000 blob "+symBlob+"\tlink.md\n", "mktree")
	commit3 := runRevTestGit(t, repoDir, "", "commit-tree", tree3, "-m", "symlink entry")
	symRes, err := executeReadAtRevWithCtx(zero, nil, repoDir, "link.md", commit3)
	if err != nil || !strings.Contains(symRes.Content, "Symlink at link.md ("+commit3+") -> README.md") {
		t.Fatalf("symlink at rev unexpected: res=%+v err=%v", symRes, err)
	}
}

func TestReadGitShowURL(t *testing.T) {
	urls.ResetForTests()
	urls.RegisterExtension(nil)
	defer urls.ResetForTests()

	_, repoDir := setupReadRevRepo(t)
	runRevTestGit(t, repoDir, "", "checkout", "feat/unified-selector")
	pngBytes, _ := base64.StdEncoding.DecodeString(tinyPNGBase64)
	if err := os.WriteFile(filepath.Join(repoDir, "nested", "x#1.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	runRevTestGit(t, repoDir, "", "add", "nested/x#1.png")
	runRevTestGit(t, repoDir, "", "commit", "-m", "add hash-named image")
	runRevTestGit(t, repoDir, "", "checkout", "main")

	var zero sdk.Context
	store := hashline.NewStore()
	lineRes, handled, err := tryReadInternalURL(zero, store, repoDir, "git://show/feat/unified-selector:feature.ts:1")
	if !handled || err != nil {
		t.Fatalf("read git://show line failed: handled=%v err=%v", handled, err)
	}
	if !strings.Contains(lineRes.Content, "export const feature = 1;") {
		t.Fatalf("expected feature.ts line 1, got %q", lineRes.Content)
	}
	if strings.Contains(lineRes.Content, "1#") {
		t.Fatalf("expected no hashline anchor on immutable git://show, got %q", lineRes.Content)
	}

	imgRes, handled, err := tryReadInternalURL(zero, store, repoDir, "git://show/feat/unified-selector:nested/x%231.png")
	if !handled || err != nil {
		t.Fatalf("read git://show image failed: handled=%v err=%v", handled, err)
	}
	if len(imgRes.Images) != 1 {
		t.Fatalf("expected image attachment from git://show, got %+v", imgRes)
	}
}

func TestReadGitShowPDFImageCapAndDirectorySelectors(t *testing.T) {
	urls.ResetForTests()
	urls.RegisterExtension(nil)
	defer urls.ResetForTests()

	_, repoDir := setupReadRevRepo(t)
	runRevTestGit(t, repoDir, "", "checkout", "feat/unified-selector")
	// Add a PDF file (ASCII header), a literal bracket filename, and mixed-case siblings.
	if err := os.WriteFile(filepath.Join(repoDir, "nested", "doc.pdf"), []byte("%PDF-1.4\n%%EOF\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "nested", "a[1].txt"), []byte("bracket\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "nested", "Zeta.txt"), []byte("z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "nested", "alpha.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runRevTestGit(t, repoDir, "", "add", "nested")
	runRevTestGit(t, repoDir, "", "commit", "-m", "add pdf, bracket file, mixed case")
	runRevTestGit(t, repoDir, "", "checkout", "main")

	var zero sdk.Context
	store := hashline.NewStore()

	// 1. PDF routes through markit (not dumped as raw %PDF- text) and strips resolvedPath.
	pdfRes, handled, err := tryReadInternalURL(zero, store, repoDir, "git://show/feat/unified-selector:nested/doc.pdf")
	if !handled || err != nil {
		t.Fatalf("git://show pdf failed: handled=%v err=%v", handled, err)
	}
	if strings.Contains(pdfRes.Content, "%PDF-1.4") {
		t.Fatalf("expected PDF to route through document reader, got raw PDF text: %q", pdfRes.Content)
	}
	pdfDetails, _ := pdfRes.Details.(map[string]any)
	if _, hasResolved := pdfDetails["resolvedPath"]; hasResolved {
		t.Fatalf("expected resolvedPath stripped on git://show PDF, got %#v", pdfDetails["resolvedPath"])
	}

	// 2. Oversized image rejected by MaxImageBytes cap in tryReadInternalURL.
	origMaxImg := readMaxImageBytes
	readMaxImageBytes = 10
	defer func() { readMaxImageBytes = origMaxImg }()
	if _, handled, err := tryReadInternalURL(zero, store, repoDir, "git://show/feat/unified-selector:nested/tiny.png"); !handled || err == nil ||
		!strings.Contains(err.Error(), "Image file too large:") {
		t.Fatalf("expected image size cap error, got handled=%v err=%v", handled, err)
	}
	readMaxImageBytes = origMaxImg

	// 3. Multi-range selector on git://show directory listing rejected.
	if _, handled, err := tryReadInternalURL(zero, store, repoDir, "git://show/feat/unified-selector::1-1,3-3"); !handled || err == nil ||
		!strings.Contains(err.Error(), "Multi-range line selectors are not supported for directory listings.") {
		t.Fatalf("expected multi-range dir rejection, got handled=%v err=%v", handled, err)
	}

	// 4. Out-of-range selector on git://show directory listing uses "directory" label.
	oorRes, handled, err := tryReadInternalURL(zero, store, repoDir, "git://show/feat/unified-selector::999")
	if !handled || err != nil || !strings.Contains(oorRes.Content, "beyond end of directory") {
		t.Fatalf("expected 'beyond end of directory', got handled=%v err=%v content=%q", handled, err, oorRes.Content)
	}

	// 5. read with rev handles literal bracket filename and locale-sorted directory listing.
	litRes, err := executeReadAtRevWithCtx(zero, store, repoDir, "nested/a[1].txt", "feat/unified-selector")
	if err != nil || !strings.Contains(litRes.Content, "bracket") {
		t.Fatalf("read with rev on literal bracket file failed: res=%+v err=%v", litRes, err)
	}
	dirRes, err := executeReadAtRevWithCtx(zero, store, repoDir, "nested", "feat/unified-selector")
	if err != nil {
		t.Fatalf("read dir at rev failed: %v", err)
	}
	alphaIdx := strings.Index(dirRes.Content, "alpha.txt")
	zetaIdx := strings.Index(dirRes.Content, "Zeta.txt")
	if alphaIdx < 0 || zetaIdx < 0 || alphaIdx > zetaIdx {
		t.Fatalf("expected locale-sorted directory listing (alpha.txt before Zeta.txt), got:\n%s", dirRes.Content)
	}
}
