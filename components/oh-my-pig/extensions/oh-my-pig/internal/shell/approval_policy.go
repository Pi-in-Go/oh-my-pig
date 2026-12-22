package shell

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Port of omp v19.4.7 `packages/coding-agent/src/tools/bash-approval-policy.ts`:
// prevents `bash.patterns` allow rules from auto-approving commands that pass
// code-execution or argument-reinterpretation flags (`sh -c`, `python3 -c`,
// `node -e`, `git -c`, `find -exec`, `go test -exec`, `tar -I`, `env -S`,
// `sudo -s`, `docker exec ... sh -c`, etc.), comments (`# ...`), or
// unterminated quotes.

var (
	posixShellNames = map[string]bool{
		"sh": true, "bash": true, "zsh": true, "dash": true, "ash": true,
		"ksh": true, "ksh93": true, "mksh": true, "pdksh": true, "csh": true,
		"tcsh": true, "fish": true, "rbash": true, "osh": true, "ysh": true, "nu": true,
	}
	nonPosixControlRE     = regexp.MustCompile("[\n\r;&|<>`$()]")
	pythonBinRE           = regexp.MustCompile(`^python\d*(?:\.\d+)*$`)
	genericReinterpretRE  = regexp.MustCompile(`^(?:-[^-]*[ce]|--(?:command|eval)(?:=|$))`)
	embeddedReinterpretRE = regexp.MustCompile(`\s(?:-[^-\s]*[ce]|--(?:command|eval))(?:[=\s]|$)`)
	cmdExecArgRE          = regexp.MustCompile(`(?i)^/[ckr]`)
	pwshExecFlags         = []string{"command", "commandwithargs", "cmd", "cwa", "encodedcommand", "enc", "ec"}
	goToolexecSubcommands = map[string]bool{"build": true, "run": true, "install": true, "test": true, "vet": true}
	commandSpecAliases    = map[string]string{"nodejs": "node", "luajit": "lua", "osascript": "lua", "ripgrep": "rg", "gsort": "sort", "gtar": "tar"}
	findExecFlags         = map[string]bool{"-exec": true, "-execdir": true, "-ok": true, "-okdir": true}
	denoValueOpts         = map[string]bool{"-c": true, "--config": true, "--import-map": true, "--lock": true, "--ext": true, "-L": true, "--log-level": true, "--env-file": true}
	gitGlobalValueOpts    = map[string]bool{"-C": true, "--git-dir": true, "--work-tree": true, "--namespace": true, "--super-prefix": true, "--list-cmds": true}
	gitPackSubcommands    = map[string]bool{"clone": true, "fetch": true, "pull": true, "ls-remote": true, "push": true, "archive": true, "remote": true, "send-pack": true, "fetch-pack": true, "receive-pack": true, "upload-pack": true}
)

type launcherSpec struct {
	valueOpts           []string
	rejectLong          []string
	rejectShort         string
	skipAssignments     bool
	skipPositionals     int
	allowStandaloneDash bool
}

var launcherSpecs = map[string]launcherSpec{
	"-": {},
	"env": {
		valueOpts:           []string{"-a", "--argv0", "-u", "--unset", "-C", "--chdir", "-P", "--env0-from"},
		rejectLong:          []string{"--split-string"},
		rejectShort:         "S",
		skipAssignments:     true,
		allowStandaloneDash: true,
	},
	"sudo": {
		valueOpts: []string{
			"-u", "-g", "-C", "-D", "-h", "-p", "-R", "-r", "-T", "-t", "-U",
			"--user", "--group", "--close-from", "--chdir", "--host", "--prompt",
			"--chroot", "--role", "--command-timeout", "--type", "--other-user",
		},
		rejectLong:      []string{"--shell", "--login"},
		rejectShort:     "si",
		skipAssignments: true,
	},
	"doas":      {valueOpts: []string{"-u", "-C"}, skipAssignments: true},
	"timeout":   {valueOpts: []string{"-s", "--signal", "-k", "--kill-after"}, skipPositionals: 1},
	"gtimeout":  {valueOpts: []string{"-s", "--signal", "-k", "--kill-after"}, skipPositionals: 1},
	"nice":      {valueOpts: []string{"-n", "--adjustment"}},
	"time":      {valueOpts: []string{"-o", "--output", "-f", "--format"}},
	"stdbuf":    {valueOpts: []string{"-i", "-o", "-e", "--input", "--output", "--error"}},
	"exec":      {valueOpts: []string{"-a"}},
	"nohup":     {},
	"setsid":    {}, // upstream: tools/bash-approval-policy.ts (v19.4.10)
	"command":   {},
	"builtin":   {},
	"noglob":    {},
	"nocorrect": {},
	"busybox":   {},
}

