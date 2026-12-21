package ohmypig

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/MichaelKinsy/PiG/extensions/sdk/clihook"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ompdropin"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ompsession"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/relay"
)

// The Binary resumes omp's sessions as its own. PiG chooses the session to resume (--resume's picker,
// --continue, --session, --fork) before any extension runs, from the files of its session directory, so the
// translations have to be there first: PiG's CLI hook runs before PiG parses its command line, and a command
// line that resumes brings the translations of the project's omp sessions up to date. A command line that
// starts a new session reads nothing.
func init() {
	clihook.Register(func(h clihook.Env) clihook.Result {
		if len(h.Args) > 0 && h.Args[0] == relay.CLICommand {
			return clihook.Result{
				Handled: true,
				Exit:    runBrowserRelayCLI(h),
			}
		}
		cwd, err := os.Getwd()
		home, homeErr := os.UserHomeDir()
		if err != nil || homeErr != nil {
			return clihook.Result{Args: h.Args}
		}
		for _, a := range h.Args {
			if a == "--" {
				break
			}
			if a == "--no-skills" || a == "-ns" {
				ompdropin.NoSkillsFlag = true
				break
			}
		}
		args, nextCwd, chdirErr := applyStartupCwd(h.Args, home, cwd, h.Chdir)
		if chdirErr != nil {
			_, _ = fmt.Fprintf(h.Stderr, "Error: %v\n", chdirErr)
			return clihook.Result{Handled: true, Exit: 1}
		}
		return clihook.Result{Args: importOmpSessions(args, home, nextCwd, h.Getenv, h.Stderr)}
	})
}

// applyStartupCwd ports upstream packages/coding-agent/src/cli/startup-cwd.ts:4-49.
// Handles `--cwd <dir>` / `--cwd=<dir>` and `--allow-home` (stripping both flags so
// PiG's CLI parser does not reject them). When launched directly in $HOME without
// `--allow-home` or `--cwd`, silently switches cwd via chdir to the first existing
// directory among ~/tmp, /tmp, /var/tmp, or os.TempDir().
func applyStartupCwd(args []string, home, cwd string, chdir func(string) error) ([]string, string, error) {
	var (
		allowHome bool
		explicit  string
		filtered  = make([]string, 0, len(args))
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			filtered = append(filtered, args[i:]...)
			i = len(args)
		case a == "--allow-home":
			allowHome = true
		case a == "--cwd" && i+1 < len(args):
			explicit = args[i+1]
			i++
		case strings.HasPrefix(a, "--cwd="):
			explicit = strings.TrimPrefix(a, "--cwd=")
		default:
			filtered = append(filtered, a)
		}
	}

	if chdir == nil {
		return filtered, cwd, nil
	}

	if explicit != "" {
		target := explicit
		if target == "~" && home != "" {
			target = home
		} else if strings.HasPrefix(target, "~/") && home != "" {
			target = filepath.Join(home, target[2:])
		}
		if err := chdir(target); err != nil {
			return filtered, cwd, fmt.Errorf("Cannot change working directory to %s: %w", explicit, err)
		}
		if next, err := os.Getwd(); err == nil {
			return filtered, next, nil
		}
		return filtered, target, nil
	}

	if allowHome || home == "" {
		return filtered, cwd, nil
	}

	normPath := func(p string) string {
		clean := filepath.Clean(p)
		if real, err := filepath.EvalSymlinks(clean); err == nil {
			return filepath.Clean(real)
		}
		return clean
	}
	normCwd := normPath(cwd)
	normHome := normPath(home)
	if normCwd != normHome {
		return filtered, cwd, nil
	}

	candidates := []string{
		filepath.Join(home, "tmp"),
		"/tmp",
		"/var/tmp",
	}
	if tmp := os.TempDir(); tmp != "" && normPath(tmp) != normHome {
		candidates = append(candidates, tmp)
	}
	for _, cand := range candidates {
		st, err := os.Stat(cand)
		if err != nil || !st.IsDir() {
			continue
		}
		if err := chdir(cand); err == nil {
			return filtered, cand, nil
		}
	}
	return filtered, cwd, nil
}

// importOmpSessions is the command line PiG parses: args, with an omp session file named by --session or
// --fork replaced by its translation. Problems are reported on stderr and never stop the run.
func importOmpSessions(args []string, home, cwd string, getenv func(string) string, stderr io.Writer) []string {
	if ompdropin.HarnessDiscoveryDisabled(getenv) {
		return args
	}
	var (
		resumes    bool
		sessionDir string
		named      []int // indexes of the --session and --fork values
	)
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--no-session":
			return args
		case "--continue", "-c", "--resume", "-r":
			resumes = true
		case "--session", "--fork":
			if i+1 < len(args) {
				i++
				named = append(named, i)
				resumes = true
			}
		case "--session-dir":
			if i+1 < len(args) {
				i++
				sessionDir = args[i]
			}
		}
	}
	if !resumes {
		return args
	}
	dir, err := ompsession.PigSessionDir(sessionDir, home, cwd, getenv)
	if err != nil {
		return args
	}
	mirror := ompsession.OpenMirror(dir)
	out := slices.Clone(args)
	for _, i := range named {
		src := args[i]
		if src == "~" || strings.HasPrefix(src, "~/") {
			src = filepath.Join(home, src[1:])
		}
		if !filepath.IsAbs(src) {
			src = filepath.Join(cwd, src)
		}
		if !ompsession.IsOmpSession(src) {
			continue
		}
		dst, _, err := mirror.Sync(src, ompsession.Options{})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "oh-my-pig: omp session %s was not imported: %v\n", src, err)
			continue
		}
		out[i] = dst
	}
	translated, problems := mirror.SyncAll(home, cwd)
	if err := mirror.Save(); err != nil {
		problems = append(problems, fmt.Sprintf("the index of imported omp sessions was not written: %v", err))
	}
	if translated > 0 {
		_, _ = fmt.Fprintf(stderr, "oh-my-pig: imported %d omp session(s) of this project\n", translated)
	}
	for _, problem := range problems {
		_, _ = fmt.Fprintf(stderr, "oh-my-pig: %s\n", problem)
	}
	return out
}
