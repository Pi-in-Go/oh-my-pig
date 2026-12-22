package modes

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/skillshare"
)

func buildTestSkillTgz(t *testing.T, name, version string, extra map[string]string, execPaths ...string) []byte {
	t.Helper()
	execSet := make(map[string]bool)
	for _, p := range execPaths {
		execSet[p] = true
	}
	entries := []skillshare.TarEntry{
		{
			Path:    "SKILL.md",
			Content: []byte("---\nname: " + name + "\ndescription: Skill " + version + "\n---\n# " + name + " " + version + "\n"),
		},
	}
	for k, v := range extra {
		entries = append(entries, skillshare.TarEntry{Path: k, Content: []byte(v), Executable: execSet[k]})
	}
	tgz, err := skillshare.WriteTarGz(entries)
	if err != nil {
		t.Fatalf("WriteTarGz: %v", err)
	}
	return tgz
}

func buildRawTraversalTgz(t *testing.T, entryPath string) []byte {
	t.Helper()
	// Construct a minimal ustar header directly so we can emit a non-normalized traversal path.
	hdr := make([]byte, 512)
	copy(hdr[0:100], entryPath)
	copy(hdr[100:108], "0000644\x00")
	copy(hdr[108:116], "0000000\x00")
	copy(hdr[116:124], "0000000\x00")
	copy(hdr[124:136], "00000000003\x00")
	copy(hdr[136:148], "00000000000\x00")
	for i := 148; i < 156; i++ {
		hdr[i] = ' '
	}
	hdr[156] = '0'
	copy(hdr[257:263], "ustar\x00")
	copy(hdr[263:265], "00")
	sum := 0
	for _, b := range hdr {
		sum += int(b)
	}
	oct := []byte("000000")
	for i := 5; i >= 0; i-- {
		oct[i] = byte('0' + (sum & 7))
		sum >>= 3
	}
	copy(hdr[148:154], oct)
	hdr[154] = 0
	hdr[155] = ' '

	body := make([]byte, 512)
	copy(body, "pwn")
	var tarBuf bytes.Buffer
	tarBuf.Write(hdr)
	tarBuf.Write(body)
	tarBuf.Write(make([]byte, 1024))

	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write(tarBuf.Bytes())
	_ = gz.Close()
	return gzBuf.Bytes()
}

