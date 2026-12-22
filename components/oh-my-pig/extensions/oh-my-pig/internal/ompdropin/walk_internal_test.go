package ompdropin

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// upstream: discovery/helpers.ts getProjectWalkDirs (omp v19.8.8, #23128). With a
// home reached through a symlink and a cwd spelled by its real path, the walk
// compared spellings, never met home, counted home as a project directory and
// went on to the filesystem root.
func TestProjectSkillWalkStopsAtSymlinkedHome(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realHome := filepath.Join(root, "var", "home", "u")
	proj := filepath.Join(realHome, "work", "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "var", "home"), filepath.Join(root, "home")); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	linkHome := filepath.Join(root, "home", "u")

	want := []string{proj, filepath.Join(realHome, "work")}
	// Home spelled through the link, cwd by its real path.
	if got := projectSkillWalkDirs(proj, linkHome); !slices.Equal(got, want) {
		t.Errorf("symlinked home:\n got %v\nwant %v", got, want)
	}
	// The other way round: the directories keep the spelling of cwd.
	linkProj := filepath.Join(linkHome, "work", "proj")
	wantLink := []string{linkProj, filepath.Join(linkHome, "work")}
	if got := projectSkillWalkDirs(linkProj, realHome); !slices.Equal(got, wantLink) {
		t.Errorf("symlinked cwd:\n got %v\nwant %v", got, wantLink)
	}
	// Same spelling on both sides, as before.
	if got := projectSkillWalkDirs(proj, realHome); !slices.Equal(got, want) {
		t.Errorf("plain home:\n got %v\nwant %v", got, want)
	}
	// cwd is home: nothing is a project directory.
	if got := projectSkillWalkDirs(realHome, linkHome); len(got) != 0 {
		t.Errorf("cwd at home: got %v, want none", got)
	}
	// Inside a repository the walk stops at its root, and never lists home.
	if err := os.Mkdir(filepath.Join(realHome, "work", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := projectSkillWalkDirs(proj, linkHome); !slices.Equal(got, want) {
		t.Errorf("inside a repository:\n got %v\nwant %v", got, want)
	}
	// A repository rooted at home itself: home's own folders stay user-level.
	if err := os.Remove(filepath.Join(realHome, "work", ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(realHome, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := projectSkillWalkDirs(proj, linkHome); !slices.Equal(got, want) {
		t.Errorf("repository at home:\n got %v\nwant %v", got, want)
	}
}
