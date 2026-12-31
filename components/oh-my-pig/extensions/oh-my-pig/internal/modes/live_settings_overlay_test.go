package modes

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

func TestLiveSettingsOverlayRoundTripAllTabs(t *testing.T) {
	// Backing store simulating sdk.SettingsManager getters/setters.
	state := map[string]string{
		"theme":                         "titanium",
		"tui-mode":                      "regular",
		"show-hardware-cursor":          "true",
		"editor-padding":                "0",
		"output-padding":                "0",
		"autocomplete-max-visible":      "10",
		"clear-on-shrink":               "false",
		"terminal-progress":             "true",
		"mermaid-rendering":             "final",
		"fullscreen-exit-output":        "transcript",
		"fullscreen-scrollbar":          "auto",
		"fullscreen-copy-on-select":     "false",
		"fullscreen-wheel-scroll-lines": "auto",
		"show-images":                   "true",
		"image-width-cells":             "80",
		"auto-resize-images":            "true",
		"block-images":                  "false",
		"default-thinking-level":        "high",
		"hide-thinking":                 "false",
		"retry-enabled":                 "true",
		"steering-mode":                 "one-at-a-time",
		"follow-up-mode":                "one-at-a-time",
		"double-escape-action":          "tree",
		"tree-filter-mode":              "default",
		"quiet-startup":                 "header",
		"collapse-changelog":            "false",
		"default-project-trust":         "ask",
		"skill-commands":                "true",
		"autocompact":                   "true",
		"transport":                     "sse",
		"cache-warming-mode":            "off",
		"http-idle-timeout":             "60000",
		"enable-analytics":              "false",
	}

	tabs := buildLiveSettingsTabs(sdk.SettingsManager{})
	subState := map[string]string{
		"anthropic-extra-usage": "true",
		"cacheMisses":           "false",
		"cacheWarming":          "false",
		"compactionCosts":       "false",
		"reasoningDrops":        "false",
		"stub/test-model":       "(inherit)",
	}
	for ti := range tabs {
		for ri := range tabs[ti].rows {
			id := tabs[ti].rows[ri].id
			if tabs[ti].rows[ri].submenu != nil {
				switch id {
				case "warnings":
					tabs[ti].rows[ri].get = func() (string, error) { return "configure", nil }
					tabs[ti].rows[ri].submenu = func() *liveSettingsSubmenu {
						return &liveSettingsSubmenu{
							title: "Warnings", applyID: "warnings",
							rows: []liveSettingRow{{
								id: "anthropic-extra-usage", label: "Anthropic Extra Usage",
								values: []string{"true", "false"},
								get:    func() (string, error) { return subState["anthropic-extra-usage"], nil },
								set:    func(v string) error { subState["anthropic-extra-usage"] = v; return nil },
							}},
						}
					}
				case "notices":
					tabs[ti].rows[ri].get = func() (string, error) { return "configure", nil }
					tabs[ti].rows[ri].submenu = func() *liveSettingsSubmenu {
						var rows []liveSettingRow
						for _, k := range []string{"cacheMisses", "cacheWarming", "compactionCosts", "reasoningDrops"} {
							key := k
							rows = append(rows, liveSettingRow{
								id: key, label: key, values: []string{"true", "false"},
								get: func() (string, error) { return subState[key], nil },
								set: func(v string) error { subState[key] = v; return nil },
							})
						}
						return &liveSettingsSubmenu{title: "Notices", applyID: "notices", rows: rows}
					}
				case "model-thinking":
					tabs[ti].rows[ri].get = func() (string, error) { return "none", nil }
					tabs[ti].rows[ri].submenu = func() *liveSettingsSubmenu {
						return &liveSettingsSubmenu{
							title: "Per-Model Thinking Level", applyID: "model-thinking",
							rows: []liveSettingRow{{
								id: "stub/test-model", label: "stub/test-model",
								values: []string{"(inherit)", "off", "minimal", "low", "medium", "high", "xhigh"},
								get:    func() (string, error) { return subState["stub/test-model"], nil },
								set:    func(v string) error { subState["stub/test-model"] = v; return nil },
							}},
						}
					}
				}
				continue
			}
			if _, ok := state[id]; !ok && len(tabs[ti].rows[ri].values) > 0 {
				state[id] = tabs[ti].rows[ri].values[0]
			}
			tabs[ti].rows[ri].get = func() (string, error) { return state[id], nil }
			tabs[ti].rows[ri].set = func(v string) error { state[id] = v; return nil }
		}
	}

	applied := map[string]string{}
	ov := newLiveSettingsOverlay(sdk.UITheme{}, tabs)
	ov.heightFn = func() int { return 24 }
	ov.onApply = func(id, value string) error {
		applied[id] = value
		return nil
	}

	if rows := ov.Render(80); len(rows) != 24 {
		t.Fatalf("expected 24 rows at 80x24, got %d", len(rows))
	}

	totalRows := 0
	submenusTested := 0
	for ti, tab := range tabs {
		for ri, row := range tab.rows {
			totalRows++
			ov.tabIdx = ti
			ov.selected = ri
			if row.submenu != nil {
				submenusTested++
				if _, err := ov.HandleInput("\r"); err != nil {
					t.Fatalf("open submenu %s: %v", row.id, err)
				}
				if ov.activeSub == nil {
					t.Fatalf("submenu %s did not open", row.id)
				}
				for sri, sr := range ov.activeSub.rows {
					ov.activeSub.selected = sri
					before := subState[sr.id]
					if _, err := ov.HandleInput("\r"); err != nil {
						t.Fatalf("submenu %s row %s Enter: %v", row.id, sr.id, err)
					}
					if subState[sr.id] == before {
						t.Fatalf("submenu %s row %s did not change (stayed %q)", row.id, sr.id, before)
					}
					rendered := stripANSI(strings.Join(ov.Render(122), "\n"))
					if !strings.Contains(rendered, subState[sr.id]) {
						t.Fatalf("submenu %s row %s rendered view missing %q", row.id, sr.id, subState[sr.id])
					}
				}
				if applied[row.id] == "" {
					t.Fatalf("submenu %s did not invoke ApplySetting", row.id)
				}
				// Escape closes submenu, not the whole overlay.
				res, err := ov.HandleInput("\x1b")
				if err != nil || res.Done || ov.activeSub != nil {
					t.Fatalf("submenu %s Escape expected return to parent (done=%v activeSub=%v err=%v)", row.id, res.Done, ov.activeSub != nil, err)
				}
				continue
			}
			before := state[row.id]
			if _, err := ov.HandleInput("\r"); err != nil {
				t.Fatalf("tab=%s row=%s Enter failed: %v", tab.id, row.id, err)
			}
			after := state[row.id]
			if after == before {
				t.Fatalf("tab=%s row=%s did not change on Enter (stayed %q)", tab.id, row.id, before)
			}
			if applied[row.id] != after {
				t.Fatalf("tab=%s row=%s ApplySetting not called with %q (got %q)", tab.id, row.id, after, applied[row.id])
			}
			rendered := stripANSI(strings.Join(ov.Render(122), "\n"))
			if !strings.Contains(rendered, after) {
				t.Fatalf("tab=%s row=%s rendered view missing updated value %q", tab.id, row.id, after)
			}
		}
	}
	if len(tabs) != 10 {
		t.Fatalf("expected 10 settings tabs matching omp, got %d", len(tabs))
	}
	if totalRows < 100 {
		t.Fatalf("expected >= 100 mapped settings rows across 10 tabs, got %d", totalRows)
	}
	if submenusTested != 3 {
		t.Fatalf("expected 3 submenus tested, got %d", submenusTested)
	}
}

