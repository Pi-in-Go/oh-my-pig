package modes

import (
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestLiveSettingsOverlayRoundTripAllTabs(t *testing.T) {
	// Backing store simulating sdk.SettingsManager getters/setters.
	state := map[string]string{
		"theme":                     "titanium",
		"tui-mode":                  "regular",
		"show-hardware-cursor":      "true",
		"editor-padding":            "0",
		"output-padding":            "0",
		"autocomplete-max-visible":  "10",
		"clear-on-shrink":           "false",
		"terminal-progress":         "true",
		"mermaid-rendering":         "final",
		"fullscreen-exit-output":    "transcript",
		"fullscreen-scrollbar":      "auto",
		"fullscreen-copy-on-select": "false",
		"show-images":               "true",
		"image-width-cells":         "80",
		"auto-resize-images":        "true",
		"block-images":              "false",
		"default-thinking-level":    "high",
		"hide-thinking":             "false",
		"retry-enabled":             "true",
		"steering-mode":             "one-at-a-time",
		"follow-up-mode":            "one-at-a-time",
		"double-escape-action":      "tree",
		"tree-filter-mode":          "default",
		"quiet-startup":             "header",
		"collapse-changelog":        "false",
		"default-project-trust":     "ask",
		"skill-commands":            "true",
		"autocompact":               "true",
		"transport":                 "sse",
		"cache-warming-mode":        "off",
		"http-idle-timeout":         "60000",
		"enable-analytics":          "false",
	}

	// Build tabs from buildLiveSettingsTabs structure, rebinding get/set to state
	// to verify every row's cyclic transition, rendering, and height sizing.
	tabs := buildLiveSettingsTabs(sdk.SettingsManager{})
	for ti := range tabs {
		for ri := range tabs[ti].rows {
			id := tabs[ti].rows[ri].id
			tabs[ti].rows[ri].get = func() (string, error) { return state[id], nil }
			tabs[ti].rows[ri].set = func(v string) error { state[id] = v; return nil }
		}
	}

	ov := newLiveSettingsOverlay(sdk.UITheme{}, tabs)
	ov.heightFn = func() int { return 24 }

	// Verify 80x24 sizing produces exact 24 rows.
	if rows := ov.Render(80); len(rows) != 24 {
		t.Fatalf("expected 24 rows at 80x24, got %d", len(rows))
	}

	// Cycle every row across every tab via Enter and verify state mutates and renders back.
	totalRows := 0
	for ti, tab := range tabs {
		for ri, row := range tab.rows {
			totalRows++
			ov.tabIdx = ti
			ov.selected = ri
			before := state[row.id]
			if _, err := ov.HandleInput("\r"); err != nil {
				t.Fatalf("tab=%s row=%s Enter failed: %v", tab.id, row.id, err)
			}
			after := state[row.id]
			if after == before {
				t.Fatalf("tab=%s row=%s did not change on Enter (stayed %q)", tab.id, row.id, before)
			}
			rendered := stripANSI(strings.Join(ov.Render(122), "\n"))
			if !strings.Contains(rendered, after) {
				t.Fatalf("tab=%s row=%s rendered view missing updated value %q", tab.id, row.id, after)
			}
		}
	}
	if totalRows != 32 {
		t.Fatalf("expected 32 mapped settings rows, got %d", totalRows)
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
