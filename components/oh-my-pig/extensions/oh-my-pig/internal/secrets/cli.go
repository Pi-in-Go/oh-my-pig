package secrets

// `oh-my-pig secrets [list | add <name> [--stdin] | rm <name> | rename <old> <new>]` CLI command.
//
// upstream: packages/coding-agent/src/commands/secrets.ts:1-127 (omp v19.5.1)
// upstream: packages/coding-agent/src/cli/command-help.ts:162-164 (`secretsHelp`)
// upstream: packages/utils/src/cli.ts:494-503 (CliUsageError rendering, exit 1)
//
// The piglet's vault is the JSON-backed user-secrets.json under the agent dir
// (see vault.go); omp's agent.db SQLite table is not used (#61).

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// CLICommand is the first argv word that dispatches to RunCLI.
const CLICommand = "secrets"

const (
	cliUsage = "Use `omp secrets [list]`, `omp secrets add <name> [--stdin]`, `omp secrets rm <name>`, or `omp secrets rename <old> <new>`. Secret values are never accepted as arguments."
	// cliUnencryptedNotice is omp's UNENCRYPTED_NOTICE, naming this port's storage file.
	cliUnencryptedNotice = "storage: user-secrets.json (OS keychain unavailable)"
	cliDescription       = "List, add, remove, or rename encrypted named secrets"
)

// CLIEnv is the process environment RunCLI reads and writes.
type CLIEnv struct {
	Bin            string // binary name used in the USAGE line
	Args           []string
	Stdin          io.Reader
	StdinTTY       bool
	Stdout, Stderr io.Writer
	// AgentDir and FallbackDir locate the vault; FallbackDir (omp's agent dir) is read-only.
	AgentDir    string
	FallbackDir string
	// ReadHidden reads a secret from the terminal without echo. Nil uses the raw-mode terminal reader.
	ReadHidden func(stdin io.Reader, stderr io.Writer) (string, error)
}

// DefaultCLIDirs returns the vault directories the session runtime uses: the
// piglet's agent dir (writable) and omp's agent dir as a read-only fallback.
func DefaultCLIDirs() (agentDir, fallbackDir string) {
	agentDir = AgentDir()
	fallbackDir = ompFallbackAgentDir()
	if fallbackDir != "" && filepath.Clean(fallbackDir) == filepath.Clean(agentDir) {
		fallbackDir = ""
	}
	return agentDir, fallbackDir
}

type cliUsageError struct{ msg string }

func (e *cliUsageError) Error() string { return e.msg }

func usageErr(msg string) error { return &cliUsageError{msg: msg} }

// errSecretEntryCancelled matches upstream readMaskedSecret's cancel rejection.
var errSecretEntryCancelled = usageErr("Secret entry cancelled.")

// RunCLI executes `secrets ...` and returns the process exit status.
func RunCLI(env CLIEnv) int {
	if env.Bin == "" {
		env.Bin = "oh-my-pig"
	}
	if env.Stdout == nil {
		env.Stdout = io.Discard
	}
	if env.Stderr == nil {
		env.Stderr = io.Discard
	}
	for _, a := range env.Args {
		if a == "-h" || a == "--help" {
			writeCLIHelp(env)
			return 0
		}
	}
	err := runSecretsCLI(env)
	if err == nil {
		return 0
	}
	var ue *cliUsageError
	if errors.As(err, &ue) {
		fmt.Fprintf(env.Stderr, "error: %s\n\n", ue.msg)
		fmt.Fprintf(env.Stderr, "USAGE\n  %s\n", cliUsageLine(env.Bin))
		fmt.Fprintf(env.Stderr, "\nRun `%s %s --help` for details.\n", env.Bin, CLICommand)
		return 1
	}
	fmt.Fprintf(env.Stderr, "Error: %v\n", err)
	return 1
}

