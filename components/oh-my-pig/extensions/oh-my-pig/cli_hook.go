package ohmypig

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/MichaelKinsy/PiG/extensions/sdk/clihook"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/agents"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ompdropin"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ompsession"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/relay"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/secrets"
)

// runSecretsCLI serves `oh-my-pig secrets ...` (omp's `omp secrets` command).
// upstream: packages/coding-agent/src/commands/secrets.ts
func runSecretsCLI(h clihook.Env) int {
	agentDir, fallbackDir := secrets.DefaultCLIDirs()
	return secrets.RunCLI(secrets.CLIEnv{
		Bin:         relay.ExtensionName,
		Args:        h.Args[1:],
		Stdin:       h.Stdin,
		StdinTTY:    h.StdinTTY,
		Stdout:      h.Stdout,
		Stderr:      h.Stderr,
		AgentDir:    agentDir,
		FallbackDir: fallbackDir,
	})
}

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
		if len(h.Args) > 0 && h.Args[0] == secrets.CLICommand {
			return clihook.Result{
				Handled: true,
				Exit:    runSecretsCLI(h),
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
		args, schemaCfg, schemaErr := parseOutputSchemaFlags(args, nextCwd)
		if schemaErr != nil {
			_, _ = fmt.Fprintf(h.Stderr, "Error: %v\n", schemaErr)
			return clihook.Result{Handled: true, Exit: 2}
		}
		agents.SetHeadlessOutputSchema(schemaCfg)
		ownPrint := schemaCfg != nil && schemaCfg.Enabled && schemaCfg.PrintMode != "json"
		return clihook.Result{
			Args:           importOmpSessions(args, home, nextCwd, h.Getenv, h.Stderr),
			OwnPrintOutput: ownPrint,
		}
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

// parseOutputSchemaFlags parses and strips `--output-schema` and
// `--output-schema-mode` before PiG parses argv, validating usage, mode,
// picker conflicts, and schema constraints up front.
// upstream: packages/coding-agent/src/cli/output-schema.ts + main.ts (#22397)
func parseOutputSchemaFlags(args []string, cwd string) ([]string, *agents.HeadlessOutputSchemaConfig, error) {
	var (
		hasSchema     bool
		rawSchema     string
		hasModeFlag   bool
		rawSchemaMode string
		hasPrint      bool
		cliMode       string
		hasWaitAsync  bool
		bareResume    bool
		foreignPicker string
	)
	filtered := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			filtered = append(filtered, args[i:]...)
			i = len(args)
		case a == "--output-schema":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return args, nil, fmt.Errorf("--output-schema requires a JSON Schema or a file path.")
			}
			i++
			hasSchema = true
			rawSchema = args[i]
		case strings.HasPrefix(a, "--output-schema="):
			hasSchema = true
			rawSchema = strings.TrimPrefix(a, "--output-schema=")
		case a == "--output-schema-mode":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return args, nil, fmt.Errorf("--output-schema-mode requires a value (strict or permissive).")
			}
			i++
			hasModeFlag = true
			rawSchemaMode = args[i]
		case strings.HasPrefix(a, "--output-schema-mode="):
			hasModeFlag = true
			rawSchemaMode = strings.TrimPrefix(a, "--output-schema-mode=")
		default:
			filtered = append(filtered, a)
			switch {
			case a == "-p" || a == "--print":
				hasPrint = true
			case a == "--wait-async":
				hasWaitAsync = true
			case a == "--mode" && i+1 < len(args):
				cliMode = args[i+1]
			case strings.HasPrefix(a, "--mode="):
				cliMode = strings.TrimPrefix(a, "--mode=")
			case a == "--resume=" || a == "-r=" || a == "--session=":
				bareResume = true
			case a == "--resume" || a == "-r" || a == "--session":
				if i+1 >= len(args) || args[i+1] == "--" || strings.HasPrefix(args[i+1], "-") {
					bareResume = true
				}
			case a == "--from-claude" || a == "--from-codex" || a == "--from-cursor" || a == "--from-gemini" || a == "--from-opencode":
				foreignPicker = a
			}
		}
	}

	if hasModeFlag && rawSchemaMode != "strict" && rawSchemaMode != "permissive" {
		return args, nil, fmt.Errorf("Invalid --output-schema-mode %q: expected strict or permissive.", rawSchemaMode)
	}
	if !hasSchema {
		if hasModeFlag {
			return args, nil, fmt.Errorf("--output-schema-mode requires --output-schema.")
		}
		return args, nil, nil
	}
	if strings.TrimSpace(rawSchema) == "" {
		return args, nil, fmt.Errorf("--output-schema requires a JSON Schema or a file path.")
	}

	isProtocol := cliMode == "rpc" || cliMode == "rpc-ui" || cliMode == "acp"
	isHeadless := hasPrint || cliMode == "text" || cliMode == "json"
	if !isHeadless || isProtocol {
		return args, nil, fmt.Errorf("--output-schema requires a headless run (--print or --mode text|json).")
	}
	if bareResume {
		return args, nil, fmt.Errorf("--output-schema cannot open the session picker; pass a session id to --resume.")
	}
	if foreignPicker != "" {
		return args, nil, fmt.Errorf("--output-schema cannot open the session picker; import with %s first, then pass its id to --resume.", foreignPicker)
	}

	schemaText := strings.TrimSpace(rawSchema)
	if !strings.HasPrefix(schemaText, "{") {
		readPath := schemaText
		if !filepath.IsAbs(readPath) && cwd != "" {
			readPath = filepath.Join(cwd, readPath)
		}
		rawBytes, err := os.ReadFile(readPath)
		if err != nil {
			return args, nil, fmt.Errorf("--output-schema: cannot read %s: %v", schemaText, err)
		}
		schemaText = string(rawBytes)
	}

	var parsedSchema any
	if err := json.Unmarshal([]byte(schemaText), &parsedSchema); err != nil {
		return args, nil, fmt.Errorf("--output-schema: invalid JSON: %v", err)
	}
	errMsg, unconstrained := agents.ValidateOutputSchemaDecl(parsedSchema)
	if errMsg != "" {
		return args, nil, fmt.Errorf("--output-schema: invalid output schema: %s", errMsg)
	}
	if unconstrained {
		return args, nil, fmt.Errorf("--output-schema: the schema does not constrain the result.")
	}

	schemaMode := rawSchemaMode
	if schemaMode == "" {
		schemaMode = "strict"
	}
	printMode := "text"
	if cliMode == "json" {
		printMode = "json"
	}
	return filtered, &agents.HeadlessOutputSchemaConfig{
		Enabled:   true,
		Schema:    parsedSchema,
		Mode:      schemaMode,
		PrintMode: printMode,
		WaitAsync: hasWaitAsync,
	}, nil
}