type execFlagSpec struct {
	valueOpts        []string
	execLong         []string
	execShort        string
	stopAtPositional bool
	allowPlusOptions bool
}

var execFlagSpecs = map[string]execFlagSpec{
	"python": {valueOpts: []string{"-W", "-X", "-m", "-Q"}, execShort: "c", stopAtPositional: true},
	"node": {
		valueOpts:        []string{"-C", "--conditions", "--input-type", "--env-file"},
		execLong:         []string{"--eval", "--print", "--require", "--import", "--loader", "--experimental-loader", "--preload"},
		execShort:        "epr",
		stopAtPositional: true,
	},
	"bun": {
		valueOpts:        []string{"-C", "--conditions", "--env-file", "--cwd", "--config"},
		execLong:         []string{"--eval", "--print", "--require", "--import", "--loader", "--experimental-loader", "--preload"},
		execShort:        "epr",
		stopAtPositional: true,
	},
	"ruby": {valueOpts: []string{"-r", "-I", "-C", "-E"}, execLong: []string{"--eval"}, execShort: "e", stopAtPositional: true},
	"perl": {valueOpts: []string{"-I", "-M", "-m"}, execShort: "eE", stopAtPositional: true},
	"php":  {valueOpts: []string{"-d", "-c", "-z"}, execShort: "rRBE", stopAtPositional: true},
	"lua":  {valueOpts: []string{"-l"}, execShort: "e", stopAtPositional: true},
	"rg": {
		valueOpts:        []string{"-e", "-f", "-g", "-t", "-T", "--regexp", "--file", "--glob", "--iglob", "--type", "--type-not"},
		execLong:         []string{"--pre"},
		stopAtPositional: false,
	},
	"sort": {execLong: []string{"--compress-program"}, stopAtPositional: false},
	"jq":   {stopAtPositional: true},
	"tar": {
		valueOpts: []string{"-f", "-C"},
		execLong: []string{
			"--to-command", "--checkpoint-action", "--use-compress-program",
			"--rsh-command", "--info-script", "--new-volume-script", "--rmt-command",
		},
		execShort:        "IF",
		stopAtPositional: false,
	},
}

var posixShellSpec = execFlagSpec{
	valueOpts:        []string{"-o", "+o", "-O", "+O", "--rcfile", "--init-file"},
	execLong:         []string{"--command"},
	execShort:        "c",
	stopAtPositional: true,
	allowPlusOptions: true,
}

var gitSubcommandSpecs = map[string]execFlagSpec{
	"clone":     {execLong: []string{"--config"}, execShort: "cu"},
	"ls-remote": {execShort: "u"},
	"rebase":    {execLong: []string{"--exec"}, execShort: "x"},
	"push":      {execLong: []string{"--exec"}},
	"send-pack": {execLong: []string{"--exec"}},
	"archive":   {execLong: []string{"--exec"}},
	"difftool":  {execLong: []string{"--extcmd", "--tool"}, execShort: "xt"},
	"mergetool": {execLong: []string{"--extcmd", "--tool"}, execShort: "xt"},
	"grep":      {valueOpts: []string{"-e", "-f"}, execLong: []string{"--open-files-in-pager"}, execShort: "O"},
	"instaweb":  {execLong: []string{"--httpd"}, execShort: "d"},
	"filter-branch": {
		execLong: []string{
			"--env-filter", "--tree-filter", "--index-filter", "--parent-filter",
			"--msg-filter", "--commit-filter", "--tag-name-filter", "--subdirectory-filter", "--setup",
		},
	},
	"send-email": {execLong: []string{"--sendmail-cmd", "--to-cmd", "--cc-cmd"}},
}

