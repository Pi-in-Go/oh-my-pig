// Package tern ports omp's Tern terminal connections and their non-Tern
// fallbacks to PiG's Go extension SDK.
//
// Each connection checks for Tern the way omp does (`TERM_PROGRAM=tern`,
// `TERN_PANE_SOCKET` + `TERN_PANE`, or `TERN_BLOB_DIR`) and degrades to omp's
// non-Tern behaviour outside Tern. Terminal escapes are emitted only through
// PiG's SDK (`ctx.SetTitle`, `ctx.Bell`); `os.Stdout` is never written to.
package tern

import (
	"os"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ternwire"
)

// TerminalID mirrors omp's `TerminalId` from `packages/tui/src/terminal-capabilities.ts`.
// upstream: packages/tui/src/terminal-capabilities.ts:57
type TerminalID string

const (
	TermKitty     TerminalID = "kitty"
	TermGhostty   TerminalID = "ghostty"
	TermWezTerm   TerminalID = "wezterm"
	TermITerm2    TerminalID = "iterm2"
	TermVSCode    TerminalID = "vscode"
	TermAlacritty TerminalID = "alacritty"
	TermWarp      TerminalID = "warp"
	TermOrca      TerminalID = "orca"
	TermOtty      TerminalID = "otty"
	TermRio       TerminalID = "rio"
	TermTern      TerminalID = "tern"
	TermMonstar   TerminalID = "monstar"
	TermRex       TerminalID = "rex"
	TermBase      TerminalID = "base"
	TermTrueColor TerminalID = "trueColor"
)

// NotifyProtocol mirrors omp's `NotifyProtocol`.
// upstream: packages/tui/src/terminal-capabilities.ts:51
type NotifyProtocol string

const (
	NotifyBell  NotifyProtocol = "\x07"
	NotifyOsc99 NotifyProtocol = "\x1b]99;;"
	NotifyOsc9  NotifyProtocol = "\x1b]9;"
)

// EnvLookup is the environment lookup signature used for testable detection.
type EnvLookup func(key string) (string, bool)

func getenv(lookup EnvLookup, key string) string {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	v, _ := lookup(key)
	return v
}

func osLookupEnv(key string) (string, bool) {
	return os.LookupEnv(key)
}

// IsTernProgram reports whether this process runs in a Tern pane:
// `TERM_PROGRAM` is `"tern"` (case-insensitive) and it was not inherited from
// a Tern shell by another emulator (ProgramInherited). This is the check omp
// uses for Tern-only session reporting and progress reporting.
// upstream: packages/tui/src/driver/caps/identity.ts (isTernPane)
// upstream: packages/tui/src/driver/process/terminal-input.ts (tspExpected, #onHelloUnanswered)
func IsTernProgram() bool {
	return !ProgramInherited() && IsTernProgramEnv(os.LookupEnv)
}

// IsTernProgramEnv reports whether lookup's TERM_PROGRAM names Tern. It reads
// the environment alone: callers that act for this process use IsTernProgram,
// which also honours ProgramInherited.
func IsTernProgramEnv(lookup EnvLookup) bool {
	return strings.EqualFold(strings.TrimSpace(getenv(lookup, "TERM_PROGRAM")), "tern")
}

// IsTSPOptedOut reports whether `TERN_TSP=0` or `PI_TUI_NATIVE=0` disables Tern's
// native TSP surfaces for this run. `TERN_TSP=0` takes precedence even when
// `PI_TUI_NATIVE=1` is set.
// upstream: packages/tui/src/driver/process/terminal-input.ts:988-991
func IsTSPOptedOut() bool {
	return IsTSPOptedOutEnv(os.LookupEnv)
}

// IsTSPOptedOutEnv is IsTSPOptedOut with an injectable environment lookup.
func IsTSPOptedOutEnv(lookup EnvLookup) bool {
	return getenv(lookup, "PI_TUI_NATIVE") == "0" || getenv(lookup, "TERN_TSP") == "0"
}

