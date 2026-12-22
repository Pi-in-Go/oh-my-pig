package lsp

import (
	"context"
	"encoding/json"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

func writeFakeChecker(t *testing.T, file, output string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("#!/bin/sh\necho \""+output+"\"\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// omp #23729: `npx tsc` without a local `typescript` downloads the registry package `tsc`.
// upstream: packages/coding-agent/test/workspace-diagnostics.test.ts: "runs the TypeScript checker for %s"
func TestWorkspaceDiagnosticsResolvesTscWithoutPackageRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script checkers")
	}
	for _, tc := range []struct {
		name          string
		local, global bool
		want          string
	}{
		{"project-local tsc wins over PATH", true, true, "local tsc ran"},
		{"tsc on PATH without a local install", false, true, "global tsc ran"},
		{"no tsc anywhere", false, false, "TypeScript check skipped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			_ = os.WriteFile(filepath.Join(root, "tsconfig.json"), []byte("{}"), 0o644)
			_ = os.WriteFile(filepath.Join(root, "package.json"), []byte("{}"), 0o644)
			binDir := filepath.Join(root, "bin")
			// A package runner on PATH must never be used as the checker.
			writeFakeChecker(t, filepath.Join(binDir, "npx"), "npx ran")
			if tc.local {
				writeFakeChecker(t, filepath.Join(root, "node_modules", ".bin", "tsc"), "local tsc ran")
			}
			if tc.global {
				writeFakeChecker(t, filepath.Join(binDir, "tsc"), "global tsc ran")
			}
			t.Setenv("PATH", binDir)
			output, _, err := runWorkspaceDiagnostics(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(output, tc.want) || strings.Contains(output, "npx ran") {
				t.Fatalf("output = %q, want %q and no npx", output, tc.want)
			}
		})
	}
}

func countMethod(t *testing.T, client *Client, method string) int {
	t.Helper()
	raw, err := client.SendRequest(context.Background(), "test/state", map[string]any{}, 5*time.Second)
	if err != nil {
		t.Fatalf("test/state: %v", err)
	}
	var state struct {
		ReceivedMethods []string `json:"receivedMethods"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range state.ReceivedMethods {
		if m == method {
			n++
		}
	}
	return n
}

// omp #23572: a single-root server cancelling a query because another file
// changed is retried once; a command is never re-run.
// upstream: packages/coding-agent/test/tools/lsp-regressions.test.ts: "retries ContentModified on a single-root server whose state changed mid-request"
func TestSendRequestRetriesContentModifiedOnce(t *testing.T) {
	isolateEnv(t)
	dir := t.TempDir()
	cfg := fakeServerConfig(t, ".fake", fakeServerSpec{
		HoverText:           "ok",
		ContentModifiedOnce: []string{"textDocument/hover", "workspace/executeCommand", "textDocument/definition", "textDocument/definition"},
	})
	mgr := newClientManager()
	defer mgr.ShutdownAll()
	client, err := mgr.GetOrCreateClient(context.Background(), cfg, dir, 5*time.Second)
	if err != nil {
		t.Fatalf("GetOrCreateClient: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := client.SendRequest(ctx, "textDocument/hover", map[string]any{}, 0)
	if err != nil || !strings.Contains(string(raw), "ok") {
		t.Fatalf("hover = %s, %v", raw, err)
	}
	if n := countMethod(t, client, "textDocument/hover"); n != 2 {
		t.Fatalf("hover requests = %d, want 2", n)
	}
	// A command may have run before the server cancelled it.
	if _, err := client.SendRequest(ctx, "workspace/executeCommand", map[string]any{"command": "x"}, 0); err == nil || !strings.Contains(err.Error(), "-32801") {
		t.Fatalf("executeCommand err = %v, want -32801", err)
	}
	if n := countMethod(t, client, "workspace/executeCommand"); n != 1 {
		t.Fatalf("executeCommand requests = %d, want 1", n)
	}
	// One retry only: a second cancellation surfaces.
	if _, err := client.SendRequest(ctx, "textDocument/definition", map[string]any{}, 0); err == nil || !strings.Contains(err.Error(), "-32801") {
		t.Fatalf("definition err = %v, want -32801", err)
	}
	if n := countMethod(t, client, "textDocument/definition"); n != 2 {
		t.Fatalf("definition requests = %d, want 2", n)
	}
}

// omp #23553
// upstream: packages/coding-agent/test/tools/lsp-regressions.test.ts: "renames an unopened consumer edited outside OMP at its disk lines, not the server's stale index (#23553)"
func TestRenameOpensUnopenedTargetsBeforeApplying(t *testing.T) {
	isolateEnv(t)
	setTestHooks(t, true, "sess-rename-stale", nil)
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	definition := filepath.Join(dir, "api.fake")
	consumerPath := filepath.Join(dir, "consumer.fake")
	api := "def record_task():\n    return 1\n"
	consumer := "from api import record_task\nvalue = record_task()\n"
	_ = os.WriteFile(definition, []byte(api), 0o644)
	_ = os.WriteFile(consumerPath, []byte(consumer), 0o644)
	cfg := fakeServerConfig(t, ".fake", fakeServerSpec{
		Capabilities: map[string]any{"renameProvider": true},
		RenameSymbol: "record_task",
		RenameIndex:  map[string]string{fileToUri(definition): api, fileToUri(consumerPath): consumer},
	})
	writeLspJSON(t, dir, "fake-pyls", cfg)
	mgr := newClientManager()
	defer mgr.ShutdownAll()

	// Edited outside the agent after the server indexed it.
	comments := strings.Repeat("# 0123456789012345678901234567890123456789\n", 4)
	_ = os.WriteFile(consumerPath, []byte(comments+consumer), 0o644)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var zeroSDK sdk.Context
	res, err := executeLspTool(ctx, zeroSDK, mgr, dir, LspParams{Action: "rename", File: "api.fake", Line: new(1), Symbol: "record_task", NewName: "save_task"})
	if err != nil {
		t.Fatalf("rename: %v (%+v)", err, res)
	}
	if got, _ := os.ReadFile(consumerPath); string(got) != comments+"from api import save_task\nvalue = save_task()\n" {
		t.Fatalf("consumer after rename:\n%s", got)
	}
	if got, _ := os.ReadFile(definition); string(got) != "def save_task():\n    return 1\n" {
		t.Fatalf("definition after rename:\n%s", got)
	}
}

func namesOf(servers []NamedServer) string {
	names := make([]string, len(servers))
	for i, s := range servers {
		names[i] = s.Name
	}
	return strings.Join(names, ",")
}

func writeXyzServer(t *testing.T, dir, command string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLspJSON(t, dir, "xyz-ls", ServerConfig{Command: command, FileTypes: []string{".xyz"}, RootMarkers: []string{"xyz.project"}})
}

// upstream: packages/coding-agent/test/lsp/nested-root-config.test.ts: "finds a marker created in the cwd after the config loaded, for a relative path",
// "finds a marker above a cwd that is a project subdirectory"
func TestServersFoundForMarkersAddedLaterOrAboveCwd(t *testing.T) {
	isolateEnv(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeXyzServer(t, root, os.Args[0])
	_ = os.MkdirAll(filepath.Join(root, "scripts"), 0o755)
	cfg := LoadConfigWithTrust(root, true)
	loose := filepath.Join("scripts", "loose.xyz")
	if got := namesOf(GetServersForFile(cfg, loose)); got != "" {
		t.Fatalf("before marker: %q", got)
	}
	if msg := describeMissingServers(cfg, loose); !strings.Contains(msg, "xyz-ls: no xyz.project") {
		t.Fatalf("missing reason = %q", msg)
	}
	_ = os.WriteFile(filepath.Join(root, "xyz.project"), nil, 0o644)
	if got := namesOf(GetServersForFile(cfg, loose)); got != "xyz-ls" {
		t.Fatalf("after marker: %q", got)
	}

	cwd := filepath.Join(root, "scripts")
	writeXyzServer(t, cwd, os.Args[0])
	sub := LoadConfigWithTrust(cwd, true)
	if got := namesOf(GetServersForFile(sub, filepath.Join(cwd, "loose.xyz"))); got != "xyz-ls" {
		t.Fatalf("marker above cwd: %q", got)
	}
	// A file outside the cwd never joins the cwd's servers.
	other := LoadConfigWithTrust(cwd, true)
	if got := namesOf(GetServersForFile(other, filepath.Join(root, "elsewhere.xyz"))); got != "" {
		t.Fatalf("file outside cwd: %q", got)
	}
}

// Port-only: a marker above the cwd enables the server but that directory's
// bin directories are outside the trusted workspace and are not searched.
func TestMarkerAboveCwdDoesNotLendItsLocalBinaries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script binaries")
	}
	isolateEnv(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	const command = "omp-test-parent-only-ls"
	_ = os.WriteFile(filepath.Join(root, "xyz.project"), nil, 0o644)
	_ = os.WriteFile(filepath.Join(root, "package.json"), []byte("{}"), 0o644)
	writeFakeChecker(t, filepath.Join(root, "node_modules", ".bin", command), "parent")
	cwd := filepath.Join(root, "scripts")
	writeXyzServer(t, cwd, command)
	_ = os.WriteFile(filepath.Join(cwd, "package.json"), []byte("{}"), 0o644)
	file := filepath.Join(cwd, "loose.xyz")

	cfg := LoadConfigWithTrust(cwd, true)
	if got := GetServersForFile(cfg, file); len(got) != 0 {
		t.Fatalf("server resolved from a directory above the cwd: %+v", got)
	}
	if msg := describeMissingServers(cfg, file); !strings.Contains(msg, "not found on PATH") {
		t.Fatalf("missing reason = %q", msg)
	}
	// The cwd's own bin directory still serves it.
	writeFakeChecker(t, filepath.Join(cwd, "node_modules", ".bin", command), "cwd")
	cfg = LoadConfigWithTrust(cwd, true)
	got := GetServersForFile(cfg, file)
	if len(got) != 1 || got[0].Config.ResolvedCommand != filepath.Join(cwd, "node_modules", ".bin", command) {
		t.Fatalf("cwd-local server = %+v", got)
	}
}

// upstream: packages/coding-agent/test/lsp/source-policy.test.ts: "reloading the config finds a server installed on PATH since the last load"
func TestReloadedConfigFindsServerInstalledSinceLastLoad(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script binaries")
	}
	isolateEnv(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	const command = "omp-test-installed-later-ls"
	writeXyzServer(t, root, command)
	_ = os.WriteFile(filepath.Join(root, "xyz.project"), nil, 0o644)
	binDir := filepath.Join(root, "global-bin")
	_ = os.MkdirAll(binDir, 0o755)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, ok := LoadConfigWithTrust(root, true).Unresolved["xyz-ls"]; !ok {
		t.Fatal("server resolved before it was installed")
	}
	writeFakeChecker(t, filepath.Join(binDir, command), "x")
	if got := LoadConfigWithTrust(root, true).Servers["xyz-ls"].ResolvedCommand; got != filepath.Join(binDir, command) {
		t.Fatalf("resolved = %q", got)
	}
}

// omp #23558: a cancelled startup leaves no lock or failure behind.
// upstream: packages/coding-agent/test/daemon/lsp-module.test.ts (cancelled attach followed by a fresh acquisition)
func TestCancelledStartupDoesNotBlockTheNextOne(t *testing.T) {
	isolateEnv(t)
	dir := t.TempDir()
	cfg := fakeServerConfig(t, ".wedge", fakeServerSpec{Mode: "hang_init"})
	mgr := newClientManager()
	defer mgr.ShutdownAll()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	if _, err := mgr.GetOrCreateClient(ctx, cfg, dir, 0); err == nil {
		t.Fatal("expected the cancelled startup to fail")
	}
	// Same server key, now answering initialize.
	fakeServerConfig(t, ".wedge", fakeServerSpec{HoverText: "ok"})
	client, err := mgr.GetOrCreateClient(context.Background(), cfg, dir, 5*time.Second)
	if err != nil || client == nil {
		t.Fatalf("fresh startup after a cancelled one: %v", err)
	}
}

// linkedWorktreeLayout builds, without running git, a repository at
// <base>/repo, a linked worktree of it at <base>/wt, a copy borrowing its
// objects at <base>/copy, and an unrelated repository at <base>/other.
func linkedWorktreeLayout(t *testing.T) (repo, wt, borrowed, other string) {
	t.Helper()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	mk := func(parts ...string) string {
		dir := filepath.Join(parts...)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	repo, wt, borrowed, other = mk(base, "repo"), mk(base, "wt"), mk(base, "copy"), mk(base, "other")
	mk(repo, ".git", "objects")
	gitDir := mk(repo, ".git", "worktrees", "wt")
	_ = os.WriteFile(filepath.Join(gitDir, "commondir"), []byte("../..\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o644)
	mk(borrowed, ".git", "objects", "info")
	_ = os.WriteFile(filepath.Join(borrowed, ".git", "objects", "info", "alternates"), []byte("# borrowed\n"+filepath.Join(repo, ".git", "objects")+"\n"), 0o644)
	mk(other, ".git", "objects")
	for _, root := range []string{repo, wt, borrowed, other} {
		mk(root, "pkg", "app")
		_ = os.WriteFile(filepath.Join(root, "pkg", "app", "main.fake"), []byte("x\n"), 0o644)
		_ = os.WriteFile(filepath.Join(root, "top.fake"), []byte("x\n"), 0o644)
	}
	return repo, wt, borrowed, other
}

// upstream: packages/coding-agent/test/lsp/other-checkout-warnings.test.ts (servers rooted at other checkouts of the same repo)
func TestSiblingCheckoutRoot(t *testing.T) {
	repo, wt, borrowed, other := linkedWorktreeLayout(t)
	for _, tc := range []struct{ name, cwd, file, want string }{
		{"file in the session checkout", repo, filepath.Join(repo, "top.fake"), ""},
		{"linked worktree", repo, filepath.Join(wt, "pkg", "app", "main.fake"), wt},
		{"copy borrowing the object store", repo, filepath.Join(borrowed, "top.fake"), borrowed},
		{"unrelated repository", repo, filepath.Join(other, "top.fake"), ""},
		{"outside any checkout", repo, filepath.Join(filepath.Dir(repo), "loose.fake"), ""},
		{"subdirectory cwd mirrors into the worktree", filepath.Join(repo, "pkg"), filepath.Join(wt, "pkg", "app", "main.fake"), filepath.Join(wt, "pkg")},
		{"subdirectory cwd, file outside the mirror", filepath.Join(repo, "pkg"), filepath.Join(wt, "top.fake"), wt},
		{"same checkout outside a subdirectory cwd", filepath.Join(repo, "pkg"), filepath.Join(repo, "top.fake"), ""},
		{"worktree session, file in the main checkout", wt, filepath.Join(repo, "top.fake"), repo},
	} {
		if got := siblingCheckoutRoot(tc.cwd, tc.file); got != tc.want {
			t.Errorf("%s: root = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// Stricter than omp: a server is rooted at another checkout only when that
// checkout is explicitly trusted. Otherwise the cwd's server answers and the
// result says so. Fails without the gate in GetClientForFile.
func TestLspActionsRootAtAnotherCheckoutOnlyWhenItIsTrusted(t *testing.T) {
	isolateEnv(t)
	setTestHooks(t, true, "sess-worktree", nil)
	repo, wt, _, other := linkedWorktreeLayout(t)
	cfg := fakeServerConfig(t, ".fake", fakeServerSpec{HoverText: "ok", Capabilities: map[string]any{"hoverProvider": true}})
	writeLspJSON(t, repo, "fake-ls", cfg)
	mgr := newClientManager()
	defer mgr.ShutdownAll()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var zeroSDK sdk.Context
	roots := func() string {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		var out []string
		for _, c := range mgr.clients {
			out = append(out, c.cwd)
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}
	hover := func(file string) string {
		t.Helper()
		res, err := executeLspTool(ctx, zeroSDK, mgr, repo, LspParams{Action: "hover", File: file, Line: new(1), Symbol: "x"})
		if err != nil || !strings.Contains(res.Content, "ok") {
			t.Fatalf("hover %s: %v %q", file, err, res.Content)
		}
		return res.Content
	}
	wtFile := filepath.Join(wt, "pkg", "app", "main.fake")

	// Untrusted (the default): no server in the worktree, and the result says why.
	out := hover(wtFile)
	if got := roots(); got != repo {
		t.Fatalf("untrusted worktree: client roots = %q, want only %q", got, repo)
	}
	if !strings.Contains(out, "No language server was started there because that checkout is not trusted") || !strings.Contains(out, wt) {
		t.Fatalf("no trust note in %q", out)
	}
	// The session's own files and unrelated repositories carry no note.
	for _, file := range []string{filepath.Join(repo, "top.fake"), filepath.Join(other, "top.fake")} {
		if out := hover(file); strings.Contains(out, "not trusted") {
			t.Fatalf("%s: unexpected note %q", file, out)
		}
	}

	// Explicitly trusted: the worktree gets its own server and no note.
	hooksMu.Lock()
	CheckoutTrustProver = func(dir string) bool { return dir == wt }
	hooksMu.Unlock()
	t.Cleanup(func() { hooksMu.Lock(); CheckoutTrustProver = nil; hooksMu.Unlock() })
	out = hover(wtFile)
	if got := roots(); got != repo+","+wt {
		t.Fatalf("trusted worktree: client roots = %q", got)
	}
	if strings.Contains(out, "not trusted") {
		t.Fatalf("trusted worktree still noted: %q", out)
	}

	// A trusted worktree does not help a session whose own project is untrusted.
	setTestHooks(t, false, "sess-worktree-untrusted", nil)
	mgr2 := newClientManager()
	defer mgr2.ShutdownAll()
	if c, err := mgr2.GetClientForFile(ctx, "sess-worktree-untrusted", false, 0, cfg, repo, wtFile, 5*time.Second); err != nil || c.cwd != repo {
		t.Fatalf("untrusted session: client = %+v, %v", c, err)
	}
}

// A marker above the cwd must not make an untrusted project start a server it
// would not have started before. Fails without the gate in activateNestedServersLocked.
func TestMarkerAboveCwdIsIgnoredWithoutTrust(t *testing.T) {
	isolateEnv(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	_ = os.WriteFile(filepath.Join(root, "xyz.project"), nil, 0o644)
	cwd := filepath.Join(root, "scripts")
	_ = os.MkdirAll(filepath.Join(cwd, "sub"), 0o755)
	// A user-level server (the project file of an untrusted project is not read).
	nested := &nestedServers{cwd: cwd, servers: map[string]ServerConfig{"xyz-ls": {Command: os.Args[0], FileTypes: []string{".xyz"}, RootMarkers: []string{"xyz.project"}}}, order: []string{"xyz-ls"}}
	untrusted := &LspConfig{Servers: map[string]ServerConfig{}, Nested: nested, trusted: false}
	file := filepath.Join(cwd, "sub", "loose.xyz")
	if got := namesOf(GetServersForFile(untrusted, file)); got != "" {
		t.Fatalf("untrusted project started %q from a marker above the cwd", got)
	}
	if msg := describeMissingServers(untrusted, file); !strings.Contains(msg, "a marker above the workspace counts only when the project is trusted") {
		t.Fatalf("missing reason = %q", msg)
	}
	// A marker inside the workspace still counts without trust, as before.
	_ = os.WriteFile(filepath.Join(cwd, "sub", "xyz.project"), nil, 0o644)
	if got := namesOf(GetServersForFile(untrusted, file)); got != "xyz-ls" {
		t.Fatalf("marker inside the workspace: %q", got)
	}
}
