package modes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestCommandsParity_SamplingAndScheduleAndMarketplace(t *testing.T) {
	origAgentDir := AgentDirForContext
	tmpDir := t.TempDir()
	AgentDirForContext = func(sdk.Context) string { return tmpDir }
	t.Cleanup(func() { AgentDirForContext = origAgentDir })

	ext := sdk.New("oh-my-pig")
	m := newManager()
	registerWithManager(ext, m)
	h := startHost(t, ext, hostOptions{SessionID: "sess-parity-1"})
	defer h.stop()

	// /sampling show, set, invalid, reset
	_, _ = h.callCommand("sampling", "")
	if !strings.Contains(h.lastNotify(), "temperature: provider default") {
		t.Fatalf("/sampling default notice = %q", h.lastNotify())
	}
	_, _ = h.callCommand("sampling", "temperature 0.7")
	if h.lastNotify() != "temperature: 0.7" {
		t.Fatalf("/sampling temperature 0.7 = %q", h.lastNotify())
	}
	_, _ = h.callCommand("sampling", "temperature 5")
	if !strings.Contains(h.lastNotify(), "between 0 and 2") {
		t.Fatalf("/sampling temperature 5 = %q", h.lastNotify())
	}
	_, _ = h.callCommand("sampling", "temperature default")
	if h.lastNotify() != "temperature: provider default" {
		t.Fatalf("/sampling temperature default = %q", h.lastNotify())
	}

	// /schedule list, schedule, cancel all
	_, _ = h.callCommand("schedule", "list")
	if !strings.Contains(h.lastNotify(), "No scheduled prompts") {
		t.Fatalf("/schedule list empty = %q", h.lastNotify())
	}
	_, _ = h.callCommand("schedule", "10m check build")
	if !strings.Contains(h.lastNotify(), "Scheduled prompt #") {
		t.Fatalf("/schedule 10m = %q", h.lastNotify())
	}
	_, _ = h.callCommand("schedule", "cancel all")
	if !strings.Contains(h.lastNotify(), "Cancelled 1 scheduled prompt") {
		t.Fatalf("/schedule cancel all = %q", h.lastNotify())
	}

	// /marketplace add, list, remove
	_, _ = h.callCommand("marketplace", "add https://example.com/plugins.git")
	if !strings.Contains(h.lastNotify(), "Added marketplace source") {
		t.Fatalf("/marketplace add = %q", h.lastNotify())
	}
	_, _ = h.callCommand("marketplace", "list")
	if !strings.Contains(h.lastNotify(), "plugins") {
		t.Fatalf("/marketplace list = %q", h.lastNotify())
	}
	_, _ = h.callCommand("marketplace", "remove plugins")
	if !strings.Contains(h.lastNotify(), "Removed marketplace source") {
		t.Fatalf("/marketplace remove = %q", h.lastNotify())
	}

	// /plugins enable, list, reload-plugins
	_, _ = h.callCommand("plugins", "enable demo-plugin")
	if !strings.Contains(h.lastNotify(), "Enabled plugin") {
		t.Fatalf("/plugins enable = %q", h.lastNotify())
	}
	_, _ = h.callCommand("plugins", "list")
	if !strings.Contains(h.lastNotify(), "demo-plugin (enabled)") {
		t.Fatalf("/plugins list = %q", h.lastNotify())
	}
	// omp 19.8.x: /reload (alias /refresh) replaces /reload-plugins; the old name
	// still works.
	for _, name := range []string{"reload", "refresh", "reload-plugins"} {
		before := len(h.callsTo("refreshTools"))
		_, _ = h.callCommand(name, "")
		got := h.lastNotify()
		if !strings.Contains(got, "Reloaded skills, slash commands and tools.") || strings.Contains(got, "has no effect here") {
			t.Fatalf("/%s = %q", name, got)
		}
		if len(h.callsTo("refreshTools")) != before+1 {
			t.Fatalf("/%s did not refresh the host's tools", name)
		}
	}
	// `keep` and `tree` need host support this build lacks: accepted, and the
	// reply says they did nothing instead of claiming a held cache or reloaded
	// subagents.
	_, _ = h.callCommand("reload", "tree keep")
	if got := h.lastNotify(); !strings.Contains(got, "`keep` has no effect here") || !strings.Contains(got, "`tree` has no effect here") {
		t.Fatalf("/reload tree keep = %q", got)
	}
	before := len(h.callsTo("refreshTools"))
	_, _ = h.callCommand("reload", "everything")
	if got := h.lastNotify(); got != "Usage: /reload [tree] [keep]" || len(h.callsTo("refreshTools")) != before {
		t.Fatalf("/reload everything = %q", got)
	}

	// /extensions, /setup, /security, /local, /trace
	_, _ = h.callCommand("extensions", "")
	if len(h.callsTo("ui.custom")) == 0 && !strings.Contains(h.lastNotify(), "Extension Control Center") {
		t.Fatalf("/extensions did not open overlay or notify: %q", h.lastNotify())
	}
	_, _ = h.callCommand("setup", "")
	if !strings.Contains(h.lastNotify(), "provider") {
		t.Fatalf("/setup = %q", h.lastNotify())
	}
	_, _ = h.callCommand("security", "status")
	if !strings.Contains(h.lastNotify(), "No security scans") {
		t.Fatalf("/security status = %q", h.lastNotify())
	}
	_, _ = h.callCommand("local", "")
	if !strings.Contains(h.lastNotify(), "No session local:// files") {
		t.Fatalf("/local = %q", h.lastNotify())
	}
	_, _ = h.callCommand("trace", "")
	if !strings.Contains(h.lastNotify(), "Session trace") && !strings.Contains(h.lastNotify(), "No session file") {
		t.Fatalf("/trace = %q", h.lastNotify())
	}
}

func TestSearchSkillRegistryClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/search" || r.URL.Query().Get("q") != "git" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total":   1,
			"page":    1,
			"perPage": 20,
			"hits": []map[string]any{
				{"scope": "omp", "name": "git-review", "version": "1.2.0", "description": "Code review helper"},
			},
		})
	}))
	defer srv.Close()

	prev := skillRegistryBaseURL
	skillRegistryBaseURL = srv.URL
	defer func() { skillRegistryBaseURL = prev }()

	got, err := searchSkillRegistry(context.Background(), "git")
	if err != nil {
		t.Fatalf("searchSkillRegistry error: %v", err)
	}
	if !strings.Contains(got, "@omp/git-review 1.2.0") || !strings.Contains(got, "Code review helper") {
		t.Fatalf("searchSkillRegistry output = %q", got)
	}
}
