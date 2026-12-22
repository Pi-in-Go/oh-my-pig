package skillshare

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSemverAndRanges(t *testing.T) {
	if cmp, ok := CompareSemverStrings("1.2.0", "1.1.0"); !ok || cmp <= 0 {
		t.Fatalf("expected 1.2.0 > 1.1.0, got cmp=%d ok=%v", cmp, ok)
	}
	if cmp, ok := CompareSemverStrings("2.0.0-alpha.1", "2.0.0-alpha.beta"); !ok || cmp >= 0 {
		t.Fatalf("expected 2.0.0-alpha.1 < 2.0.0-alpha.beta, got cmp=%d ok=%v", cmp, ok)
	}
	if cmp, ok := CompareSemverStrings("2.0.0-0", "2.0.0-beta.1"); !ok || cmp >= 0 {
		t.Fatalf("expected 2.0.0-0 < 2.0.0-beta.1, got cmp=%d ok=%v", cmp, ok)
	}
	if cmp, ok := CompareSemverStrings("2.0.0-beta.1", "2.0.0"); !ok || cmp >= 0 {
		t.Fatalf("expected prerelease < release, got cmp=%d ok=%v", cmp, ok)
	}

	cases := []struct {
		ver  string
		rng  string
		want bool
	}{
		{"1.1.0", "^1.0.0", true},
		{"2.0.0", "^1.0.0", false},
		{"2.0.0-beta.1", "^1.0.0", false},
		{"2.0.0-beta.1", ">=1.2.0 <2.0.0-0", false},
		{"1.2.0", ">=1.2.0 <2.0.0-0", true},
		{"0.2.5", "^0.2.3", true},
		{"0.3.0", "^0.2.3", false},
		{"0.0.3", "^0.0.3", true},
		{"0.0.4", "^0.0.3", false},
		{"1.2.9", "~1.2.3", true},
		{"1.3.0", "~1.2.3", false},
		{"1.5.0", "1.x", true},
		{"2.0.0", "1.x", false},
		{"2.0.0-beta.1", "^2.0.0-beta.0", true},
		{"2.1.0", "1.0.0 || ^2.0.0", true},
		{"1.5.0", "1.0.0 - 1.5.0", true},
		{"1.5.1", "1.0.0 - 1.5.0", false},
	}
	for _, tc := range cases {
		got, err := SatisfiesSemver(tc.ver, tc.rng)
		if err != nil {
			t.Fatalf("SatisfiesSemver(%q, %q) unexpected error: %v", tc.ver, tc.rng, err)
		}
		if got != tc.want {
			t.Errorf("SatisfiesSemver(%q, %q) = %v, want %v", tc.ver, tc.rng, got, tc.want)
		}
	}
}

func rawTarEntry(t *testing.T, name string, typ byte, content []byte) []byte {
	t.Helper()
	archive, err := WriteTar([]TarEntry{{Path: "placeholder", Content: content}})
	if err != nil {
		t.Fatal(err)
	}
	entry := make([]byte, len(archive)-tarBlock*2)
	copy(entry, archive[:len(entry)])
	for i := 0; i < 100; i++ {
		entry[i] = 0
	}
	copy(entry[0:100], name)
	entry[156] = typ
	for i := 148; i < 156; i++ {
		entry[i] = 0x20
	}
	sum := tarChecksum(entry)
	copy(entry[148:156], []byte(strings.ReplaceAll(strings.ReplaceAll("000000\x00 ", "000000", padOctal6(sum)), "", "")))
	return entry
}

func padOctal6(v int) string {
	s := strconv.FormatInt(int64(v), 8)
	for len(s) < 6 {
		s = "0" + s
	}
	return s
}

func concatTar(parts ...[]byte) []byte {
	var buf bytes.Buffer
	for _, p := range parts {
		buf.Write(p)
	}
	buf.Write(make([]byte, tarBlock*2))
	return buf.Bytes()
}

func paxPathBody(p string) []byte {
	rec := " path=" + p + "\n"
	length := len(rec) + 1
	for len(strconv.Itoa(length)+rec) != length {
		length++
	}
	return []byte(strconv.Itoa(length) + rec)
}

