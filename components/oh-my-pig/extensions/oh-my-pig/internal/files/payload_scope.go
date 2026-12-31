package files

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// How far one `@@` or magic edit payload reaches: every file it opens is in
// the repository of the first. The payload mixes headers with file text in one
// string, so copied text can hold a header the parser reads as another file to
// edit. Keeping the rest beside the first stops it reaching the user's home or
// another project; edits across repositories take one call each.
// upstream: packages/coding-agent/src/edit/payload-scope.ts

var payloadURLTargetRE = regexp.MustCompile(`^([a-z][a-z0-9+.-]*://)([^/]*)(/?)`)

func realEditPath(file string) string {
	if resolved, err := filepath.EvalSymlinks(file); err == nil && resolved != "" {
		return resolved
	}
	parent := filepath.Dir(file)
	if parent == file {
		return file
	}
	return filepath.Join(realEditPath(parent), filepath.Base(file))
}

func namesGitDir(segment string) bool {
	name := strings.ToLower(segment)
	if runtime.GOOS != "windows" {
		return name == ".git"
	}
	return name == ".git" || strings.HasPrefix(name, "git~") || strings.HasPrefix(name, ".git.")
}

func gitDirOf(file string) string {
	segments := strings.Split(file, string(filepath.Separator))
	for i, seg := range segments {
		if namesGitDir(seg) {
			return strings.Join(segments[:i+1], string(filepath.Separator))
		}
	}
	return ""
}

// primaryRepoRootOf finds the repository root for dir by walking up to a `.git`
// entry, resolving a linked worktree's gitdir to the main repository.
func primaryRepoRootOf(dir string) string {
	cur := dir
	for {
		gitEntry := filepath.Join(cur, ".git")
		if info, err := os.Stat(gitEntry); err == nil {
			if info.IsDir() {
				return realEditPath(cur)
			}
			if data, err := os.ReadFile(gitEntry); err == nil {
				line := strings.TrimSpace(string(data))
				if strings.HasPrefix(line, "gitdir:") {
					gd := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
					if !filepath.IsAbs(gd) {
						gd = filepath.Join(cur, gd)
					}
					gd = filepath.Clean(gd)
					if idx := strings.Index(gd, string(filepath.Separator)+"worktrees"+string(filepath.Separator)); idx >= 0 {
						gd = gd[:idx]
					}
					if filepath.Base(gd) == ".git" {
						return realEditPath(filepath.Dir(gd))
					}
					return realEditPath(gd)
				}
			}
			return realEditPath(cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

// editPlaceOf reports where target lives: its repository (linked worktrees
// share one), a git directory of its own, or cwd / its own directory.
func editPlaceOf(target, cwd string) string {
	if m := payloadURLTargetRE.FindStringSubmatch(target); m != nil {
		if m[3] != "" {
			return m[1] + m[2]
		}
		return m[1]
	}
	written := filepath.Clean(resolveEditPath(cwd, target))
	file := realEditPath(written)
	if gd := gitDirOf(file); gd != "" {
		return gd
	}
	if gd := gitDirOf(written); gd != "" {
		return gd
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	if root := primaryRepoRootOf(dir); root != "" {
		return root
	}
	base := realEditPath(cwd)
	if strings.HasPrefix(file, base+string(filepath.Separator)) {
		return base
	}
	return filepath.Dir(file)
}

// requireOnePlace checks that all targets of one payload, in payload order,
// are in the same place as the first.
func requireOnePlace(targets []string, cwd, header, escape string) error {
	if len(targets) < 2 {
		return nil
	}
	place := editPlaceOf(targets[0], cwd)
	var outside []string
	for _, target := range targets {
		if editPlaceOf(target, cwd) != place {
			outside = append(outside, target)
		}
	}
	if len(outside) == 0 {
		return nil
	}
	names := make([]string, len(outside))
	for i, target := range outside {
		names[i] = "`" + target + "`"
	}
	isAre := "are"
	itThem := "them"
	if len(outside) == 1 {
		isAre = "is"
		itThem = "it"
	}
	return fmt.Errorf("Nothing was edited: %s %s outside the repository of `%s`, the first file of this call. If you meant to edit %s, use a separate edit call. If a %s is file text you are writing, not a file to edit, %s.",
		strings.Join(names, ", "), isAre, targets[0], itThem, header, escape)
}