func TestSkillsSlashCommandsEndToEnd(t *testing.T) {
	tempHome := t.TempDir()
	agentDir := filepath.Join(tempHome, ".pig", "agent")
	cwd := filepath.Join(tempHome, "work", "proj")
	if err := os.MkdirAll(filepath.Join(cwd, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	origAgentDir := AgentDirForContext
	AgentDirForContext = func(sdk.Context) string { return agentDir }
	t.Cleanup(func() { AgentDirForContext = origAgentDir })

	v100 := buildTestSkillTgz(t, "pdf-tools", "1.0.0", map[string]string{"scripts/run.sh": "echo hi\n"}, "scripts/run.sh")
	v110 := buildTestSkillTgz(t, "pdf-tools", "1.1.0", nil)
	v200 := buildTestSkillTgz(t, "pdf-tools", "2.0.0", nil)
	badIntegrityTgz := buildTestSkillTgz(t, "bad-hash", "1.0.0", nil)
	travTgz := buildRawTraversalTgz(t, "../escape.txt")

	var mu sync.Mutex
	pdfPackument := skillshare.SkillPackument{
		Scope:    "alice",
		Name:     "pdf-tools",
		DistTags: map[string]string{"latest": "1.0.0"},
		Versions: map[string]skillshare.SkillVersionSummary{
			"1.0.0": {
				Version:    "1.0.0",
				Integrity:  skillshare.ComputeIntegrity(v100),
				HasScripts: true,
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case skillshare.RouteSearch:
			_ = json.NewEncoder(w).Encode(skillshare.SkillSearchResponse{
				Total:   1,
				Page:    1,
				PerPage: 20,
				Hits: []skillshare.SkillSearchHit{
					{
						Scope:           "omp",
						Name:            "git-review",
						Description:     "Code review helper",
						Keywords:        []string{"git"},
						Version:         "1.2.0",
						Publisher:       skillshare.SkillUser{Username: "alice"},
						UpdatedAt:       time.Now().Add(-time.Hour).UnixMilli(),
						WeeklyDownloads: 1200,
					},
				},
			})
		case skillshare.RoutePackument("alice", "pdf-tools"):
			_ = json.NewEncoder(w).Encode(pdfPackument)
		case skillshare.RouteVersion("alice", "pdf-tools", "1.0.0"):
			_ = json.NewEncoder(w).Encode(skillshare.SkillVersionManifest{
				SkillVersionSummary: pdfPackument.Versions["1.0.0"],
				Scope:               "alice",
				Name:                "pdf-tools",
				Files:               []skillshare.SkillFile{{Path: "scripts/run.sh", Executable: true}},
			})
		case skillshare.RouteTarball("alice", "pdf-tools", "1.0.0"):
			_, _ = w.Write(v100)
		case skillshare.RouteTarball("alice", "pdf-tools", "1.1.0"):
			_, _ = w.Write(v110)
		case skillshare.RouteTarball("alice", "pdf-tools", "2.0.0"):
			_, _ = w.Write(v200)
		case skillshare.RoutePackument("alice", "bad-hash"):
			_ = json.NewEncoder(w).Encode(skillshare.SkillPackument{
				Scope:    "alice",
				Name:     "bad-hash",
				DistTags: map[string]string{"latest": "1.0.0"},
				Versions: map[string]skillshare.SkillVersionSummary{
					"1.0.0": {Version: "1.0.0", Integrity: "sha512-wrong"},
				},
			})
		case skillshare.RouteTarball("alice", "bad-hash", "1.0.0"):
			_, _ = w.Write(badIntegrityTgz)
		case skillshare.RoutePackument("alice", "evil-trav"):
			_ = json.NewEncoder(w).Encode(skillshare.SkillPackument{
				Scope:    "alice",
				Name:     "evil-trav",
				DistTags: map[string]string{"latest": "1.0.0"},
				Versions: map[string]skillshare.SkillVersionSummary{
					"1.0.0": {Version: "1.0.0", Integrity: skillshare.ComputeIntegrity(travTgz)},
				},
			})
		case skillshare.RouteTarball("alice", "evil-trav", "1.0.0"):
			_, _ = w.Write(travTgz)
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
		}
	}))
	defer srv.Close()

	origSetting := Setting
	Setting = func(_ sdk.Context, key string) any {
		if key == "skills.registryUrl" {
			return srv.URL
		}
		return nil
	}
	t.Cleanup(func() { Setting = origSetting })

	ext := sdk.New("oh-my-pig")
	m := newManager()
	registerWithManager(ext, m)
	hasUI := true
	h := startHost(t, ext, hostOptions{SessionID: "sess-skills-e2e", Cwd: cwd, HasUI: &hasUI})
	defer h.stop()

	// Usage / unknown subcommand / unknown option
	_, _ = h.callCommand("skills", "")
	if got := h.lastNotify(); !strings.Contains(got, "/skills install") {
		t.Fatalf("/skills empty = %q", got)
	}
	_, _ = h.callCommand("skills", "bogus")
	if got := h.lastNotify(); !strings.Contains(got, "Unknown /skills subcommand: bogus") {
		t.Fatalf("/skills bogus = %q", got)
	}
	_, _ = h.callCommand("skills", "install --nope @alice/pdf-tools")
	if got := h.lastNotify(); !strings.Contains(got, "Unknown option: --nope") {
		t.Fatalf("/skills install --nope = %q", got)
	}
	_, _ = h.callCommand("skills", "update --nope")
	if got := h.lastNotify(); !strings.Contains(got, "Unknown option: --nope") {
		t.Fatalf("/skills update --nope = %q", got)
	}

	// Search
	_, _ = h.callCommand("skills", "search git")
	if got := h.lastNotify(); !strings.Contains(got, "@omp/git-review 1.2.0") || !strings.Contains(got, "1.2K weekly downloads") {
		t.Fatalf("/skills search = %q", got)
	}

	// Install into project (with script approval via ctx.Confirm)
	_, _ = h.callCommand("skills", "install @alice/pdf-tools")
	if got := h.lastNotify(); got != "+ @alice/pdf-tools@1.0.0" {
		t.Fatalf("/skills install project = %q", got)
	}
	confirms := h.callsTo("ui.confirm")
	if len(confirms) != 1 || confirms[0].Args["title"] != "Install skill with scripts?" {
		t.Fatalf("expected ui.confirm for scripts, got %+v", confirms)
	}
	if _, err := os.Stat(filepath.Join(cwd, ".omp", "skills.json")); err != nil {
		t.Fatalf("expected project skills.json: %v", err)
	}

	// Install -g (global)
	_, _ = h.callCommand("skills", "install @alice/pdf-tools@1.0.0 -g")
	if got := h.lastNotify(); got != "+ @alice/pdf-tools@1.0.0" {
		t.Fatalf("/skills install -g = %q", got)
	}
	if _, err := os.Stat(filepath.Join(agentDir, "skills.json")); err != nil {
		t.Fatalf("expected global skills.json: %v", err)
	}

	// Installed listing
	_, _ = h.callCommand("skills", "installed")
	gotInstalled := h.lastNotify()
	if !strings.Contains(gotInstalled, "@alice/pdf-tools 1.0.0 (project, range ^1.0.0)") ||
		!strings.Contains(gotInstalled, "@alice/pdf-tools 1.0.0 (user, range 1.0.0)") {
		t.Fatalf("/skills installed = %q", gotInstalled)
	}

	// Update within range (^1.0.0 moves to 1.1.0, not 2.0.0)
	mu.Lock()
	pdfPackument.DistTags["latest"] = "2.0.0"
	pdfPackument.Versions["1.1.0"] = skillshare.SkillVersionSummary{Version: "1.1.0", Integrity: skillshare.ComputeIntegrity(v110)}
	pdfPackument.Versions["2.0.0"] = skillshare.SkillVersionSummary{Version: "2.0.0", Integrity: skillshare.ComputeIntegrity(v200)}
	mu.Unlock()

	_, _ = h.callCommand("skills", "update")
	if got := h.lastNotify(); got != "@alice/pdf-tools 1.0.0 → 1.1.0" {
		t.Fatalf("/skills update = %q", got)
	}
	_, _ = h.callCommand("skills", "update")
	if got := h.lastNotify(); got != "Registry skills are already up to date." {
		t.Fatalf("/skills update noop = %q", got)
	}

	// Integrity mismatch rejection
	_, _ = h.callCommand("skills", "install @alice/bad-hash")
	if got := h.lastNotify(); !strings.Contains(got, "integrity mismatch") {
		t.Fatalf("/skills install bad-hash = %q", got)
	}

	// Traversal rejection
	_, _ = h.callCommand("skills", "install @alice/evil-trav")
	if got := h.lastNotify(); !strings.Contains(got, "not normalized") {
		t.Fatalf("/skills install evil-trav = %q", got)
	}

	// Learned provenance listing + forget
	managedSkillDir := filepath.Join(agentDir, "managed-skills", "release-flow")
	if err := os.MkdirAll(managedSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillContent := "---\nname: release-flow\ndescription: When cutting a release.\nx-omp-provenance:\n  generator: learn\n  created: 2026-04-01T00:00:00Z\n  updated: 2026-04-10T00:00:00Z\n  sessions:\n    - session-42\n  projects:\n    - " + cwd + "\n---\n# Release Flow\n"
	if err := os.WriteFile(filepath.Join(managedSkillDir, "SKILL.md"), []byte(skillContent), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = h.callCommand("skills", "learned")
	gotLearned := h.lastNotify()
	for _, want := range []string{
		"release-flow — When cutting a release.",
		"updated 2026-04-10 via learn · created 2026-04-01 · 1 session",
		"latest session: session-42",
	} {
		if !strings.Contains(gotLearned, want) {
			t.Fatalf("/skills learned missing %q in:\n%s", want, gotLearned)
		}
	}
	_, _ = h.callCommand("skills", "forget release-flow")
	if got := h.lastNotify(); got != `Forgot learned skill "release-flow".` {
		t.Fatalf("/skills forget = %q", got)
	}
	_, _ = h.callCommand("skills", "forget missing-skill")
	if got := h.lastNotify(); !strings.Contains(got, "does not exist") {
		t.Fatalf("/skills forget missing = %q", got)
	}
}