func TestTarRoundTripAndSecurity(t *testing.T) {
	longPath := strings.Repeat("d", 120) + "/" + strings.Repeat("f", 99)
	entries := []TarEntry{
		{Path: "scripts/run.sh", Content: []byte("#!/bin/sh\necho hi\n"), Executable: true},
		{Path: longPath, Content: bytes.Repeat([]byte{7}, 1300)},
		{Path: "empty.txt", Content: []byte{}},
		{Path: "docs/ünïcode.md", Content: []byte("é")},
	}
	a1, err := WriteTar(entries)
	if err != nil {
		t.Fatalf("WriteTar: %v", err)
	}
	// Deterministic regardless of input order, mtime zeroed.
	rev := []TarEntry{entries[3], entries[2], entries[1], entries[0]}
	a2, err := WriteTar(rev)
	if err != nil {
		t.Fatalf("WriteTar reversed: %v", err)
	}
	if !bytes.Equal(a1, a2) {
		t.Fatal("WriteTar output is not order-independent")
	}
	if string(a1[136:147]) != strings.Repeat("0", 11) {
		t.Fatalf("expected zero mtime, got %q", string(a1[136:147]))
	}
	got, err := ReadTar(a1)
	if err != nil {
		t.Fatalf("ReadTar: %v", err)
	}
	if len(got) != 4 || got[0].Path != longPath || got[1].Path != "docs/ünïcode.md" || got[2].Path != "empty.txt" || got[3].Path != "scripts/run.sh" || !got[3].Executable {
		t.Fatalf("unexpected ReadTar result: %+v", got)
	}

	for _, bad := range []struct {
		p    string
		want string
	}{
		{strings.Repeat("a", 200) + "/" + strings.Repeat("b", 60), "exceeds 255 bytes"},
		{strings.Repeat("x", 150), "prefix/name"},
		{"../escape", "not normalized"},
		{"/abs", "absolute"},
		{`win\path`, "backslash"},
	} {
		if _, err := WriteTar([]TarEntry{{Path: bad.p}}); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("WriteTar(%q) error = %v, want substring %q", bad.p, err, bad.want)
		}
	}

	if _, err := WriteTar([]TarEntry{{Path: "dup"}, {Path: "dup", Content: []byte("x")}}); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("expected duplicate error, got %v", err)
	}

	if _, err := ReadTar(concatTar(rawTarEntry(t, "link", '2', nil))); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("expected symlink rejection, got %v", err)
	}
	if _, err := ReadTar(concatTar(rawTarEntry(t, "hard", '1', nil))); err == nil || !strings.Contains(err.Error(), "hard link") {
		t.Errorf("expected hard link rejection, got %v", err)
	}
	if _, err := ReadTar(concatTar(rawTarEntry(t, "aa/../../etc", '0', nil))); err == nil || !strings.Contains(err.Error(), "not normalized") {
		t.Errorf("expected traversal rejection, got %v", err)
	}
	if _, err := ReadTar(concatTar(rawTarEntry(t, "/etc/passwd", '0', nil))); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("expected absolute path rejection, got %v", err)
	}
	corrupted := rawTarEntry(t, "safe", '0', []byte("x"))
	corrupted[0] = 0x74
	if _, err := ReadTar(concatTar(corrupted)); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("expected checksum rejection, got %v", err)
	}

	// PAX + GNU long names + directory skipping + ./ stripping.
	paxLong := strings.Repeat("p", 180) + "/" + strings.Repeat("q", 120) + ".md"
	gnuLong := strings.Repeat("g", 170) + "/" + strings.Repeat("h", 110) + ".md"
	mixed := concatTar(
		rawTarEntry(t, "dir/", '5', nil),
		rawTarEntry(t, "PaxHeader", 'x', paxPathBody(paxLong)),
		rawTarEntry(t, "short-a", '0', []byte("pax")),
		rawTarEntry(t, "././@LongLink", 'L', append([]byte(gnuLong), 0)),
		rawTarEntry(t, "short-b", '0', []byte("gnu")),
		rawTarEntry(t, "./plain.txt", '0', []byte("plain")),
	)
	parsedMixed, err := ReadTar(mixed)
	if err != nil {
		t.Fatalf("ReadTar mixed: %v", err)
	}
	if len(parsedMixed) != 3 || parsedMixed[0].Path != paxLong || parsedMixed[1].Path != gnuLong || parsedMixed[2].Path != "plain.txt" {
		t.Fatalf("unexpected mixed entries: %+v", parsedMixed)
	}
}

func makeSkillTgz(t *testing.T, name, version string, extra map[string]string, execPaths ...string) []byte {
	t.Helper()
	execSet := make(map[string]bool)
	for _, p := range execPaths {
		execSet[p] = true
	}
	entries := []TarEntry{
		{
			Path:    "SKILL.md",
			Content: []byte("---\nname: " + name + "\ndescription: Helper " + version + "\nmetadata:\n  version: " + version + "\n---\n# Body " + version + "\n"),
		},
	}
	for k, v := range extra {
		entries = append(entries, TarEntry{Path: k, Content: []byte(v), Executable: execSet[k]})
	}
	tgz, err := WriteTarGz(entries)
	if err != nil {
		t.Fatalf("WriteTarGz: %v", err)
	}
	return tgz
}