// IsTSPEnabled reports whether TSP native surfaces can reach the terminal
// according to the process environment.
func IsTSPEnabled() bool {
	return IsTSPEnabledEnv(os.LookupEnv)
}

// IsTSPEnabledEnv is IsTSPEnabled with an injectable environment lookup.
func IsTSPEnabledEnv(lookup EnvLookup) bool {
	return TSPBlocker(lookup, nil) == ""
}

// TSPBlocker returns why a TSP `hello` cannot reach the terminal from lookup,
// or "" when it can.
// upstream: packages/tui/src/driver/process/terminal-input.ts:986-1007
func TSPBlocker(lookup EnvLookup, tmuxSpeaksTSP func() bool) string {
	override := getenv(lookup, "PI_TUI_NATIVE")
	if override == "0" {
		return "PI_TUI_NATIVE=0"
	}
	// Tern's own per-run switch; `PI_TUI_NATIVE=1` does not override it.
	if getenv(lookup, "TERN_TSP") == "0" {
		return "TERN_TSP=0"
	}
	if getenv(lookup, "TMUX") != "" {
		if tmuxSpeaksTSP != nil && tmuxSpeaksTSP() {
			return ""
		}
		return "inside a tmux session without the @tern-tsp option"
	}
	if override == "1" {
		return ""
	}
	if owner := tspGridOwner(lookup, IsTernProgramEnv(lookup)); owner != "" {
		return "inside a " + owner + " session, which swallows APC"
	}
	if getenv(lookup, "DEVENV_RELOAD_FILE") != "" {
		return "inside devenv's reloading shell, which redraws the pane and drops APC"
	}
	return ""
}

func tspGridOwner(lookup EnvLookup, tern bool) string {
	if getenv(lookup, "HERDR_ENV") == "1" || getenv(lookup, "HERDR_PANE_ID") != "" ||
		getenv(lookup, "HERDR_TAB_ID") != "" || getenv(lookup, "HERDR_WORKSPACE_ID") != "" {
		return "herdr"
	}
	if getenv(lookup, "STY") != "" {
		return "screen"
	}
	if getenv(lookup, "ZELLIJ") != "" {
		return "zellij"
	}
	if getenv(lookup, "CMUX_WORKSPACE_ID") != "" || getenv(lookup, "CMUX_SURFACE_ID") != "" ||
		getenv(lookup, "CMUX_REMOTE_TRANSPORT") != "" {
		return "cmux"
	}
	if getenv(lookup, "WMUX") == "1" || getenv(lookup, "WMUX_SURFACE_ID") != "" {
		return "wmux"
	}
	if !tern {
		term := strings.ToLower(getenv(lookup, "TERM"))
		if strings.HasPrefix(term, "screen") {
			return "screen"
		}
	}
	return ""
}

// Pane returns the Tern daemon socket path and pane block ID from the process
// environment (`TERN_PANE_SOCKET` and `TERN_PANE`).
// upstream: packages/coding-agent/src/tools/browser/tern/kind.ts:23
func Pane() (socket string, block int, ok bool) {
	return ternwire.Pane()
}

// PaneFromEnv resolves `TERN_PANE_SOCKET` and `TERN_PANE` from lookup.
func PaneFromEnv(lookup EnvLookup) (socket string, block int, ok bool) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	return ternwire.PaneFromEnv(lookup)
}

// HasBlobDir reports whether `TERN_BLOB_DIR` is set and non-empty (meaning Tern
// is local to this machine and supports path-based native `media` nodes).
// upstream: packages/tui/src/native/backend.ts:184
func HasBlobDir() bool {
	return HasBlobDirEnv(os.LookupEnv)
}

// HasBlobDirEnv is HasBlobDir with an injectable environment lookup.
func HasBlobDirEnv(lookup EnvLookup) bool {
	return strings.TrimSpace(getenv(lookup, "TERN_BLOB_DIR")) != ""
}

