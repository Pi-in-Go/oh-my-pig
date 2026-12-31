package settings

import (
	"os"
	"path/filepath"
	"testing"
)

// omp retired these settings (v19.8.8 and v19.9.0's media.enabled replacing
// generate_image.enabled/speechgen.enabled). A config written for an older
// version that still sets them must load: no error, and the settings next to
// them still apply.
func TestConfigWithRetiredSettingsStillLoads(t *testing.T) {
	retired := []string{
		"async.enabled", "bash.autoBackground.enabled", "bash.autoBackground.thresholdMs",
		"bash.reapBackground", "display.showTokenUsage", "display.showTurnTime",
		"encourageEdits", "eval.autoBackground.enabled", "eval.autoBackground.thresholdMs",
		"out.enabled", "provider.appendOnlyContext",
		"generate_image.enabled", "speechgen.enabled",
	}
	for _, id := range retired {
		if _, ok := Lookup(id); ok {
			t.Errorf("%s is retired in omp v19.8.8/v19.9.0 but still in the schema", id)
		}
	}
	dir := t.TempDir()
	config := `async:
  enabled: false
bash:
  autoBackground:
    enabled: false
    thresholdMs: 5
  reapBackground: true
  gitGuard: false
display:
  showTokenUsage: true
  showTurnTime: true
encourageEdits: true
eval:
  autoBackground:
    enabled: false
    thresholdMs: 5
  py: false
out:
  enabled: true
provider:
  appendOnlyContext: true
generate_image:
  enabled: true
speechgen:
  enabled: true
edit:
  mode: replace
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(StoreOptions{AgentDir: dir})
	if err != nil {
		t.Fatalf("a config with retired settings failed to load: %v", err)
	}
	if err := store.LoadError(); err != nil {
		t.Fatalf("load error: %v", err)
	}
	for id, want := range map[string]any{"bash.gitGuard": false, "eval.py": false, "edit.mode": "replace"} {
		if got, _ := store.Get(id); got != want {
			t.Errorf("%s = %v, want %v: a retired neighbour broke the file", id, got, want)
		}
	}
	for _, id := range retired {
		if got, ok := store.Get(id); ok {
			t.Errorf("retired %s still reads as %v", id, got)
		}
	}
}

func TestV1988Defaults(t *testing.T) {
	store, err := NewStore(StoreOptions{InMemory: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := store.Get("edit.mode"); got != "sloppy" {
		t.Errorf("edit.mode default = %v, want sloppy", got)
	}
}