func cliUsageLine(bin string) string {
	return fmt.Sprintf("$ %s %s [ACTION] [NAME] [NEWNAME] [FLAGS]", bin, CLICommand)
}

func writeCLIHelp(env CLIEnv) {
	fmt.Fprintf(env.Stdout, "%s\n\nUSAGE\n  %s\n\n", cliDescription, cliUsageLine(env.Bin))
	fmt.Fprint(env.Stdout, "ARGUMENTS\n"+
		"  ACTION    list (default), add/set, rm/delete, or rename\n"+
		"  NAME      Secret name\n"+
		"  NEWNAME   New name (rename only)\n\n"+
		"FLAGS\n"+
		"  --stdin  Read the exact secret value from piped stdin (add/set only)\n")
}

func runSecretsCLI(env CLIEnv) error {
	var positional []string
	stdinFlag := false
	for _, a := range env.Args {
		switch {
		case a == "--stdin":
			stdinFlag = true
		case strings.HasPrefix(a, "-") && a != "-":
			// Parse errors can quote unexpected flags; a caller may have passed a value by mistake.
			return usageErr(cliUsage)
		default:
			positional = append(positional, a)
		}
	}
	if len(positional) > 3 {
		return usageErr(cliUsage)
	}
	action := "list"
	if len(positional) > 0 {
		action = positional[0]
	}
	adding := action == "add" || action == "set"
	removing := action == "rm" || action == "delete"
	renaming := action == "rename"
	expected := 2
	switch {
	case action == "list":
		expected = min(len(positional), 1)
	case renaming:
		expected = 3
	}
	if (!adding && !removing && !renaming && action != "list") || len(positional) != expected || (stdinFlag && !adding) {
		return usageErr(cliUsage)
	}

	var rawName, rawNewName, id, newID string
	if len(positional) > 1 {
		rawName = positional[1]
		id, _ = NormalizeID(rawName)
	}
	if len(positional) > 2 {
		rawNewName = positional[2]
		newID, _ = NormalizeID(rawNewName)
	}
	if (action != "list" && id == "") || (renaming && newID == "") {
		return usageErr("Invalid secret name.")
	}

	var value string
	if adding {
		if stdinFlag == env.StdinTTY {
			return usageErr("Use a terminal for hidden input or pipe the value with --stdin.")
		}
		if stdinFlag {
			const maxStdinSecretBytes = 1 << 20
			b, err := io.ReadAll(io.LimitReader(env.Stdin, maxStdinSecretBytes+1))
			if err != nil {
				return err
			}
			if len(b) > maxStdinSecretBytes {
				return usageErr(fmt.Sprintf("Secret value from stdin exceeds %d bytes.", maxStdinSecretBytes))
			}
			value = string(b)
		} else {
			read := env.ReadHidden
			if read == nil {
				read = readMaskedSecret
			}
			v, err := read(env.Stdin, env.Stderr)
			if err != nil {
				return err
			}
			value = v
		}
		if value == "" {
			return usageErr("A secret value cannot be empty.")
		}
		if LooksLikeSecret(rawName, value) {
			return usageErr("The name resembles a secret value. Choose a different name.")
		}
	}

	store, err := OpenVaultWithFallback(env.AgentDir, env.FallbackDir, nil)
	if err != nil {
		return err
	}
	switch {
	case action == "list":
		if store.Encrypted() {
			fmt.Fprintln(env.Stdout, "storage: OS keychain")
		} else {
			fmt.Fprintln(env.Stdout, cliUnencryptedNotice)
		}
		for _, row := range store.ListMeta() {
			fmt.Fprintf(env.Stdout, "%s\t%s\n", row.ID, isoMillis(row.UpdatedAt))
		}
	case adding:
		if _, err := store.Set(id, value); err != nil {
			return storeErr(err)
		}
		if !store.Encrypted() {
			fmt.Fprintf(env.Stderr, "Warning: %s\n", cliUnencryptedNotice)
		}
		fmt.Fprintf(env.Stdout, "Saved @s:%s\n", id)
	case removing:
		removed, err := store.Delete(id)
		if err != nil {
			return storeErr(err)
		}
		if !removed {
			return usageErr("Secret not found.")
		}
		fmt.Fprintf(env.Stdout, "Removed @s:%s\n", id)
	default:
		current, _ := store.Get(id)
		if LooksLikeSecret(rawNewName, current) {
			return usageErr("The new name resembles a secret value. Choose a different name.")
		}
		if err := store.Rename(id, newID); err != nil {
			return storeErr(err)
		}
		fmt.Fprintf(env.Stdout, "Renamed @s:%s to @s:%s\n", id, newID)
	}
	return nil
}

