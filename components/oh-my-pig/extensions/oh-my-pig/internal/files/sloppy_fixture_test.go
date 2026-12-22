package files

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/hashline"
)

// sloppyWorkspace mirrors the Rust test Workspace: a temp dir, a fresh store
// and a writer that counts requests.
// upstream: crates/edit/tests/common/mod.rs
type sloppyWorkspace struct {
	t      *testing.T
	dir    string
	store  *hashline.Store
	writes int
}

func newSloppyWorkspace(t *testing.T) *sloppyWorkspace {
	t.Helper()
	return &sloppyWorkspace{t: t, dir: t.TempDir(), store: hashline.NewStore()}
}

func (w *sloppyWorkspace) write(rel, content string) {
	w.t.Helper()
	path := filepath.Join(w.dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *sloppyWorkspace) read(rel string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(w.dir, rel))
	if err != nil {
		return "", false
	}
	return string(data), true
}

func (w *sloppyWorkspace) mustRead(rel string) string {
	w.t.Helper()
	text, ok := w.read(rel)
	if !ok {
		w.t.Fatalf("file %s missing", rel)
	}
	return text
}

// apply stages and writes like Session::apply: a stage error writes nothing.
func (w *sloppyWorkspace) apply(input string) (string, *hashline.EditError) {
	w.t.Helper()
	src := &hashline.DiskFileSource{WorkDir: w.dir, HomeDir: filepath.Join(w.dir, "home")}
	staged, err := stageSloppy(input, src, w.store)
	if err != nil {
		return "", err
	}
	for i := range staged {
		if staged[i].Op != hashline.EngineFileOpNoop {
			w.writes++
		}
	}
	var zero sdk.Context
	res, goErr := commitStagedEdits(zero, w.store, staged)
	if goErr != nil {
		w.t.Fatalf("commit: %v", goErr)
	}
	return res.Content, nil
}

func (w *sloppyWorkspace) mustApply(input string) string {
	w.t.Helper()
	text, err := w.apply(input)
	if err != nil {
		w.t.Fatalf("apply failed: %v\ninput:\n%s", err, input)
	}
	return text
}

func (w *sloppyWorkspace) mustFail(input string) *hashline.EditError {
	w.t.Helper()
	text, err := w.apply(input)
	if err == nil {
		w.t.Fatalf("apply succeeded, want error\ninput:\n%s\ntext:\n%s", input, text)
	}
	return err
}

func sloppyExpectMatches(actual, pattern string) bool {
	if rest, ok := strings.CutPrefix(pattern, "^"); ok {
		return regexp.MustCompile("^" + rest).MatchString(actual)
	}
	return strings.Contains(actual, pattern)
}

// TestSloppyApplyFixtures runs upstream's fixture file unmodified.
// upstream: crates/edit/tests/sloppy.rs (apply_fixtures), tests/fixtures/sloppy/apply.json
func TestSloppyApplyFixtures(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "sloppy", "apply.json"))
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Cases []struct {
			Name  string            `json:"name"`
			Files map[string]string `json:"files"`
			Args  struct {
				Input string `json:"input"`
			} `json:"args"`
			Expect struct {
				Files        map[string]string `json:"files"`
				Error        *string           `json:"error"`
				TextContains []string          `json:"textContains"`
				Writes       *int              `json:"writes"`
			} `json:"expect"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	if len(root.Cases) != 103 {
		t.Fatalf("fixture has %d cases, want 103", len(root.Cases))
	}
	for _, tc := range root.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			ws := newSloppyWorkspace(t)
			for rel, content := range tc.Files {
				ws.write(rel, content)
			}
			text, applyErr := ws.apply(tc.Args.Input)
			switch {
			case applyErr != nil && tc.Expect.Error != nil:
				if !sloppyExpectMatches(applyErr.Error(), *tc.Expect.Error) {
					t.Errorf("error mismatch\n  expected: %s\n  actual:   %s", *tc.Expect.Error, applyErr.Error())
				}
			case applyErr != nil:
				t.Errorf("unexpected error: %v", applyErr)
			case tc.Expect.Error != nil:
				t.Errorf("expected error %q but apply succeeded:\n%s", *tc.Expect.Error, text)
			}
			if applyErr == nil {
				for _, part := range tc.Expect.TextContains {
					if !sloppyExpectMatches(text, part) {
						t.Errorf("text missing %q\n  actual: %q", part, text)
					}
				}
			}
			for rel, expected := range tc.Expect.Files {
				actual, ok := ws.read(rel)
				if !ok {
					t.Errorf("file %s missing after apply", rel)
				} else if actual != expected {
					t.Errorf("file %s mismatch\n  expected: %q\n  actual:   %q", rel, expected, actual)
				}
			}
			if tc.Expect.Writes != nil && ws.writes != *tc.Expect.Writes {
				t.Errorf("expected %d writes, got %d", *tc.Expect.Writes, ws.writes)
			}
		})
	}
}