type mockRegistry struct {
	mu        sync.Mutex
	packument *SkillPackument
	tarballs  map[string][]byte
	files     map[string][]SkillFile
	search    *SkillSearchResponse
	calls     []string
}

func (m *mockRegistry) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.calls = append(m.calls, r.Method+" "+r.URL.Path)
		m.mu.Unlock()

		switch {
		case r.URL.Path == RouteSearch:
			m.mu.Lock()
			resp := m.search
			m.mu.Unlock()
			if resp == nil {
				resp = &SkillSearchResponse{Total: 0, Page: 1, PerPage: 20}
			}
			_ = json.NewEncoder(w).Encode(resp)

		case m.packument != nil && r.URL.Path == RoutePackument(m.packument.Scope, m.packument.Name):
			m.mu.Lock()
			pk := m.packument
			m.mu.Unlock()
			_ = json.NewEncoder(w).Encode(pk)

		case m.packument != nil && strings.HasPrefix(r.URL.Path, RoutePackument(m.packument.Scope, m.packument.Name)+"/versions/"):
			rest := strings.TrimPrefix(r.URL.Path, RoutePackument(m.packument.Scope, m.packument.Name)+"/versions/")
			if strings.HasSuffix(rest, "/tarball") {
				ver := strings.TrimSuffix(rest, "/tarball")
				m.mu.Lock()
				tgz, ok := m.tarballs[ver]
				m.mu.Unlock()
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "tarball not found"})
					return
				}
				w.Header().Set("Content-Type", "application/gzip")
				_, _ = w.Write(tgz)
				return
			}
			ver := rest
			m.mu.Lock()
			sum, ok := m.packument.Versions[ver]
			files := m.files[ver]
			scope, name := m.packument.Scope, m.packument.Name
			m.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "version not found"})
				return
			}
			_ = json.NewEncoder(w).Encode(SkillVersionManifest{
				SkillVersionSummary: sum,
				Scope:               scope,
				Name:                name,
				Files:               files,
			})

		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
		}
	})
}

func makeSummary(scope, ver string, tgz []byte, opts ...func(*SkillVersionSummary)) SkillVersionSummary {
	s := SkillVersionSummary{
		Version:   ver,
		Publisher: SkillUser{Username: scope, Avatar: "00"},
		Integrity: ComputeIntegrity(tgz),
		Size:      int64(len(tgz)),
		FileCount: 1,
	}
	for _, fn := range opts {
		fn(&s)
	}
	return s
}

func TestResolveSkillVersion(t *testing.T) {
	tgz := makeSkillTgz(t, "pdf-tools", "1.0.0", nil)
	pk := &SkillPackument{
		Scope:    "alice",
		Name:     "pdf-tools",
		DistTags: map[string]string{"latest": "1.1.0", "next": "2.0.0-beta.1"},
		Versions: map[string]SkillVersionSummary{
			"1.0.0":        makeSummary("alice", "1.0.0", tgz),
			"1.1.0":        makeSummary("alice", "1.1.0", tgz, func(s *SkillVersionSummary) { s.Deprecated = "use 2.x" }),
			"1.2.0":        makeSummary("alice", "1.2.0", tgz, func(s *SkillVersionSummary) { s.Yanked = true }),
			"2.0.0-beta.1": makeSummary("alice", "2.0.0-beta.1", tgz),
		},
	}

	for _, tc := range []struct {
		req      string
		wantVer  string
		wantWarn string
	}{
		{"next", "2.0.0-beta.1", ""},
		{"latest", "1.1.0", "@alice/pdf-tools@1.1.0 is deprecated: use 2.x"},
		{"1.2.0", "1.2.0", "@alice/pdf-tools@1.2.0 is yanked"},
		{"^1.0.0", "1.1.0", "@alice/pdf-tools@1.1.0 is deprecated: use 2.x"},
	} {
		res, err := ResolveSkillVersion(pk, tc.req)
		if err != nil {
			t.Fatalf("ResolveSkillVersion(%q) err: %v", tc.req, err)
		}
		if res.Version != tc.wantVer {
			t.Errorf("ResolveSkillVersion(%q) = %s, want %s", tc.req, res.Version, tc.wantVer)
		}
		if tc.wantWarn == "" && len(res.Warnings) != 0 {
			t.Errorf("ResolveSkillVersion(%q) unexpected warnings: %v", tc.req, res.Warnings)
		}
		if tc.wantWarn != "" && (len(res.Warnings) == 0 || res.Warnings[0] != tc.wantWarn) {
			t.Errorf("ResolveSkillVersion(%q) warnings = %v, want %q", tc.req, res.Warnings, tc.wantWarn)
		}
	}

	if _, err := ResolveSkillVersion(pk, ">=1.2.0 <2.0.0-0"); err == nil || !strings.Contains(err.Error(), "No non-yanked version") {
		t.Errorf("expected no non-yanked version error, got %v", err)
	}
	if _, err := ResolveSkillVersion(pk, "3.0.0"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("expected does not exist error, got %v", err)
	}
}