func storeErr(err error) error {
	var se *StoreError
	if errors.As(err, &se) {
		return usageErr(se.Error())
	}
	return err
}

// isoMillis renders a Unix-millisecond timestamp like JavaScript's Date#toISOString.
func isoMillis(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

// readMaskedSecret ports upstream readMaskedSecret: raw-mode hidden entry where
// Enter submits, Escape / Ctrl+C / Ctrl+D / EOF cancel, Backspace deletes one
// character, and control characters are ignored.
func readMaskedSecret(stdin io.Reader, stderr io.Writer) (string, error) {
	restore, err := enterRawTerminal(stdin)
	if err != nil {
		return "", usageErr("Use a terminal for hidden input or pipe the value with --stdin.")
	}
	defer restore()
	fmt.Fprint(stderr, "Secret value (input hidden): ")
	defer fmt.Fprint(stderr, "\n")
	return readMaskedKeys(bufio.NewReader(stdin))
}

// readMaskedKeys decodes keypresses from a raw-mode terminal stream.
func readMaskedKeys(r *bufio.Reader) (string, error) {
	var value []rune
	for {
		ch, _, err := r.ReadRune()
		if err != nil {
			return "", errSecretEntryCancelled
		}
		switch {
		case ch == '\r' || ch == '\n':
			return string(value), nil
		case ch == 0x03 || ch == 0x04: // Ctrl+C, Ctrl+D
			return "", errSecretEntryCancelled
		case ch == 0x1b:
			// A bare Escape cancels; an escape sequence (arrow keys etc.) is swallowed.
			if r.Buffered() == 0 {
				return "", errSecretEntryCancelled
			}
			next, _ := r.Peek(1)
			if len(next) == 1 && (next[0] == '[' || next[0] == 'O') {
				_, _ = r.ReadByte()
				for {
					b, err := r.ReadByte()
					if err != nil || (b >= 0x40 && b <= 0x7e) {
						break
					}
				}
				continue
			}
			return "", errSecretEntryCancelled
		case ch == 0x7f || ch == 0x08:
			if len(value) > 0 {
				value = value[:len(value)-1]
			}
		case ch == utf8.RuneError || unicode.IsControl(ch):
			// Ignore control characters, matching `!/\p{Cc}/u.test(text)`.
		default:
			value = append(value, ch)
		}
	}
}

// enterRawTerminal switches the controlling terminal to raw, no-echo mode and
// returns a restore func. It shells out to stty on Unix; other platforms fall
// back to --stdin.
func enterRawTerminal(stdin io.Reader) (func(), error) {
	f, ok := stdin.(*os.File)
	if !ok || runtime.GOOS == "windows" || runtime.GOOS == "plan9" || runtime.GOOS == "js" {
		return nil, errors.New("raw terminal unavailable")
	}
	stty := func(args ...string) (string, error) {
		cmd := exec.Command("stty", args...)
		cmd.Stdin = f
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	saved, err := stty("-g")
	if err != nil || saved == "" {
		return nil, errors.New("raw terminal unavailable")
	}
	if _, err := stty("raw", "-echo"); err != nil {
		_, _ = stty(saved)
		return nil, err
	}
	return func() { _, _ = stty(saved) }, nil
}