// TestLiveSettingsOverlayCoversAllPiGSelectorIDs enumerates every top-level
// setting ID defined in PiG's built-in SettingsSelectorComponent
// (internal/codingagent/settings_selector.go) and fails if any ID has no row
// in buildLiveSettingsTabs, preventing silent loss when PiG adds a setting.
func TestLiveSettingsOverlayCoversAllPiGSelectorIDs(t *testing.T) {
	// PiG's source tree: PIG_SOURCE_ROOT (CI sets it), else the checkout the SDK
	// module resolves into. A staged or published SDK carries no PiG source.
	pigRoot := os.Getenv("PIG_SOURCE_ROOT")
	if pigRoot == "" {
		out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/Pi-in-Go/PiG/extensions/sdk").Output()
		if err != nil {
			t.Fatalf("cannot resolve PiG SDK module dir: %v", err)
		}
		pigRoot = filepath.Clean(filepath.Join(strings.TrimSpace(string(out)), "..", ".."))
	}
	selectorPath := filepath.Join(pigRoot, "internal", "codingagent", "settings_selector.go")
	src, err := os.ReadFile(selectorPath)
	if errors.Is(err, os.ErrNotExist) {
		t.Skipf("PiG source not available (%s); set PIG_SOURCE_ROOT to run this check", selectorPath)
	}
	if err != nil {
		t.Fatalf("cannot read PiG settings_selector.go at %s: %v", selectorPath, err)
	}
	text := string(src)
	start := strings.Index(text, "func NewSettingsSelectorComponent(")
	if start < 0 {
		t.Fatalf("NewSettingsSelectorComponent not found in %s", selectorPath)
	}
	end := strings.Index(text[start:], "\nfunc (s *SettingsSelectorComponent)")
	if end < 0 {
		t.Fatalf("end of NewSettingsSelectorComponent not found in %s", selectorPath)
	}
	body := text[start : start+end]

	re := regexp.MustCompile(`(?:toggle|cycle)\("([a-z0-9-]+)"|ID:\s*"([a-z0-9-]+)"`)
	matches := re.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		t.Fatalf("extracted 0 setting IDs from %s", selectorPath)
	}

	have := map[string]bool{}
	for _, tab := range buildLiveSettingsTabs(sdk.SettingsManager{}) {
		for _, row := range tab.rows {
			have[row.id] = true
		}
	}

	// PiG selector rows with no SDK v0.9.6 SettingsManager getter/setter:
	// mask-secret-input is PiG-host-only (D80) and cannot be read or written by extensions.
	sdkOmitted := map[string]bool{"mask-secret-input": true}

	var missing []string
	for _, m := range matches {
		id := m[1]
		if id == "" {
			id = m[2]
		}
		if !have[id] && !sdkOmitted[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("liveSettingsOverlay is missing PiG built-in setting ID(s): %v", missing)
	}
}

func TestDynamicOverlayHeightAt80x24And100x30(t *testing.T) {
	hk := newHotkeysOverlay(sdk.UITheme{})
	hk.heightFn = func() int { return 24 }
	if n := len(hk.Render(80)); n != 24 {
		t.Fatalf("hotkeys at 80x24 = %d rows, want 24", n)
	}
	hk.heightFn = func() int { return 30 }
	if n := len(hk.Render(100)); n != 30 {
		t.Fatalf("hotkeys at 100x30 = %d rows, want 30", n)
	}
}