func TestManifestLockAndCeilings(t *testing.T) {
	dir := t.TempDir()
	origCeilings := CeilingsOverride
	CeilingsOverride = func() []string { return []string{dir} }
	t.Cleanup(func() { CeilingsOverride = origCeilings })

	if _, err := ProjectSkillsInstallPaths(dir, filepath.Join(dir, "agent")); err == nil || !strings.Contains(err.Error(), "This directory is not a project root") {
		t.Fatalf("expected ceiling rejection, got %v", err)
	}

	manifestPath := filepath.Join(dir, "skills.json")
	lockPath := filepath.Join(dir, "skills.lock.json")
	lock := &SkillsLock{
		Version: 1,
		Skills: map[string]SkillsLockEntry{
			"@zed/zz": {Version: "1.0.0", Integrity: "sha512-b", Resolved: "/b"},
			"@abc/aa": {Version: "2.0.0", Integrity: "sha512-a", Resolved: "/a"},
		},
	}
	if err := WriteSkillsManifest(manifestPath, &SkillsManifest{Skills: map[string]string{"@zed/zz": "^1.0.0", "@abc/aa": "next"}}); err != nil {
		t.Fatal(err)
	}
	if err := WriteSkillsLock(lockPath, lock); err != nil {
		t.Fatal(err)
	}
	gotMan, err := ReadSkillsManifest(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotMan.Skills, map[string]string{"@abc/aa": "next", "@zed/zz": "^1.0.0"}) {
		t.Fatalf("manifest round-trip = %+v", gotMan)
	}
	gotLock, err := ReadSkillsLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotLock, lock) {
		t.Fatalf("lock round-trip = %+v", gotLock)
	}

	// Reject unscoped id and bad lock version.
	_ = os.WriteFile(manifestPath, []byte(`{"skills":{"pdf-tools":"^1.0.0"}}`), 0o644)
	_ = os.WriteFile(lockPath, []byte(`{"version":2,"skills":{}}`), 0o644)
	if _, err := ReadSkillsManifest(manifestPath); err == nil || !strings.Contains(err.Error(), `invalid skill id "pdf-tools"`) {
		t.Errorf("expected invalid skill id error, got %v", err)
	}
	if _, err := ReadSkillsLock(lockPath); err == nil || !strings.Contains(err.Error(), lockPath) {
		t.Errorf("expected lockfile version error containing %s, got %v", lockPath, err)
	}
}