// IsWSL reports whether the process is running under WSL: `platform == "linux"`
// and `WSL_DISTRO_NAME` or `WSL_INTEROP` is set.
// upstream: packages/utils/src/env.ts:50-52
func IsWSL(lookup EnvLookup) bool {
	return IsWSLForPlatform(runtime.GOOS, lookup)
}

// IsWSLForPlatform is IsWSL with an explicit GOOS platform for deterministic tests.
// upstream: packages/utils/src/env.ts:50-52
func IsWSLForPlatform(goos string, lookup EnvLookup) bool {
	if goos != "linux" {
		return false
	}
	return getenv(lookup, "WSL_DISTRO_NAME") != "" || getenv(lookup, "WSL_INTEROP") != ""
}

// IsNotificationSuppressed reports whether `PI_NOTIFICATIONS` disables notifications
// (`"off"`, `"0"`, or `"false"`).
// upstream: packages/tui/src/terminal-capabilities.ts:210
func IsNotificationSuppressed(lookup EnvLookup) bool {
	v := getenv(lookup, "PI_NOTIFICATIONS")
	return v == "off" || v == "0" || v == "false"
}

// DetectOptions are the options of DetectTerminalIDWith.
// upstream: packages/tui/src/driver/caps/identity.ts (DetectTerminalIdOptions)
type DetectOptions struct {
	// InheritedProgram says TERM_PROGRAM names the emulator whose shell
	// launched this one, not the one that owns the PTY (a pane that left the
	// TSP hello unanswered). Like an unrecognized name, it leaves the other
	// emulator markers untrusted.
	InheritedProgram bool
}

// programInherited latches that this process's TERM_PROGRAM=tern was
// inherited: a TSP hello went out and no Tern answered it.
var programInherited atomic.Bool

// SetProgramInherited records whether this process's TERM_PROGRAM was
// inherited from another emulator's shell. The frontend member sets it when a
// TSP hello it sent settles without a reply, and clears it when a Tern
// answers. While set, IsTernProgram reports false and DetectTerminalID
// identifies the terminal without TERM_PROGRAM.
// upstream: packages/tui/src/driver/process/terminal-input.ts (#onHelloUnanswered)
func SetProgramInherited(inherited bool) {
	programInherited.Store(inherited)
}

// ProgramInherited reports the latch SetProgramInherited sets.
func ProgramInherited() bool {
	return programInherited.Load()
}

// DetectTerminalID resolves terminal identity from environment markers, matching
// omp's `detectTerminalId`. A known TERM_PROGRAM, set by the emulator that owns
// the PTY, outranks the other emulators' markers, which leak into programs
// started from that emulator's shell: a Tern pane that also exports
// KITTY_WINDOW_ID is Tern.
// upstream: packages/tui/src/driver/caps/identity.ts (detectTerminalId)
func DetectTerminalID(lookup EnvLookup) TerminalID {
	return DetectTerminalIDWith(lookup, DetectOptions{})
}