func policyCommandBasename(executable string) string {
	base := executable
	if i := strings.LastIndexAny(executable, `/\`); i >= 0 {
		base = executable[i+1:]
	}
	if len(base) > 4 && strings.EqualFold(base[len(base)-4:], ".exe") {
		base = base[:len(base)-4]
	}
	return base
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func canGlobExpandToOption(arg string) bool {
	if arg == "" {
		return false
	}
	switch arg[0] {
	case '-', '*', '?', '[':
		return true
	}
	return false
}

func matchesLongFlag(arg string, flags []string, allowPrefix bool) bool {
	if len(flags) == 0 {
		return false
	}
	name := arg
	if eq := strings.IndexByte(arg, '='); eq >= 0 {
		name = arg[:eq]
	}
	for _, flag := range flags {
		if name == flag {
			return true
		}
		if allowPrefix && strings.HasPrefix(name, "--") && len(name) >= 3 && strings.HasPrefix(flag, name) {
			return true
		}
	}
	return false
}

func scanShortCluster(arg string, valueOpts []string, rejectShort string, allowPlus bool) string {
	if len(arg) < 2 || arg[1] == '-' {
		return "ok"
	}
	prefix := arg[0]
	if prefix != '-' && !(allowPlus && prefix == '+') {
		return "ok"
	}
	for k := 1; k < len(arg); k++ {
		ch := arg[k]
		if prefix == '-' && strings.IndexByte(rejectShort, ch) >= 0 {
			return "reject"
		}
		if containsStr(valueOpts, string([]byte{prefix, ch})) {
			if k == len(arg)-1 {
				return "consume-next"
			}
			return "ok"
		}
	}
	return "ok"
}

func scanOptionFlags(argv []string, startIndex int, spec execFlagSpec, globSet map[int]bool) bool {
	for i := startIndex; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			break
		}
		if globSet[i] && canGlobExpandToOption(arg) {
			return true
		}
		isOpt := strings.HasPrefix(arg, "-") || (spec.allowPlusOptions && strings.HasPrefix(arg, "+"))
		if spec.stopAtPositional && (!isOpt || arg == "-" || arg == "+") {
			if globSet[i] {
				continue
			}
			break
		}
		if !isOpt || arg == "-" || arg == "+" {
			continue
		}
		if matchesLongFlag(arg, spec.execLong, true) {
			return true
		}
		if strings.HasPrefix(arg, "--") {
			if containsStr(spec.valueOpts, arg) {
				i++
			}
			continue
		}
		switch scanShortCluster(arg, spec.valueOpts, spec.execShort, spec.allowPlusOptions) {
		case "reject":
			return true
		case "consume-next":
			i++
		}
	}
	return false
}

func unwrapLauncherIndex(argv []string, globSet map[int]bool) (int, bool) {
	offset := 0
	for depth := 0; depth < 8 && offset < len(argv); depth++ {
		if globSet[offset] {
			return 0, true
		}
		name := strings.ToLower(policyCommandBasename(argv[offset]))
		spec, ok := launcherSpecs[name]
		if !ok {
			return offset, false
		}
		i := offset + 1
		for i < len(argv) {
			arg := argv[i]
			if arg == "--" {
				i++
				break
			}
			if arg == "-" && spec.allowStandaloneDash {
				i++
				continue
			}
			if !strings.HasPrefix(arg, "-") || arg == "-" {
				break
			}
			if globSet[i] && canGlobExpandToOption(arg) {
				return 0, true
			}
			if matchesLongFlag(arg, spec.rejectLong, true) {
				return 0, true
			}
			if strings.HasPrefix(arg, "--") {
				if containsStr(spec.valueOpts, arg) {
					i += 2
				} else {
					i++
				}
				continue
			}
			switch scanShortCluster(arg, spec.valueOpts, spec.rejectShort, false) {
			case "reject":
				return 0, true
			case "consume-next":
				i += 2
			default:
				i++
			}
		}
		if spec.skipAssignments {
			for i < len(argv) && (shellEnvAssignRE.MatchString(argv[i]) || (strings.Contains(argv[i], "=") && !strings.HasPrefix(argv[i], "="))) {
				i++
			}
		}
		if spec.skipPositionals > 0 {
			if i+spec.skipPositionals > len(argv) {
				return 0, true
			}
			i += spec.skipPositionals
		}
		offset = i
	}
	if offset < len(argv) {
		if _, ok := launcherSpecs[strings.ToLower(policyCommandBasename(argv[offset]))]; ok {
			return 0, true
		}
	}
	return offset, false
}

func hasGitReinterpretableArg(argv []string, startOffset int, globSet map[int]bool) bool {
	subIdx := -1
	for i := startOffset + 1; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			return false
		}
		if globSet[i] && canGlobExpandToOption(arg) {
			return true
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			subIdx = i
			break
		}
		if gitGlobalValueOpts[arg] {
			i++
			continue
		}
		if strings.HasPrefix(arg, "-C") || matchesLongFlag(arg, []string{"--git-dir", "--work-tree", "--namespace", "--super-prefix", "--list-cmds"}, false) {
			continue
		}
		if matchesLongFlag(arg, []string{"--config-env", "--exec-path", "--upload-pack", "--receive-pack"}, false) {
			return true
		}
		if scanShortCluster(arg, []string{"-C"}, "c", false) == "reject" {
			return true
		}
	}
	if subIdx < 0 {
		return false
	}
	if globSet[subIdx] {
		return true
	}
	sub := argv[subIdx]
	if gitPackSubcommands[sub] && scanOptionFlags(argv, subIdx+1, execFlagSpec{execLong: []string{"--upload-pack", "--receive-pack"}}, globSet) {
		return true
	}
	if spec, ok := gitSubcommandSpecs[sub]; ok && scanOptionFlags(argv, subIdx+1, spec, globSet) {
		return true
	}
	if sub == "submodule" || sub == "bisect" {
		target := "foreach"
		if sub == "bisect" {
			target = "run"
		}
		for i := subIdx + 1; i < len(argv); i++ {
			arg := argv[i]
			if arg == "--" {
				break
			}
			if globSet[i] {
				return true
			}
			if !strings.HasPrefix(arg, "-") {
				return arg == target
			}
		}
	}
	return false
}

func hasPwshReinterpretableArg(argv []string, offset int, barePositionalRunsCommand bool) bool {
	for i := offset + 1; i < len(argv); i++ {
		arg := argv[i]
		if strings.HasPrefix(arg, "-") {
			rest := arg[1:]
			if idx := strings.IndexAny(rest, ":="); idx >= 0 {
				rest = rest[:idx]
			}
			flagName := strings.ToLower(rest)
			if flagName != "" {
				for _, f := range pwshExecFlags {
					if strings.HasPrefix(f, flagName) {
						return true
					}
				}
				if strings.HasPrefix("file", flagName) {
					return false
				}
			}
			continue
		}
		if barePositionalRunsCommand {
			return true
		}
	}
	return false
}

// hasReinterpretableExecutionArg ports omp's `hasReinterpretableExecutionArg`
// (`tools/bash-approval-policy.ts:495-585`).
func hasReinterpretableExecutionArg(argv []string, globSet map[int]bool) bool {
	offset, rejected := unwrapLauncherIndex(argv, globSet)
	if rejected {
		return true
	}
	if offset >= len(argv) {
		return false
	}
	if globSet[offset] {
		return true
	}

	name := strings.ToLower(policyCommandBasename(argv[offset]))
	if name == "eval" || name == "xargs" {
		return true
	}
	if posixShellNames[name] {
		return scanOptionFlags(argv, offset+1, posixShellSpec, globSet)
	}
	if name == "pwsh" || name == "powershell" {
		return hasPwshReinterpretableArg(argv, offset, name == "powershell")
	}
	if name == "cmd" {
		for _, arg := range argv[offset+1:] {
			if cmdExecArgRE.MatchString(arg) {
				return true
			}
		}
		return false
	}
	if name == "git" {
		return hasGitReinterpretableArg(argv, offset, globSet)
	}
	if name == "go" {
		subIdx := offset + 1
		for subIdx < len(argv) {
			arg := argv[subIdx]
			if arg == "-C" || arg == "--C" {
				subIdx += 2
				continue
			}
			if strings.HasPrefix(arg, "-C=") || strings.HasPrefix(arg, "--C=") {
				subIdx++
				continue
			}
			break
		}
		if subIdx >= len(argv) {
			return false
		}
		if globSet[subIdx] {
			return true
		}
		sub := argv[subIdx]
		if !goToolexecSubcommands[sub] {
			return false
		}
		execLong := []string{"-toolexec", "--toolexec"}
		if sub == "test" || sub == "run" {
			execLong = append(execLong, "-exec", "--exec")
		}
		if sub == "vet" {
			execLong = append(execLong, "-vettool", "--vettool")
		}
		return scanOptionFlags(argv, subIdx+1, execFlagSpec{execLong: execLong}, globSet)
	}
	if name == "find" || name == "gfind" {
		for i := offset + 1; i < len(argv); i++ {
			arg := argv[i]
			if findExecFlags[arg] || (globSet[i] && canGlobExpandToOption(arg)) {
				return true
			}
		}
		return false
	}
	if name == "deno" {
		i := offset + 1
		for i < len(argv) {
			arg := argv[i]
			if arg == "--" {
				i++
				break
			}
			if globSet[i] && canGlobExpandToOption(arg) {
				return true
			}
			if !strings.HasPrefix(arg, "-") || arg == "-" {
				break
			}
			if denoValueOpts[arg] {
				i += 2
			} else {
				i++
			}
		}
		return i < len(argv) && (globSet[i] || argv[i] == "eval")
	}
	if name == "tar" || name == "gtar" {
		if offset+1 < len(argv) {
			firstArg := argv[offset+1]
			if firstArg != "" && !strings.HasPrefix(firstArg, "-") && strings.ContainsAny(firstArg, "IF") {
				return true
			}
		}
	}

	specKey := name
	if pythonBinRE.MatchString(name) {
		specKey = "python"
	} else if alias, ok := commandSpecAliases[name]; ok {
		specKey = alias
	}
	if spec, ok := execFlagSpecs[specKey]; ok {
		return scanOptionFlags(argv, offset+1, spec, globSet)
	}

	// Fail-closed floor for unlisted wrappers (docker exec, uv run, npx, su, script, flock, etc.).
	for i := offset + 1; i < len(argv); i++ {
		innerName := strings.ToLower(policyCommandBasename(argv[i]))
		if posixShellNames[innerName] && scanOptionFlags(argv, i+1, posixShellSpec, globSet) {
			return true
		}
	}
	hasGenericFlag := false
	hasShellMeta := false
	for i := offset + 1; i < len(argv); i++ {
		arg := argv[i]
		if genericReinterpretRE.MatchString(arg) || embeddedReinterpretRE.MatchString(arg) {
			hasGenericFlag = true
		}
		if nonPosixControlRE.MatchString(arg) {
			hasShellMeta = true
		}
		if hasGenericFlag && hasShellMeta {
			return true
		}
	}
	return false
}

// parseSimpleCommandForAllow tokenizes a single command line for allow-pattern
// eligibility, returning argv, indices of tokens containing unquoted glob/brace
// metacharacters, whether an unquoted `#` comment or unterminated quote was seen.
func parseSimpleCommandForAllow(command string) (argv []string, globSet map[int]bool, ok bool) {
	globSet = map[int]bool{}
	var word strings.Builder
	inWord := false
	hasUnquotedGlob := false
	var quote byte

	flush := func() {
		if !inWord {
			return
		}
		idx := len(argv)
		argv = append(argv, word.String())
		if hasUnquotedGlob {
			globSet[idx] = true
		}
		word.Reset()
		inWord = false
		hasUnquotedGlob = false
	}

	for i := 0; i < len(command); i++ {
		ch := command[i]
		if quote == '\'' {
			if ch == '\'' {
				quote = 0
			} else {
				word.WriteByte(ch)
			}
			continue
		}
		if quote == '"' {
			if ch == '"' {
				quote = 0
				continue
			}
			if ch == '\\' && i+1 < len(command) {
				next := command[i+1]
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					word.WriteByte(next)
					i++
					continue
				}
			}
			word.WriteByte(ch)
			continue
		}
		if ch == '#' && !inWord {
			// Unquoted comment can hide trailing flags or spoof suffix patterns.
			return nil, nil, false
		}
		switch ch {
		case ' ', '\t':
			flush()
		case '\'':
			inWord = true
			quote = '\''
		case '"':
			inWord = true
			quote = '"'
		case '\\':
			if i+1 >= len(command) {
				return nil, nil, false
			}
			inWord = true
			if command[i+1] == '\n' {
				// Line continuation inside token (`git -\nc ...`)
				i++
				continue
			}
			word.WriteByte(command[i+1])
			i++
		default:
			inWord = true
			if ch == '*' || ch == '?' || ch == '[' || ch == '{' {
				hasUnquotedGlob = true
			}
			word.WriteByte(ch)
		}
	}
	if quote != 0 {
		return nil, nil, false
	}
	flush()
	if len(argv) == 0 {
		return nil, nil, false
	}
	// Strip leading env assignments before checking executable/flags.
	start := 0
	for start < len(argv) && shellEnvAssignRE.MatchString(argv[start]) {
		start++
	}
	if start >= len(argv) {
		return nil, nil, false
	}
	if start > 0 {
		shifted := map[int]bool{}
		for idx := range globSet {
			if idx >= start {
				shifted[idx-start] = true
			}
		}
		return argv[start:], shifted, true
	}
	return argv, globSet, true
}

// isSimpleCommandAllowBlocked reports whether a single command must NOT be
// auto-approved by a `bash.patterns` allow rule (malformed quotes, unquoted
// comment, reinterpretable execution flag, or unquoted glob in command/option).
func isSimpleCommandAllowBlocked(command string) bool {
	argv, globSet, ok := parseSimpleCommandForAllow(command)
	if !ok {
		return true
	}
	return hasReinterpretableExecutionArg(argv, globSet)
}

var _ = filepath.Base