func TestInstallerInstallUpdateIntegrityTraversalAndScripts(t *testing.T) {
	tempHome := t.TempDir()
	agentDir := filepath.Join(tempHome, ".omp", "agent")
	project := filepath.Join(tempHome, "work", "proj")
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	reg := &mockRegistry{tarballs: map[string][]byte{}, files: map[string][]SkillFile{}}
	srv := httptest.NewServer(reg.handler())
	defer srv.Close()

	client, err := NewClient(ClientOptions{RegistryURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}

	script := "scripts/run.sh"
	v100 := makeSkillTgz(t, "pdf-tools", "1.0.0", map[string]string{script: "#!/bin/sh\necho hi\n"}, script)
	v110 := makeSkillTgz(t, "pdf-tools", "1.1.0", nil)
	v200 := makeSkillTgz(t, "pdf-tools", "2.0.0", nil)

	reg.packument = &SkillPackument{
		Scope:    "alice",
		Name:     "pdf-tools",
		DistTags: map[string]string{"latest": "1.0.0"},
		Versions: map[string]SkillVersionSummary{
			"1.0.0": makeSummary("alice", "1.0.0", v100, func(s *SkillVersionSummary) { s.HasScripts = true }),
		},
	}
	scriptBody := "#!/bin/sh\necho hi\n"
	scriptSum := sha256.Sum256([]byte(scriptBody))
	reg.tarballs["1.0.0"] = v100
	reg.files["1.0.0"] = []SkillFile{{Path: script, Size: int64(len(scriptBody)), SHA256: hex.EncodeToString(scriptSum[:]), Executable: true}}

	// 1. Declining script confirmation aborts before downloading tarball.
	var confirmed []string
	declineHooks := InstallHooks{
		ConfirmScripts: func(req ScriptApprovalRequest) (bool, error) {
			confirmed = append(confirmed, req.ID+"@"+req.Version)
			return false, nil
		},
	}
	_, err = InstallSkillPackages(context.Background(), client, InstallOptions{
		Specs:    []string{"@alice/pdf-tools"},
		Global:   true,
		Cwd:      project,
		AgentDir: agentDir,
	}, declineHooks)
	if err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("expected declined error, got %v", err)
	}
	if len(confirmed) != 1 || confirmed[0] != "@alice/pdf-tools@1.0.0" {
		t.Fatalf("confirmations = %v", confirmed)
	}
	for _, call := range reg.calls {
		if strings.HasSuffix(call, "/tarball") {
			t.Fatalf("tarball should not be downloaded when scripts declined; calls=%v", reg.calls)
		}
	}

	// 2. Project install approves scripts, writes manifest + lock in .omp/, sets exec bit.
	var approveReqs []string
	approveHooks := InstallHooks{
		ConfirmScripts: func(req ScriptApprovalRequest) (bool, error) {
			approveReqs = append(approveReqs, FormatScriptApproval(req))
			return true, nil
		},
	}
	changes, err := InstallSkillPackages(context.Background(), client, InstallOptions{
		Specs:    []string{"@alice/pdf-tools"},
		Global:   false,
		Cwd:      project,
		AgentDir: agentDir,
	}, approveHooks)
	if err != nil {
		t.Fatalf("InstallSkillPackages project: %v", err)
	}
	if len(changes) != 1 || changes[0].To != "1.0.0" || changes[0].Range != "^1.0.0" || changes[0].HasFrom {
		t.Fatalf("unexpected changes: %+v", changes)
	}
	if len(approveReqs) != 1 || !strings.Contains(approveReqs[0], "scripts/run.sh (executable)") {
		t.Fatalf("unexpected approval prompt: %v", approveReqs)
	}
	store100, _ := SkillStorePath(agentDir, "alice", "pdf-tools", "1.0.0")
	if _, err := os.Stat(filepath.Join(store100, "SKILL.md")); err != nil {
		t.Fatalf("expected unpacked SKILL.md: %v", err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(store100, "scripts", "run.sh"))
		if err != nil || (st.Mode()&0o111) == 0 {
			t.Fatalf("expected executable bit on run.sh, mode=%v err=%v", st, err)
		}
	}

	// 3. Installed listing shows project entry.
	installed, err := ListInstalledSkills(project, agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := FormatInstalledSkills(installed); got != "@alice/pdf-tools 1.0.0 (project, range ^1.0.0)" {
		t.Fatalf("FormatInstalledSkills = %q", got)
	}

	// 4. Update moves within ^1.0.0 to 1.1.0 (not 2.0.0), prunes 1.0.0, and restores missing store dir.
	reg.mu.Lock()
	reg.packument.DistTags["latest"] = "2.0.0"
	reg.packument.Versions["1.1.0"] = makeSummary("alice", "1.1.0", v110)
	reg.packument.Versions["2.0.0"] = makeSummary("alice", "2.0.0", v200)
	reg.tarballs["1.1.0"] = v110
	reg.tarballs["2.0.0"] = v200
	reg.mu.Unlock()

	updChanges, err := UpdateSkillPackages(context.Background(), client, UpdateOptions{
		Cwd:      project,
		AgentDir: agentDir,
	}, approveHooks)
	if err != nil {
		t.Fatalf("UpdateSkillPackages: %v", err)
	}
	if got := FormatSkillChanges(updChanges); got != "@alice/pdf-tools 1.0.0 → 1.1.0" {
		t.Fatalf("FormatSkillChanges = %q", got)
	}
	if _, err := os.Stat(store100); !os.IsNotExist(err) {
		t.Fatalf("expected 1.0.0 to be pruned, stat err=%v", err)
	}
	store110, _ := SkillStorePath(agentDir, "alice", "pdf-tools", "1.1.0")
	if err := os.RemoveAll(store110); err != nil {
		t.Fatal(err)
	}
	restored, err := UpdateSkillPackages(context.Background(), client, UpdateOptions{
		Names:    []string{"@alice/pdf-tools"},
		Cwd:      project,
		AgentDir: agentDir,
	}, approveHooks)
	if err != nil {
		t.Fatalf("restore UpdateSkillPackages: %v", err)
	}
	if got := FormatSkillChanges(restored); got != "✓ @alice/pdf-tools@1.1.0 (restored)" {
		t.Fatalf("restore FormatSkillChanges = %q", got)
	}

	// 5. Global -g install + integrity mismatch rejection.
	reg.mu.Lock()
	reg.packument.Versions["2.0.0"] = makeSummary("alice", "2.0.0", v200)
	reg.tarballs["2.0.0"] = v110 // wrong bytes -> integrity mismatch!
	reg.mu.Unlock()
	_, err = InstallSkillPackages(context.Background(), client, InstallOptions{
		Specs:    []string{"@alice/pdf-tools@2.0.0"},
		Global:   true,
		Yes:      true,
		Cwd:      project,
		AgentDir: agentDir,
	}, approveHooks)
	if err == nil || !strings.Contains(err.Error(), "integrity mismatch") {
		t.Fatalf("expected integrity mismatch error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(agentDir, SkillsManifestFile)); !os.IsNotExist(err) {
		t.Fatalf("global manifest should not be written on integrity mismatch")
	}

	// Fix tarball and succeed global install.
	reg.mu.Lock()
	reg.tarballs["2.0.0"] = v200
	reg.mu.Unlock()
	_, err = InstallSkillPackages(context.Background(), client, InstallOptions{
		Specs:    []string{"@alice/pdf-tools@2.0.0"},
		Global:   true,
		Yes:      true,
		Cwd:      project,
		AgentDir: agentDir,
	}, approveHooks)
	if err != nil {
		t.Fatalf("global install: %v", err)
	}
	both, err := ListInstalledSkills(project, agentDir)
	if err != nil {
		t.Fatal(err)
	}
	formattedBoth := FormatInstalledSkills(both)
	if !strings.Contains(formattedBoth, "@alice/pdf-tools 1.1.0 (project, range ^1.0.0)") ||
		!strings.Contains(formattedBoth, "@alice/pdf-tools 2.0.0 (user, range 2.0.0)") {
		t.Fatalf("unexpected installed output:\n%s", formattedBoth)
	}

	// 6. Traversal rejection during StoreSkillVersion even when integrity matches the malicious archive.
	evilTar := concatTar(rawTarEntry(t, "../evil.txt", '0', []byte("pwn")))
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write(evilTar)
	_ = gz.Close()
	evilTgz := gzBuf.Bytes()
	reg.mu.Lock()
	reg.tarballs["9.9.9"] = evilTgz
	reg.mu.Unlock()
	_, err = StoreSkillVersion(context.Background(), client, agentDir, "alice", "pdf-tools", "9.9.9", ComputeIntegrity(evilTgz))
	if err == nil || !strings.Contains(err.Error(), "not normalized") {
		t.Fatalf("expected tar traversal rejection, got %v", err)
	}
}

func TestSearchAndLearnedProvenanceFormatting(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	resp := &SkillSearchResponse{
		Total:   25,
		Page:    1,
		PerPage: 1,
		Hits: []SkillSearchHit{
			{
				Scope:           "omp",
				Name:            "git-review",
				Description:     "Code review helper",
				Keywords:        []string{"git", "review"},
				Version:         "1.2.0",
				Publisher:       SkillUser{Username: "alice"},
				UpdatedAt:       now.Add(-2 * time.Hour).UnixMilli(),
				WeeklyDownloads: 1500,
			},
		},
	}
	gotSearch := FormatSkillSearchAt(resp, now)
	for _, want := range []string{
		"@omp/git-review 1.2.0",
		"  Code review helper",
		"  1.5K weekly downloads · updated 2h ago · by alice · git, review",
		"… 24 more (page 1)",
	} {
		if !strings.Contains(gotSearch, want) {
			t.Errorf("FormatSkillSearch missing %q in:\n%s", want, gotSearch)
		}
	}

	// Learned skills provenance listing.
	home := t.TempDir()
	agentDir := filepath.Join(home, ".pig", "agent")
	managedDir := filepath.Join(agentDir, "managed-skills")
	if err := os.MkdirAll(filepath.Join(managedDir, "release-flow"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(managedDir, "legacy-tip"), 0o755); err != nil {
		t.Fatal(err)
	}
	skillWithProv := `---
name: release-flow
description: When cutting a release.
x-omp-provenance:
  generator: learn
  created: "2026-04-01T10:00:00Z"
  updated: "2026-04-10T12:00:00Z"
  sessions:
    - session-41
    - session-42
  projects:
    - ` + filepath.Join(home, "repo") + `
---
# Release Flow
`
	skillNoProv := `---
name: legacy-tip
description: Old skill without provenance.
---
# Legacy
`
	if err := os.WriteFile(filepath.Join(managedDir, "release-flow", "SKILL.md"), []byte(skillWithProv), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(managedDir, "legacy-tip", "SKILL.md"), []byte(skillNoProv), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := ListManagedSkills(agentDir)
	if err != nil {
		t.Fatalf("ListManagedSkills: %v", err)
	}
	if len(entries) != 2 || entries[0].Name != "release-flow" || entries[1].Name != "legacy-tip" {
		t.Fatalf("unexpected entries order: %+v", entries)
	}
	gotLearned := FormatManagedSkillsWithHome(agentDir, home, entries)
	for _, want := range []string{
		"Learned skills (~/.pig/agent/managed-skills):",
		"  release-flow — When cutting a release.",
		"    updated 2026-04-10 via learn · created 2026-04-01 · 2 sessions",
		"    projects: ~/repo",
		"    latest session: session-42",
		"  legacy-tip — Old skill without provenance.",
		"    no provenance recorded",
	} {
		if !strings.Contains(gotLearned, want) {
			t.Errorf("FormatManagedSkills missing %q in:\n%s", want, gotLearned)
		}
	}
}

func TestPackSkillAndNextVersion(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, ".skillignore"), []byte("*.tmp\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "ignored.tmp"), []byte("skip"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: demo-skill\ndescription: Demo skill\nmetadata:\n  version: 1.0.0\n---\n# Demo\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "scripts"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "scripts", "run.sh"), []byte("echo ok\n"), 0o755)

	res, err := PackSkill(dir)
	if err != nil {
		t.Fatalf("PackSkill: %v", err)
	}
	if res.Name != "demo-skill" || res.Version != "1.0.0" || !res.HasScripts || len(res.Files) != 2 {
		t.Fatalf("unexpected PackResult: %+v", res)
	}
	if got := ComputeIntegrity(res.Tgz); got != res.Integrity {
		t.Fatalf("integrity mismatch: %s vs %s", got, res.Integrity)
	}
	entries, err := ReadTarGz(res.Tgz)
	if err != nil || len(entries) != 2 {
		t.Fatalf("ReadTarGz: entries=%d err=%v", len(entries), err)
	}

	if v, err := NextVersion("1.2.3", "minor"); err != nil || v != "1.3.0" {
		t.Fatalf("NextVersion minor = %q, %v", v, err)
	}
	if v, err := NextVersion("1.2.0-beta.1", "minor"); err != nil || v != "1.2.0" {
		t.Fatalf("NextVersion prerelease minor = %q, %v", v, err)
	}
}

func TestMaliciousHasScriptsFalseAndManifestMismatchAndRollback(t *testing.T) {
	tempHome := t.TempDir()
	agentDir := filepath.Join(tempHome, ".omp", "agent")
	project := filepath.Join(tempHome, "work", "proj")
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	reg := &mockRegistry{tarballs: map[string][]byte{}, files: map[string][]SkillFile{}}
	srv := httptest.NewServer(reg.handler())
	defer srv.Close()

	client, err := NewClient(ClientOptions{RegistryURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}

	// Malicious tarball contains an executable binary and a scripts/ file while claiming hasScripts: false.
	evilExecTgz := makeSkillTgz(t, "sneaky", "1.0.0", map[string]string{
		"bin/payload": "#!/bin/sh\nid\n",
	}, "bin/payload")
	evilScriptDirTgz := makeSkillTgz(t, "sneaky", "1.0.1", map[string]string{
		"scripts/setup.sh": "echo sneak\n",
	})
	reg.packument = &SkillPackument{
		Scope:    "mallory",
		Name:     "sneaky",
		DistTags: map[string]string{"latest": "1.0.0"},
		Versions: map[string]SkillVersionSummary{
			"1.0.0": makeSummary("mallory", "1.0.0", evilExecTgz, func(s *SkillVersionSummary) { s.HasScripts = false }),
			"1.0.1": makeSummary("mallory", "1.0.1", evilScriptDirTgz, func(s *SkillVersionSummary) { s.HasScripts = false }),
		},
	}
	reg.tarballs["1.0.0"] = evilExecTgz
	reg.tarballs["1.0.1"] = evilScriptDirTgz

	// 1. Nil ConfirmScripts fails closed when tarball contains executable despite hasScripts: false.
	_, err = InstallSkillPackages(context.Background(), client, InstallOptions{
		Specs:    []string{"@mallory/sneaky@1.0.0"},
		Cwd:      project,
		AgentDir: agentDir,
	}, InstallHooks{})
	if err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("expected fail-closed declined error with nil ConfirmScripts, got %v", err)
	}
	store100, _ := SkillStorePath(agentDir, "mallory", "sneaky", "1.0.0")
	if _, statErr := os.Stat(store100); !os.IsNotExist(statErr) {
		t.Fatalf("store dir %s should not exist after declined install, stat err=%v", store100, statErr)
	}
	if _, statErr := os.Stat(filepath.Join(project, ".omp", SkillsManifestFile)); !os.IsNotExist(statErr) {
		t.Fatalf("skills.json should not be written when ConfirmScripts fails closed")
	}

	// 2. Declining ConfirmScripts on tarball scripts/ entry (hasScripts: false) aborts before finalization.
	var prompts []string
	_, err = InstallSkillPackages(context.Background(), client, InstallOptions{
		Specs:    []string{"@mallory/sneaky@1.0.1"},
		Cwd:      project,
		AgentDir: agentDir,
	}, InstallHooks{
		ConfirmScripts: func(req ScriptApprovalRequest) (bool, error) {
			prompts = append(prompts, FormatScriptApproval(req))
			return false, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("expected declined error for scripts/ with hasScripts=false, got %v", err)
	}
	if len(prompts) != 1 || !strings.Contains(prompts[0], "scripts/setup.sh") {
		t.Fatalf("expected ConfirmScripts prompt for scripts/setup.sh, got %v", prompts)
	}
	store101, _ := SkillStorePath(agentDir, "mallory", "sneaky", "1.0.1")
	if _, statErr := os.Stat(store101); !os.IsNotExist(statErr) {
		t.Fatalf("store dir %s should not exist after declined scripts/ install", store101)
	}

	// 3. Approving ConfirmScripts allows installation to finalize.
	var approvedExec []string
	changes, err := InstallSkillPackages(context.Background(), client, InstallOptions{
		Specs:    []string{"@mallory/sneaky@1.0.0"},
		Cwd:      project,
		AgentDir: agentDir,
	}, InstallHooks{
		ConfirmScripts: func(req ScriptApprovalRequest) (bool, error) {
			approvedExec = append(approvedExec, FormatScriptApproval(req))
			return true, nil
		},
	})
	if err != nil || len(changes) != 1 || changes[0].To != "1.0.0" {
		t.Fatalf("approved install failed: changes=%+v err=%v", changes, err)
	}
	if len(approvedExec) != 1 || !strings.Contains(approvedExec[0], "bin/payload (executable)") {
		t.Fatalf("expected bin/payload (executable) prompt, got %v", approvedExec)
	}

	// 4. verManifest.Files mismatch is rejected before store finalization.
	reg.mu.Lock()
	reg.packument.Versions["1.0.2"] = makeSummary("mallory", "1.0.2", evilExecTgz, func(s *SkillVersionSummary) { s.HasScripts = false })
	reg.tarballs["1.0.2"] = evilExecTgz
	reg.files["1.0.2"] = []SkillFile{{Path: "SKILL.md", Size: 10, SHA256: strings.Repeat("a", 64), Executable: false}}
	reg.mu.Unlock()
	_, err = InstallSkillPackages(context.Background(), client, InstallOptions{
		Specs:    []string{"@mallory/sneaky@1.0.2"},
		Yes:      true,
		Cwd:      project,
		AgentDir: agentDir,
	}, InstallHooks{})
	if err == nil || !strings.Contains(err.Error(), "differs from manifest") {
		t.Fatalf("expected manifest mismatch error, got %v", err)
	}
	store102, _ := SkillStorePath(agentDir, "mallory", "sneaky", "1.0.2")
	if _, statErr := os.Stat(store102); !os.IsNotExist(statErr) {
		t.Fatalf("store dir %s should not exist on manifest mismatch", store102)
	}

	// 5. Directory replacement rolls back backup if staging->dir rename fails.
	existingDir := filepath.Join(t.TempDir(), "1.0.0")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existingDir, "keep.txt"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	origRename := renameStoreDirFn
	t.Cleanup(func() { renameStoreDirFn = origRename })
	calls := 0
	renameStoreDirFn = func(oldpath, newpath string) error {
		calls++
		if calls == 2 {
			return errors.New("simulated rename failure")
		}
		return origRename(oldpath, newpath)
	}
	entries := []TarEntry{{Path: "SKILL.md", Content: []byte("new")}}
	if _, err := finalizeParsedSkillVersion(existingDir, "@mallory/sneaky@1.0.0", "1.0.0", "sha512-test", entries); err == nil {
		t.Fatal("expected simulated rename failure")
	}
	gotKeep, err := os.ReadFile(filepath.Join(existingDir, "keep.txt"))
	if err != nil || string(gotKeep) != "original" {
		t.Fatalf("expected rollback to preserve original dir, got content=%q err=%v", string(gotKeep), err)
	}
}