// DetectTerminalIDWith is DetectTerminalID with omp's options.
// upstream: packages/tui/src/driver/caps/identity.ts (detectTerminalId)
func DetectTerminalIDWith(lookup EnvLookup, opts DetectOptions) TerminalID {
	term := getenv(lookup, "TERM")
	// Kitty and Alacritty set no TERM_PROGRAM of their own: their marker wins
	// beside their own TERM, which an emulator started from them overwrites.
	if getenv(lookup, "KITTY_WINDOW_ID") != "" && term == "xterm-kitty" {
		return TermKitty
	}
	if getenv(lookup, "ALACRITTY_WINDOW_ID") != "" && term == "alacritty" {
		return TermAlacritty
	}
	program := getenv(lookup, "TERM_PROGRAM")
	if !opts.InheritedProgram {
		if id, ok := terminalIDFromProgram(program); ok {
			return id
		}
	}
	// An unrecognized (or inherited) TERM_PROGRAM outside a multiplexer means
	// an unknown emulator owns the PTY: the other markers are not its own.
	if program == "" || isInsideMultiplexer(lookup) {
		if getenv(lookup, "KITTY_WINDOW_ID") != "" {
			return TermKitty
		}
		if getenv(lookup, "GHOSTTY_RESOURCES_DIR") != "" {
			return TermGhostty
		}
		if getenv(lookup, "WEZTERM_PANE") != "" {
			return TermWezTerm
		}
		if getenv(lookup, "ITERM_SESSION_ID") != "" {
			return TermITerm2
		}
		if getenv(lookup, "VSCODE_PID") != "" {
			return TermVSCode
		}
		if getenv(lookup, "ALACRITTY_WINDOW_ID") != "" {
			return TermAlacritty
		}
	}

	if strings.EqualFold(getenv(lookup, "LC_TERMINAL"), "iTerm2") && !isInsideMultiplexer(lookup) {
		return TermITerm2
	}

	if strings.Contains(strings.ToLower(term), "ghostty") {
		return TermGhostty
	}
	if strings.EqualFold(term, "monstar") {
		return TermMonstar
	}
	if strings.EqualFold(term, "xterm-rex") {
		return TermRex
	}

	colorTerm := getenv(lookup, "COLORTERM")
	if strings.EqualFold(colorTerm, "truecolor") || strings.EqualFold(colorTerm, "24bit") {
		return TermTrueColor
	}
	return TermBase
}

func terminalIDFromProgram(program string) (TerminalID, bool) {
	switch strings.ToLower(program) {
	case "kitty":
		return TermKitty, true
	case "ghostty":
		return TermGhostty, true
	case "wezterm":
		return TermWezTerm, true
	case "iterm.app", "iterm2":
		return TermITerm2, true
	case "vscode":
		return TermVSCode, true
	case "alacritty":
		return TermAlacritty, true
	case "warpterminal":
		return TermWarp, true
	case "orca":
		return TermOrca, true
	case "otty":
		return TermOtty, true
	case "rio":
		return TermRio, true
	case "tern":
		return TermTern, true
	case "monstar":
		return TermMonstar, true
	case "rex", "xterm-rex":
		return TermRex, true
	case "zed":
		return TermAlacritty, true
	case "xterm-kitty":
		return TermKitty, true
	case "xterm-ghostty":
		return TermGhostty, true
	default:
		return "", false
	}
}

func isInsideMultiplexer(lookup EnvLookup) bool {
	if getenv(lookup, "TMUX") != "" || getenv(lookup, "STY") != "" || getenv(lookup, "ZELLIJ") != "" {
		return true
	}
	if getenv(lookup, "HERDR_ENV") == "1" || getenv(lookup, "HERDR_PANE_ID") != "" ||
		getenv(lookup, "HERDR_TAB_ID") != "" || getenv(lookup, "HERDR_WORKSPACE_ID") != "" {
		return true
	}
	if getenv(lookup, "CMUX_WORKSPACE_ID") != "" || getenv(lookup, "CMUX_SURFACE_ID") != "" ||
		getenv(lookup, "CMUX_REMOTE_TRANSPORT") != "" {
		return true
	}
	if getenv(lookup, "WMUX") == "1" || getenv(lookup, "WMUX_SURFACE_ID") != "" {
		return true
	}
	return false
}

// NotifyProtocolFor returns omp's static notification protocol for terminalID.
// upstream: packages/tui/src/terminal-capabilities.ts:591-655
func NotifyProtocolFor(id TerminalID) NotifyProtocol {
	switch id {
	case TermKitty, TermOtty, TermTern:
		return NotifyOsc99
	case TermGhostty, TermWezTerm, TermITerm2, TermWarp, TermMonstar:
		return NotifyOsc9
	default:
		return NotifyBell
	}
}
