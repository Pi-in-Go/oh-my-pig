package ansi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/brand"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/dirs"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ompsession"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/surface"
)

// ═══════════════════════════════════════════════════════════════════════════
// Per-session chrome state table (released via lifecycle.OnEnd("ansi", ...))
// ═══════════════════════════════════════════════════════════════════════════

// Setting resolves omp settings for `internal/ansi` (e.g.
// `statusLine.compactThinkingLevel`, `statusLine.contextLine`,
// `read.toolResultPreview`, `composer.shape`). Assigned by the integrator
// (`ansi.Setting = settings.Any`); nil falls back to omp v19.1.1 defaults.
var Setting func(ctx sdk.Context, key string) any

// IsSubagent reports whether ctx belongs to a spawned child subagent session
// (wired by wiring.go to internal/agents.IsSubagent). Defaults to false when
// nil so top-level sessions publish surface turn usage and composer metadata.
var IsSubagent func(ctx sdk.Context) bool

// SubagentCount reports the number of currently running subagents for ctx's
// session (wired by wiring.go to internal/agents). Nil returns 0.
var SubagentCount func(ctx sdk.Context) int

// JobsSummary reports the running background job count and optional primary
// glance text/sparkline for ctx's session (wired by wiring.go to internal/jobs).
var JobsSummary func(ctx sdk.Context) (running int, glanceText string, spark []float64)

func isTopLevelSession(ctx sdk.Context) bool {
	return IsSubagent == nil || !IsSubagent(ctx)
}

// PigletVersion is the oh-my-pig Piglet release version shown on the welcome
// banner's version row (matching piglets/oh-my-pig/piglet.yaml `release.version`).
var PigletVersion = "0.1.0"

func settingBool(ctx sdk.Context, key string, fallback bool) bool {
	if Setting == nil {
		return fallback
	}
	if b, ok := Setting(ctx, key).(bool); ok {
		return b
	}
	return fallback
}

func settingString(ctx sdk.Context, key string, fallback string) string {
	if Setting == nil {
		return fallback
	}
	if s, ok := Setting(ctx, key).(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return fallback
}

func settingFloat(ctx sdk.Context, key string, fallback float64) (float64, bool) {
	if Setting == nil {
		return fallback, false
	}
	v := Setting(ctx, key)
	if v == nil {
		return fallback, false
	}
	switch n := v.(type) {
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) {
			return n, true
		}
	case float32:
		f := float64(n)
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint64:
		return float64(n), true
	}
	return fallback, false
}

func settingStringSlice(ctx sdk.Context, key string) ([]string, bool) {
	if Setting == nil {
		return nil, false
	}
	v := Setting(ctx, key)
	if v == nil {
		return nil, false
	}
	switch arr := v.(type) {
	case []string:
		out := make([]string, len(arr))
		copy(out, arr)
		return out, true
	case []any:
		out := make([]string, 0, len(arr))
		for _, el := range arr {
			if s, ok := el.(string); ok {
				out = append(out, s)
			}
		}
		return out, true
	}
	return nil, false
}

var (
	chromeMu          sync.Mutex
	chromeSessions    = map[string]*chromeState{}
	endedSessions     = map[string]struct{}{}
	endedOrder        []string
	surfaceUnsubFn    func()
	surfaceListenerMu sync.Mutex
)

const maxEndedSessionTombstones = 4096

func sessionKeyFromCtx(ctx sdk.Context) string {
	var zero sdk.Context
	if ctx == zero {
		return ""
	}
	if id, err := ctx.GetSessionID(); err == nil && id != "" {
		return id
	}
	return ""
}

// beginChromeSession marks ctx's session live (clearing any prior tombstone
// from a reload or resume) and installs a fresh chromeState for it.
// Called first thing in OnSessionStart so a reloaded/resumed session with the
// same ID gets fresh header, footer, status line, and card invalidation.
func beginChromeSession(ctx sdk.Context) *chromeState {
	key := sessionKeyFromCtx(ctx)
	if key == "" {
		return nil
	}
	chromeMu.Lock()
	if _, wasEnded := endedSessions[key]; wasEnded {
		delete(endedSessions, key)
		for i, id := range endedOrder {
			if id == key {
				endedOrder = append(endedOrder[:i], endedOrder[i+1:]...)
				break
			}
		}
	}
	prev := chromeSessions[key]
	st := newChromeState()
	chromeSessions[key] = st
	chromeMu.Unlock()
	if prev != nil {
		prev.close()
	}
	return st
}

// chromeSession returns the per-session state for ctx, or nil when the session
// ID cannot be resolved or has already ended via lifecycle.End (never creating
// a shared default or resurrecting a dead session on a late event/render).
func chromeSession(ctx sdk.Context) *chromeState {
	key := sessionKeyFromCtx(ctx)
	if key == "" {
		return nil
	}
	chromeMu.Lock()
	defer chromeMu.Unlock()
	if _, ended := endedSessions[key]; ended {
		return nil
	}
	st, ok := chromeSessions[key]
	if !ok {
		st = newChromeState()
		chromeSessions[key] = st
	}
	return st
}

// ensureSurfaceListener registers one package-level surface.OnChange handler
// that broadcasts surface flips only to currently live sessions in chromeSessions.
func ensureSurfaceListener() {
	surfaceListenerMu.Lock()
	if surfaceUnsubFn != nil {
		surfaceListenerMu.Unlock()
		return
	}
	surfaceUnsubFn = surface.OnChange(handleSurfaceChange)
	surfaceListenerMu.Unlock()
}

// resetSurfaceListener re-subscribes after tests call surface.ResetForTests().
func resetSurfaceListener() {
	surfaceListenerMu.Lock()
	if surfaceUnsubFn != nil {
		surfaceUnsubFn()
		surfaceUnsubFn = nil
	}
	surfaceUnsubFn = surface.OnChange(handleSurfaceChange)
	surfaceListenerMu.Unlock()
}

func handleSurfaceChange(native bool) {
	chromeMu.Lock()
	live := make([]*chromeState, 0, len(chromeSessions))
	for _, st := range chromeSessions {
		live = append(live, st)
	}
	chromeMu.Unlock()

	for _, st := range live {
		st.onSurfaceChange(native)
	}
}

func releaseChromeSession(sessionID string) {
	if sessionID == "" {
		return
	}
	chromeMu.Lock()
	st := chromeSessions[sessionID]
	delete(chromeSessions, sessionID)
	if _, already := endedSessions[sessionID]; !already {
		endedSessions[sessionID] = struct{}{}
		endedOrder = append(endedOrder, sessionID)
		if len(endedOrder) > maxEndedSessionTombstones {
			evict := endedOrder[0]
			endedOrder = endedOrder[1:]
			delete(endedSessions, evict)
		}
	}
	chromeMu.Unlock()
	if st != nil {
		st.close()
	}
}

// ═══════════════════════════════════════════════════════════════════════════
// Welcome header
// upstream: packages/tui/src/prompt/welcome.ts, packages/tui/src/prompt/tips.txt
// ═══════════════════════════════════════════════════════════════════════════

// ompWordmark is omp's half-block wordmark placed beside the mashup logo (welcome.ts:445).
var ompWordmark = []string{
	"▄▀▀▄ █▀▄▀▄ █▀▀▄",
	"▀▄▄▀ █ █ █ █▄▄▀",
	"           █",
}

const (
	welcomeLogoWidth     = brand.CanvasWidth // 24 cells (24×22 pixel mashup in half blocks -> 11 rows)
	welcomeLogoRows      = brand.CanvasHeight / 2
	welcomeWordmarkWidth = 15
	welcomeLockupGap     = 4
	welcomeTipMeasure    = 72
	welcomeTipMinCols    = 50
)

// welcomeTips holds omp's non-Tern tips from packages/tui/src/prompt/tips.txt,
// filtered strictly to commands, CLI features, and shortcuts that exist in
// oh-my-pig (unported commands like /shake, /omfg, /collab, /join,
// /usage reset, and omp CLI subcommands like `omp stats`, `omp cleanse`,
// or `omp auth-broker` are omitted). Key placeholders `{key:...}` and
// `{tap:...}` are expanded at render time through expandTipKeys
// (upstream: prompt/welcome.ts:109-119).
var welcomeTips = []string{
	`Tired of typing "keep going"? Just send a '.'`,
	`Type / at the start of your prompt to browse every command`,
	`Start your prompt with ! to run it as bash — !! runs it without adding the output to context`,
	`You can /btw to ask a side question`,
	`Use /tan to fork the current conversation into a background agent`,
	`With default keybindings, {key:ctrl+d} deletes the character under the cursor instead of quitting your draft — see /hotkeys for your exit key`,
	`Try task isolation to create CoW worktrees`,
	`Need a cheap nested model call? Use completion(x...). Have a big batch of tasks? Ask the agent to use it!`,
	`Drop the word ultrathink in your message for harder multi-step reasoning`,
	`Agent overthinking? Say chillax — on models with per-message effort, thinking drops to the lowest level, even mid-turn`,
	`Say orchestrate in your message to drive a multi-phase task with parallel subagents`,
	`Say workflowz in your message to drive the task with parallel subagents in eval`,
	`Bulk data to classify or triage? Say jevify in your message — the eval kernel's judge() processes the batch and you read only what it flags`,
	`Use /switch to switch model, and {key:ctrl+p} to cycle models`,
	`Press {key:ctrl+r} to search your prompt history and reuse a past message`,
	`/force read pins the next turn to one specific tool when the model keeps reaching for the wrong one`,
	`/copy code grabs the last code block to your clipboard — /copy cmd grabs the last shell/python command`,
	`Turn on /advisor to attach a second model that reviews every turn and quietly injects advice`,
	`Try starting your prompt with a ->, and writing a list (1. Do X, 2. Do Y)`,
	`Press {key:shift+tab} to cycle through reasoning effort levels`,
	`Lint/type errors piling up? /cleanse hunts project diagnostics and fixes them with parallel subagents — {key:escape} cancels`,
}

// expandTipKeys expands omp's `{key:...}` and `{tap:...}` placeholders using
// platform-aware unicode keycap glyphs (`⌃D` on macOS, `Ctrl+D` elsewhere;
// `⇧⇥`, `⎋`, `←←`).
// upstream: packages/tui/src/prompt/welcome.ts:109-119,
//
//	packages/tui/src/key-hint-format.ts:41-137
func expandTipKeys(tip string, goos string) string {
	if !strings.Contains(tip, "{key:") && !strings.Contains(tip, "{tap:") {
		return tip
	}
	mac := goos == "darwin"
	var b strings.Builder
	for {
		kIdx := strings.Index(tip, "{key:")
		tIdx := strings.Index(tip, "{tap:")
		start := -1
		kind := ""
		switch {
		case kIdx >= 0 && (tIdx < 0 || kIdx < tIdx):
			start = kIdx
			kind = "key"
		case tIdx >= 0:
			start = tIdx
			kind = "tap"
		}
		if start < 0 {
			b.WriteString(tip)
			break
		}
		b.WriteString(tip[:start])
		prefixLen := len("{key:")
		rest := tip[start+prefixLen:]
		end := strings.IndexByte(rest, '}')
		if end < 0 {
			b.WriteString(tip[start:])
			break
		}
		formatted := formatKeyHintForOS(rest[:end], mac)
		if kind == "tap" {
			if hasASCIIAlnum(formatted) {
				b.WriteString(formatted + " " + formatted)
			} else {
				b.WriteString(formatted + formatted)
			}
		} else {
			b.WriteString(formatted)
		}
		tip = rest[end+1:]
	}
	return b.String()
}

func hasASCIIAlnum(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			return true
		}
	}
	return false
}

func formatKeyHintForOS(key string, mac bool) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(key)), "+")
	if len(parts) == 0 {
		return key
	}
	base := parts[len(parts)-1]
	mods := parts[:len(parts)-1]
	hasMod := func(name string) bool {
		for _, m := range mods {
			if m == name {
				return true
			}
		}
		return false
	}
	var b strings.Builder
	modOrder := []struct {
		name     string
		macGlyph string
		pcWord   string
	}{
		{"ctrl", "⌃", "Ctrl"},
		{"alt", "⌥", "Alt"},
		{"shift", "⇧", "⇧"},
		{"super", "⌘", "Super"},
	}
	for _, m := range modOrder {
		if !hasMod(m.name) {
			continue
		}
		if mac {
			b.WriteString(m.macGlyph)
		} else {
			b.WriteString(m.pcWord)
			if m.pcWord != "⇧" {
				b.WriteByte('+')
			}
		}
	}
	switch base {
	case "esc", "escape":
		b.WriteString("⎋")
	case "enter", "return":
		b.WriteString("⏎")
	case "tab":
		b.WriteString("⇥")
	case "space":
		b.WriteString("␣")
	case "backspace":
		b.WriteString("⌫")
	case "delete":
		b.WriteString("⌦")
	case "up":
		b.WriteString("↑")
	case "down":
		b.WriteString("↓")
	case "left":
		b.WriteString("←")
	case "right":
		b.WriteString("→")
	default:
		if len(base) == 1 {
			if len(mods) > 0 {
				b.WriteString(strings.ToUpper(base))
			} else {
				b.WriteString(base)
			}
		} else if len(base) > 0 {
			b.WriteString(strings.ToUpper(base[:1]) + base[1:])
		}
	}
	return b.String()
}

// noColorActive reports whether the NO_COLOR convention (non-empty NO_COLOR
func noColorActive() bool {
	return os.Getenv("NO_COLOR") != ""
}

// welcomeAnsiRGB formats a foreground (isBg=false) or background (isBg=true) SGR
// sequence for an RGB triplet in truecolor or xterm-256 mode using PiG SDK's
// tui colour conversion (matching PiG's coding/piglogin/head.go HeadLines).
func welcomeAnsiRGB(r, g, b uint8, isBg, trueColor bool) string {
	mode := tui.TerminalColorModeTrueColor
	if !trueColor {
		mode = tui.TerminalColorMode256
	}
	c := tui.RgbColorValue{R: float64(r), G: float64(g), B: float64(b)}
	if isBg {
		return tui.BackgroundAnsi(c, mode)
	}
	return tui.ForegroundAnsi(c, mode)
}

// ompGradientStops and ompGradientRamp256 mirror omp's diagonal welcome-logo
// gradient (`packages/tui/src/prompt/welcome.ts:464-471`):
// magenta #F84FCC → purple #9362F4 → cyan #00DBE4.
var ompGradientStops = [3][3]float64{
	{248, 79, 204}, // #F84FCC
	{147, 98, 244}, // #9362F4
	{0, 219, 228},  // #00DBE4
}

var ompGradientRamp256 = [7]int{206, 170, 134, 99, 69, 74, 44}

// ompPiGradientSGR returns the foreground (isBg=false) or background (isBg=true)
// SGR escape for a π pixel at (x, y) on the 24×22 mashup canvas using omp's
// diagonal magenta → purple → cyan gradient.
func ompPiGradientSGR(x, y int, isBg, trueColor bool) string {
	t := (float64(x)/float64(brand.CanvasWidth-1) + float64(y)/float64(brand.CanvasHeight-1)) / 2.0
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	if trueColor {
		seg := t * float64(len(ompGradientStops)-1)
		i := int(math.Floor(seg))
		if i > len(ompGradientStops)-2 {
			i = len(ompGradientStops) - 2
		}
		f := seg - float64(i)
		a, b := ompGradientStops[i], ompGradientStops[i+1]
		r := uint8(math.Round(a[0] + (b[0]-a[0])*f))
		g := uint8(math.Round(a[1] + (b[1]-a[1])*f))
		bl := uint8(math.Round(a[2] + (b[2]-a[2])*f))
		if isBg {
			return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r, g, bl)
		}
		return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, bl)
	}
	idx := int(math.Floor(t*float64(len(ompGradientRamp256)-1) + 0.5))
	if idx < 0 {
		idx = 0
	} else if idx >= len(ompGradientRamp256) {
		idx = len(ompGradientRamp256) - 1
	}
	if isBg {
		return fmt.Sprintf("\x1b[48;5;%dm", ompGradientRamp256[idx])
	}
	return fmt.Sprintf("\x1b[38;5;%dm", ompGradientRamp256[idx])
}

// mashupLogoHalfBlocks renders oh-my-pig's 24×22 pixel-art mashup (Candidate 3)
// as 11 rows of 24 terminal cells using Unicode half-block characters (`▀`, `▄`, `█`)
// so two art-pixel rows pack into each terminal row.
//
// Colours:
//   - Pig head: PiG's default green sprite palette (`pig-default`: outline/pupils
//     #18151d, body/inner-ear #48a381, highlight #64be9e, snout #32775e,
//     blush #82dbba, eye whites #fefefe), foreground = upper pixel and
//     background = lower pixel on each half-block cell.
//   - π gate: omp's diagonal magenta → purple → cyan gradient
//     (`#F84FCC` → `#9362F4` → `#00DBE4` in truecolor, xterm-256 ramp
//     `206, 170, 134, 99, 69, 74, 44` in 256-color mode).
//   - Truecolor terminals emit 24-bit SGR (38;2 / 48;2); 256-color terminals
//     (and 16-color terminals, which PiG's UITheme reports as "256color") map
//     pig pixels through PiG SDK's tui.ForegroundAnsi/BackgroundAnsi xterm-256
//     quantiser and π pixels through omp's 256-color gradient ramp (38;5 / 48;5);
//     when NO_COLOR is set (noColor=true), the same half-block silhouette is
//     drawn with no SGR colour sequences at all.
//
// Transparent pixels leave the terminal background untouched; each coloured cell
// resets cleanly.
func mashupLogoHalfBlocks(head brand.Head, piHex string, trueColor, noColor bool) []string {
	pixels := brand.Compose(head, piHex)
	var grid [brand.CanvasHeight][brand.CanvasWidth]string
	for _, p := range pixels {
		grid[p.Y][p.X] = p.Color
	}
	isPiPixel := func(c string) bool {
		return c == piHex || c == brand.PiDarkHex || c == brand.PiLightHex || c == brand.PiColorToken
	}
	pixelSGR := func(c string, x, y int, isBg bool) string {
		if isPiPixel(c) {
			return ompPiGradientSGR(x, y, isBg, trueColor)
		}
		r, g, bl, _ := brand.ParseHexRGB(c)
		return welcomeAnsiRGB(r, g, bl, isBg, trueColor)
	}
	rows := make([]string, welcomeLogoRows)
	for row := range welcomeLogoRows {
		topY := row * 2
		botY := topY + 1
		var b strings.Builder
		for x := range brand.CanvasWidth {
			tc := grid[topY][x]
			bc := grid[botY][x]
			if noColor {
				switch {
				case tc == "" && bc == "":
					b.WriteByte(' ')
				case tc != "" && bc == "":
					b.WriteRune('▀')
				case tc == "" && bc != "":
					b.WriteRune('▄')
				default:
					b.WriteRune('█')
				}
				continue
			}
			switch {
			case tc == "" && bc == "":
				b.WriteByte(' ')
			case tc != "" && bc == "":
				b.WriteString(pixelSGR(tc, x, topY, false))
				b.WriteRune('▀')
				b.WriteString("\x1b[0m")
			case tc == "" && bc != "":
				b.WriteString(pixelSGR(bc, x, botY, false))
				b.WriteRune('▄')
				b.WriteString("\x1b[0m")
			case tc == bc && !isPiPixel(tc):
				b.WriteString(pixelSGR(tc, x, topY, false))
				b.WriteRune('█')
				b.WriteString("\x1b[0m")
			default:
				topFG := pixelSGR(tc, x, topY, false)
				botFG := pixelSGR(bc, x, botY, false)
				if topFG == botFG {
					b.WriteString(topFG)
					b.WriteRune('█')
					b.WriteString("\x1b[0m")
				} else {
					b.WriteString(topFG)
					b.WriteString(pixelSGR(bc, x, botY, true))
					b.WriteRune('▀')
					b.WriteString("\x1b[0m")
				}
			}
		}
		rows[row] = b.String()
	}
	return rows
}

// RenderWelcomeLines builds oh-my-pig's centered welcome banner (Candidate-3
// half-block π-plus-pig mashup + wordmark + version + wrapped tip at 72 cols)
// with every row guaranteed <= width.
// upstream: packages/tui/src/prompt/welcome.ts WelcomeComponent.#renderLines
func RenderWelcomeLines(theme sdk.UITheme, version string, width int, tipIndex int) []string {
	noColor := noColorActive()
	p := paletteFromTheme(theme)
	if width <= 0 {
		return nil
	}
	room := width - 2
	if room < 4 {
		return nil
	}
	if version == "" {
		version = PigletVersion
	}
	if version != "" && !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	styledVersion := version
	if !noColor {
		styledVersion = p.fg("dim", version)
	}
	lockupWidth := welcomeLogoWidth + welcomeLockupGap + max(welcomeWordmarkWidth, tui.VisibleWidth(styledVersion))

	trueColor := theme.GetColorMode() != "256color"
	piHex := brand.PiDarkHex
	if theme.Appearance() == "light" {
		piHex = brand.PiLightHex
	}
	styledLogo := mashupLogoHalfBlocks(brand.DefaultHead(), piHex, trueColor, noColor)

	var art []string
	switch {
	case room >= lockupWidth:
		// Vertically centre the 4-row wordmark+version block (3 wordmark rows + 1 version row)
		// beside the 11-row half-block mashup on rows 3..6 (centred alongside the pig + bar).
		beside := make([]string, welcomeLogoRows)
		if noColor {
			beside[3] = ompWordmark[0]
			beside[4] = ompWordmark[1]
			beside[5] = ompWordmark[2]
			beside[6] = styledVersion
		} else {
			beside[3] = p.bold(p.fg("text", ompWordmark[0]))
			beside[4] = p.bold(p.fg("text", ompWordmark[1]))
			beside[5] = p.bold(p.fg("text", ompWordmark[2]))
			beside[6] = styledVersion
		}
		gap := strings.Repeat(" ", welcomeLockupGap)
		for i, row := range styledLogo {
			if beside[i] != "" {
				art = append(art, row+gap+beside[i])
			} else {
				art = append(art, row)
			}
		}
	case room >= welcomeLogoWidth:
		art = styledLogo
	}

	lines := centerLines(art, width)
	if width >= welcomeTipMinCols && len(welcomeTips) > 0 {
		tip := expandTipKeys(welcomeTips[absMod(tipIndex, len(welcomeTips))], runtime.GOOS)
		measure := min(welcomeTipMeasure, max(10, room))
		tipLine := "Tip: " + tip
		if !noColor {
			tipLine = "\x1b[3m" + p.fg("customMessageLabel", "Tip: ") + p.fg("muted", tip) + "\x1b[23m"
		}
		wrapped := wrapAnsi(tipLine, measure)
		lines = append(lines, "")
		for _, wline := range wrapped {
			lines = append(lines, centerLines([]string{wline}, width)...)
		}
	}
	return clampRows(lines, width)
}

func centerLines(lines []string, width int) []string {
	if len(lines) == 0 || width <= 0 {
		return nil
	}
	widest := 0
	for _, l := range lines {
		if w := tui.VisibleWidth(l); w > widest {
			widest = w
		}
	}
	indent := strings.Repeat(" ", max(0, (width-widest)/2))
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = clampRow(indent+l, width)
	}
	return out
}

func absMod(a, m int) int {
	r := a % m
	if r < 0 {
		r += m
	}
	return r
}

// ═══════════════════════════════════════════════════════════════════════════
// Status line (footer)
// upstream: packages/tui/src/status-line/{presets,segments,component}.ts
// ═══════════════════════════════════════════════════════════════════════════

// StatusLineData holds all cached inputs needed to render omp's default status line
// without making any host IPC calls inside the render callback.
// StatusQuotaWindow holds one quota window's percent and optional reset countdown.
type StatusQuotaWindow struct {
	Percent float64
	Reset   *int // minutes for 5h/1d, hours for 7d/mo
}

// StatusLimitedAccounts describes rate-limited provider accounts.
type StatusLimitedAccounts struct {
	Count        int
	Total        int
	ResetMinutes *int
}

// StatusResetCredits describes banked/redeemable reset credits.
type StatusResetCredits struct {
	BankedCount       int
	RedeemableCount   int
	ExpiryHours       *int
	ExpiringCount     int
	ExpiringTier      string // "imminent" | "soon" | ""
	Expired           bool
	UnavailableReason string
}

// StatusQuota holds provider quota windows for the `usage` segment.
type StatusQuota struct {
	Tier            string
	FiveHour        *StatusQuotaWindow
	Daily           *StatusQuotaWindow
	SevenDay        *StatusQuotaWindow
	Monthly         *StatusQuotaWindow
	LimitedAccounts *StatusLimitedAccounts
	ResetCredits    *StatusResetCredits
}

// StatusVim holds modal vim state for the `vim` segment.
type StatusVim struct {
	Mode          string // "insert" | "normal" | "visual" | "visual-line" | "replace"
	Display       string // "text" | "icon" | "none"
	SelectedLines int
	Pending       string
}

// StatusGoal holds structured Goal mode state for the `mode` segment.
type StatusGoal struct {
	Enabled     bool
	Paused      bool
	Status      string // "active" | "paused" | "complete" | "budget-limited" | "dropped"
	ShowBudget  bool
	TokensUsed  *int
	TokenBudget *int
}

// StatusLoop holds structured Loop mode state for the `mode` segment.
type StatusLoop struct {
	State          string // "running" | "paused" | "waiting" | ...
	IterRemaining  int
	IterInitial    int
	Deadline       time.Time
	ConditionCmd   string
	ConditionUntil bool
}

// StatusLineData holds all cached inputs needed to render omp's status line
// without making any host IPC calls inside the render callback.
type StatusLineData struct {
	// Preset & chrome options
	Preset               string   // "default" | "minimal" | "compact" | "full" | "nerd" | "ascii" | "custom"
	LeftSegments         []string // optional override
	RightSegments        []string // optional override
	Separator            string   // "powerline" | "powerline-thin" | "slash" | "pipe" | "block" | "none" | "ascii"
	SymbolPreset         string   // "unicode" | "nerd" | "ascii"
	Transparent          bool
	Faint                bool // true when viewing a focused subagent
	Hyperlinks           bool // enable OSC 8 file:// & PR URL links
	DisableSessionAccent bool
	ShowHookStatus       *bool // nil = true

	// Model & thinking
	ModelID              string
	ModelName            string
	ModelProvider        string
	ModelDisplay         string // "short" | "id" | "full"
	ModelShowProvider    bool
	ModelMaxLength       int
	ModelShowThinking    *bool
	ModelReasoning       bool
	ModelHasVision       bool
	ThinkingLevel        string
	AutoThinking         bool
	AutoResolvedLevel    string
	CompactThinkingLevel *bool  // nil = omp default true (statusLine.compactThinkingLevel)
	AdvisorStatus        string // "idle" | "running" | "error" | "quota_exhausted"
	AdvisorYielded       bool
	FastTier             string // "fast" | "ultrafast"
	SlowModeLabel        string

	// Context & compaction
	ContextLineMode     string // "embedded" | "annotated" | "bar" | "off"
	AutoCompactDisabled bool
	ShowAutoCompactIcon bool
	SpeculationState    string // "idle" | "running" | "ready"
	Compactions         int
	ContextTokens       *int
	ContextWindow       int
	ContextPercent      *float64

	// Draft is the mode of the draft in the editor, when it has one: the
	// status line shows it in the brand's place. nil for a prompt draft.
	Draft *StatusDraftMode

	// Mode
	ModeLabel   string
	ModePrewalk bool
	ModeVibe    bool
	ModePrecise bool
	GoalState   *StatusGoal
	LoopState   *StatusLoop

	// Path & Git & PR
	Cwd              string
	PathMaxLength    int
	PathAbbreviate   *bool
	PathStripWork    *bool
	WorktreeProject  string
	WorktreeName     string
	ActiveRepoRoot   string
	GitBranch        string
	GitStaged        int
	GitUnstaged      int
	GitUntracked     int
	GitShowBranch    *bool
	GitShowStaged    *bool
	GitShowUnstaged  *bool
	GitShowUntracked *bool
	PRNumber         int
	PRURL            string

	// Session, host, time, tokens, cache, cost
	SessionID        string
	SessionName      string
	SessionPinned    bool
	Hostname         string
	Profile          string
	FocusedAgentID   string
	AwaitingAnswer   bool
	ActiveMs         int64
	TimeFormat       string // "24h" | "12h"
	TimeShowSeconds  *bool
	TokensIn         int
	TokensOut        int
	TokensCacheRead  int
	TokensCacheWrite int
	TokensOrchIn     int
	TokensOrchOut    int
	TokensPerSecond  float64
	PromptCacheState string // "warm" | "cold" | ""
	EstimatedCost    float64
	SubagentCost     float64
	UsingSub         bool
	PricingPeriod    string // "peak" | "off-peak" | ""
	PremiumRequests  float64
	AIUCredits       float64
	ForkBaselineCost float64
	ForkBaselineAIU  float64
	AdvisorCost      float64
	AdvisorSub       bool

	// Subagents, jobs, hooks, quota, collab, stream, vim, tree
	Subagents          int
	JobsCount          int
	JobGlanceText      string
	JobGlanceSpark     []float64
	HookStatuses       []string
	Quota              *StatusQuota
	CollabRole         string // "host" | "guest"
	CollabParticipants int
	StreamLive         bool
	StreamViewers      int
	Recording          bool
	Vim                *StatusVim
	TreeBranchIndex    int
	TreeBranchCount    int
	TreeAhead          int

	// Working & retry state
	Working           bool
	WorkingMessage    string
	WorkingStartedAt  time.Time
	SpinnerGlyph      string
	RetryAttempt      int
	RetryMaxAttempts  int
	RetryReason       string
	RetryDeadline     time.Time
	RetryTotalSeconds int
	PinnedError       string
	OmitTopBand       bool
	ShowRetryHint     bool
	ReduceMotion      bool
	Now               time.Time // optional clock override for deterministic tests
}

// getProjectDirDisplay mirrors packages/tui/src/status-line/segments.ts:137-201:
// classifies scratch directories (/tmp, /var/tmp, $TMPDIR, ~/tmp) and strips
// standard work roots (~/Projects, ~/repos, /work).
func getProjectDirDisplay(projectDir string) (scratch bool, displayPath string) {
	if projectDir == "" {
		return false, ""
	}
	clean := filepath.Clean(dirs.StandardizeMacOSPath(projectDir))
	home, _ := os.UserHomeDir()
	scratchRoots := []string{os.TempDir(), dirs.StandardizeMacOSPath(os.TempDir())}
	if home != "" {
		scratchRoots = append(scratchRoots, filepath.Join(home, "tmp"))
	}
	if runtime.GOOS == "windows" {
		if t := os.Getenv("TEMP"); t != "" {
			scratchRoots = append(scratchRoots, t)
		}
		if t := os.Getenv("TMP"); t != "" {
			scratchRoots = append(scratchRoots, t)
		}
		if sr := os.Getenv("SystemRoot"); sr != "" {
			scratchRoots = append(scratchRoots, filepath.Join(sr, "Temp"))
		}
	} else {
		scratchRoots = append(scratchRoots, "/tmp", "/var/tmp")
		if runtime.GOOS == "darwin" {
			scratchRoots = append(scratchRoots, "/private/tmp", "/private/var/tmp")
		}
	}
	for _, root := range scratchRoots {
		if rel, ok := relWithinRoot(root, clean); ok {
			if rel == "" {
				return true, clean
			}
			return true, filepath.ToSlash(rel)
		}
	}
	workRoots := []string{"/work"}
	if home != "" {
		workRoots = append([]string{filepath.Join(home, "Projects"), filepath.Join(home, "repos")}, workRoots...)
	}
	for _, root := range workRoots {
		if rel, ok := relWithinRoot(root, clean); ok && rel != "" {
			return false, filepath.ToSlash(rel)
		}
	}
	return false, clean
}

func relWithinRoot(root, target string) (string, bool) {
	if root == "" {
		return "", false
	}
	cr := filepath.Clean(root)
	ct := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		if strings.EqualFold(cr, ct) {
			return "", true
		}
		prefix := cr
		if !strings.HasSuffix(prefix, string(filepath.Separator)) {
			prefix += string(filepath.Separator)
		}
		if len(ct) >= len(prefix) && strings.EqualFold(ct[:len(prefix)], prefix) {
			return ct[len(prefix):], true
		}
		return "", false
	}
	if cr == ct {
		return "", true
	}
	prefix := cr
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if strings.HasPrefix(ct, prefix) {
		return ct[len(prefix):], true
	}
	return "", false
}

// formatContextUsage mirrors packages/tui/src/chrome/context-thresholds.ts:83-93:
// `<percent.1f>%/<window>` when window > 0, or `<tokens>/?` when unknown.
func formatContextUsage(pct *float64, window int, tokens *int) string {
	if window <= 0 {
		used := 0
		if tokens != nil {
			used = *tokens
		}
		return fmt.Sprintf("%s/?", formatNumber(used))
	}
	if pct == nil {
		return formatNumber(window)
	}
	return fmt.Sprintf("%.1f%%/%s", *pct, formatNumber(window))
}

// contextUsageColor mirrors packages/tui/src/chrome/context-thresholds.ts:31-56,108-119.
func contextUsageColor(pct float64, window int) string {
	reaches := func(pctThresh float64, tokThresh int) bool {
		if pct <= 0 || math.IsNaN(pct) {
			return false
		}
		if window <= 0 {
			return pct >= pctThresh
		}
		tokPct := (float64(tokThresh) / float64(window)) * 100.0
		return pct >= math.Min(pctThresh, tokPct)
	}
	switch {
	case reaches(90, 500_000):
		return "error"
	case reaches(70, 270_000):
		return "thinkingHigh"
	case reaches(50, 150_000):
		return "warning"
	default:
		return "muted"
	}
}

// formatThinkingDisplay mirrors packages/tui/src/theme/symbols.ts UNICODE_SYMBOLS thinking.*.
func formatThinkingDisplay(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "off":
		return unicodeSymbols.statusDisabled + " off"
	case "minimal":
		return unicodeSymbols.thinkingMinimal
	case "low":
		return unicodeSymbols.thinkingLow
	case "medium":
		return unicodeSymbols.thinkingMedium
	case "high":
		return unicodeSymbols.thinkingHigh
	case "xhigh":
		return unicodeSymbols.thinkingXhigh
	case "max":
		return unicodeSymbols.thinkingMax
	case "auto":
		return unicodeSymbols.thinkingAutoPending + " auto"
	default:
		return sanitizeDisplayText(level)
	}
}

// leadingGlyph returns the leading glyph of a thinking-level display string
// (e.g. "◑ med" -> "◑", "⦸ off" -> "⦸").
// upstream: packages/tui/src/status-line/segments.ts:102-105
func leadingGlyph(display string) string {
	if sp := strings.IndexByte(display, ' '); sp >= 0 {
		return display[:sp]
	}
	return display
}

func formatPathSegment(p palette, cwd string, maxLen int) string {
	scratch, displayPath := getProjectDirDisplay(cwd)
	pwd := clampLeftPath(shortenPath(displayPath), maxLen)
	icon := unicodeSymbols.iconFolder
	if scratch {
		icon = unicodeSymbols.iconScratchFolder
	}
	tok := "statusLinePath"
	if p.fgAnsi(tok) == "" {
		tok = "muted"
	}
	return p.fg(tok, icon+" "+sanitizeDisplayText(pwd))
}

// buildStatusLineLeftSegments builds omp's default preset left segments in order.
// When includeContext is false (embedded gauge mode), the standalone context_pct
// segment is omitted because the gauge carries the percentage and window label.
// upstream: packages/tui/src/status-line/segments.ts:207-413, presets.ts:5-14
func buildStatusLineLeftSegments(p palette, d StatusLineData, includeContext bool) (parts []string, ids []string) {
	// 1. pi brand: idle `π` (dim); working `<spinner> <elapsed>` (accent). The
	// draft's mode takes its place.
	// upstream: packages/coding-agent/src/ui/status/segments.ts (piSeg)
	if d.Draft != nil {
		parts = append(parts, p.formatDraftMode(*d.Draft, activeSymbolsFor(d.SymbolPreset)))
	} else if d.Working {
		glyph := d.SpinnerGlyph
		if glyph == "" {
			glyph = ompActivitySpinnerFrames[0]
		}
		now := d.Now
		if now.IsZero() {
			now = time.Now()
		}
		var elapsed time.Duration
		if !d.WorkingStartedAt.IsZero() {
			elapsed = now.Sub(d.WorkingStartedAt)
		}
		parts = append(parts, p.sessionAccentFg(d.SessionName, "accent", glyph+" "+formatBrandTimer(elapsed)))
	} else {
		parts = append(parts, p.fg("dim", unicodeSymbols.iconOmp))
	}
	ids = append(ids, "pi")

	// 2. model (+ thinking level).
	// upstream: packages/tui/src/status-line/segments.ts:359-391,
	//           packages/coding-agent/src/modes/settings.ts:257-260
	modelName := sanitizeDisplayText(d.ModelName)
	if modelName == "" {
		modelName = "no-model"
	}
	thinkingDisplay := ""
	if d.ModelReasoning && d.ThinkingLevel != "" {
		thinkingDisplay = formatThinkingDisplay(d.ThinkingLevel)
	}
	compactThinking := true
	if d.CompactThinkingLevel != nil {
		compactThinking = *d.CompactThinkingLevel
	}
	compact := compactThinking && thinkingDisplay != ""
	modelIcon := unicodeSymbols.iconModel
	if compact {
		modelIcon = leadingGlyph(thinkingDisplay)
	}
	modelStr := modelIcon + " " + modelName
	if !compact && thinkingDisplay != "" {
		modelStr += unicodeSymbols.sepDot + thinkingDisplay
	}
	modelTok := "statusLineModel"
	if p.fgAnsi(modelTok) == "" {
		modelTok = "accent"
	}
	parts = append(parts, p.sessionAccentFg(d.SessionName, modelTok, modelStr))
	ids = append(ids, "model")
	// 3. mode (if active via extension status["mode"], formatted with omp's mode icons)
	// upstream: packages/tui/src/status-line/segments.ts:507-555
	if modeText, modeColor := formatModeSegment(d.ModeLabel); modeText != "" {
		parts = append(parts, p.fg(modeColor, modeText))
		ids = append(ids, "mode")
	}
	// 4. path (scratch detection + work-root stripping + ~ abbreviation + 40-char clamp)
	if d.Cwd != "" {
		parts = append(parts, formatPathSegment(p, d.Cwd, 40))
		ids = append(ids, "path")
	}

	// 5. git
	if br := flattenLine(d.GitBranch); br != "" {
		gitTok := "statusLineGitClean"
		if p.fgAnsi(gitTok) == "" {
			gitTok = "success"
		}
		parts = append(parts, p.fg(gitTok, unicodeSymbols.iconBranch+" "+br))
		ids = append(ids, "git")
	}

	// 6. pr
	if d.PRNumber > 0 {
		parts = append(parts, p.fg("accent", fmt.Sprintf("%s #%d", unicodeSymbols.iconPR, d.PRNumber)))
		ids = append(ids, "pr")
	}

	// 7. context_pct (omp formatContextUsage: one decimal `0.4%/128K`)
	if includeContext && (d.ContextWindow > 0 || d.ContextPercent != nil) {
		pctVal := 0.0
		if d.ContextPercent != nil {
			pctVal = *d.ContextPercent
		}
		ctxColor := contextUsageColor(pctVal, d.ContextWindow)
		ctxText := formatContextUsage(d.ContextPercent, d.ContextWindow, d.ContextTokens)
		parts = append(parts, unicodeSymbols.iconContext+" "+p.fg(ctxColor, ctxText))
		ids = append(ids, "context_pct")
	}

	// 8. cost / subscription indicator
	// upstream: packages/coding-agent/src/ui/status/segments.ts:476-495 (statusLineCost)
	if d.EstimatedCost > 0 || d.UsingSub {
		costTok := "statusLineCost"
		if p.fgAnsi(costTok) == "" {
			costTok = "muted"
		}
		if d.EstimatedCost > 0 {
			unit := "$"
			if d.UsingSub {
				unit = "S"
			}
			parts = append(parts, p.fg(costTok, fmt.Sprintf("%s%.2f", unit, d.EstimatedCost)))
		} else {
			parts = append(parts, p.fg(costTok, "(sub)"))
		}
		ids = append(ids, "cost")
	}
	return parts, ids
}

// RenderStatusLine draws omp's standalone status line (used when band composer
// is disabled or rendered standalone in tests) at width columns.
// Default preset (packages/tui/src/status-line/presets.ts:5-14):
//
//	left:  pi, vim, model, mode, collab, stream, path, git, pr, context_pct, cost
//	right: session_name
//	sep:   powerline-thin (`>` left, `<` right in unicode preset)
//
// Non-preset segments (such as `token_total` or arbitrary extension statuses)
// are NOT included in the default preset. Every row satisfies tui.VisibleWidth(row) <= width.
func RenderStatusLine(theme sdk.UITheme, d StatusLineData, width int) []string {
	p := paletteFromTheme(theme)
	if width <= 0 {
		return nil
	}
	spec := resolveStatusPreset(d)
	syms := activeSymbolsFor(d.SymbolPreset)
	segs := p.buildStatusSegmentsWithPriority(d, spec, syms, false, false)

	sepTok := "statusLineSep"
	if p.fgAnsi(sepTok) == "" {
		sepTok = "dim"
	}
	rawLeftSep, rawRightSep := resolvePlainSeparators(spec.Separator, syms)
	sepW := max(tui.VisibleWidth(rawLeftSep), tui.VisibleWidth(rawRightSep))

	leftSegs, rightSegs, leftW, rightW := layoutStatusSegments(segs, width, sepW, "both", 0, 0, nil)

	joinGroup := func(list []renderedSegment, sepGlyph string) string {
		if len(list) == 0 {
			return ""
		}
		texts := make([]string, len(list))
		for i, s := range list {
			texts[i] = s.text
		}
		if sepGlyph == "" {
			return " " + strings.Join(texts, "  ") + " "
		}
		return " " + strings.Join(texts, " "+p.fg(sepTok, sepGlyph)+" ") + " "
	}

	leftStr := joinGroup(leftSegs, rawLeftSep)
	rightStr := joinGroup(rightSegs, rawRightSep)
	var rows []string
	switch {
	case rightStr == "":
		rows = append(rows, truncateWidth(leftStr, width))
	case leftStr == "":
		pad := max(0, width-rightW)
		rows = append(rows, clampRow(strings.Repeat(" ", pad)+rightStr, width))
	case leftW+rightW+1 > width:
		rows = append(rows, truncateWidth(leftStr+" "+rightStr, width))
	default:
		gap := width - leftW - rightW
		rows = append(rows, clampRow(leftStr+strings.Repeat(" ", gap)+rightStr, width))
	}
	showHooks := d.ShowHookStatus == nil || *d.ShowHookStatus
	if showHooks {
		for _, h := range d.HookStatuses {
			if t := flattenLine(h); t != "" {
				rows = append(rows, clampRow(p.fg("dim", t), width))
			}
		}
	}
	return rows
}
func clampLeftPath(p string, maxLen int) string {
	runes := []rune(p)
	if len(runes) <= maxLen {
		return p
	}
	if maxLen <= 1 {
		return "…"
	}
	return "…" + string(runes[len(runes)-(maxLen-1):])
}

// ═══════════════════════════════════════════════════════════════════════════
// Working indicator & intent-only working messages
// upstream: packages/coding-agent/src/modes/interactive-mode.ts, event-controller.ts
// ═══════════════════════════════════════════════════════════════════════════

const defaultWorkingMessage = "Working…"

// chromeState caches session status-line data incrementally so the footer
// renderer callback makes ZERO host IPC calls per paint and survives
// cancellation of short-lived event handler contexts.
type chromeState struct {
	mu           sync.Mutex
	closed       bool
	sessionCtx   sdk.Context
	hasSession   bool
	chromeLoaded bool
	tipIndex     int
	version      string
	lastIntent   string

	// Per-session tool-card invalidators (keyed by card slot ID).
	nextCardID uint64
	cards      map[uint64]func()

	// Displaceable `todo` snapshot card tracking (upstream:
	// packages/coding-agent/src/modes/controllers/event-controller.ts:2376-2386,
	// packages/tui/src/chat/tool-execution.ts:119-128).
	// A later successful non-partial todo snapshot with `details.phases`
	// displaces the previous live todo card by marking it displaced and
	// invoking its `Invalidate` callback so it re-renders empty.
	activeTodoCardID    uint64
	displacedTodoCardID map[uint64]bool
	// Per-session subagent arrival slots for agent-identity foreground colors
	// (upstream: packages/tui/src/overlays/agent-identity.ts:146-183).
	agentSlots map[string]int
	// using sessionCtx whenever cached StatusLineData changes).
	footerRepaintQueued  bool
	footerRepaintRunning bool
	bandOrderDirty       bool
	// Lightweight working-turn ticker that advances the active brand spinner
	// glyph and elapsed seconds while `data.Working` is true; stopped on
	// `endTurn()` and `close()`.
	workingTickStop chan struct{}

	// Cached status-line snapshot + incremental cost accounting
	data              StatusLineData
	inCostPer1M       float64
	outCostPer1M      float64
	cacheReadPer1M    float64
	cacheWritePer1M   float64
	countedUsageEntry int

	// Per-turn usage & live composer metadata (Wave 7 surface publishers)
	modelProvider      string
	modelID            string
	modelWindow        int
	modelHasVision     bool
	modelPremiumMult   float64
	turnSeq            int
	turnStartedAt      time.Time
	turnInput          int
	turnOutput         int
	turnCacheRead      int
	turnCacheWrite     int
	turnCost           float64
	turnHasUsage       bool
	turnPremiumCounted bool
	premiumRequests    float64
	advisorCost        float64
	advisorSub         bool
	lastTokPerSec      float64

	// Auto-titling state (first non-trivial prompt -> background Complete call)
	titleInput    string
	titleTried    bool
	titleInFlight bool

	// Live PR lookup state (git/gh background refresh)
	prFetchedAt time.Time
	prInFlight  bool
	prBranch    string

	// Retry hint visibility after a failed turn (cleared on next turn)
	showRetryHint bool

	// Live stream activity timestamp
	lastStreamAt time.Time

	// Terminal title state
	titleSpinnerFrame int
	lastTerminalTitle string
}

func newChromeState() *chromeState {
	return &chromeState{
		tipIndex:   int(math.Abs(float64(time.Now().UnixNano() % int64(len(welcomeTips))))),
		version:    PigletVersion,
		cards:      map[uint64]func(){},
		agentSlots: map[string]int{},
	}
}

func (s *chromeState) stopWorkingTickerLocked() {
	if s.workingTickStop != nil {
		close(s.workingTickStop)
		s.workingTickStop = nil
	}
}

func (s *chromeState) close() {
	s.mu.Lock()
	s.closed = true
	s.hasSession = false
	s.chromeLoaded = false
	s.cards = nil
	s.activeTodoCardID = 0
	s.displacedTodoCardID = nil
	s.agentSlots = nil
	s.footerRepaintQueued = false
	s.stopWorkingTickerLocked()
	s.mu.Unlock()
}

// agentSlot returns a stable per-session arrival slot for subagent id
// (upstream: packages/tui/src/overlays/agent-identity.ts:162-177).
func (s *chromeState) agentSlot(agentID string) int {
	if s == nil || agentID == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agentSlots == nil {
		s.agentSlots = map[string]int{}
	}
	if slot, ok := s.agentSlots[agentID]; ok {
		return slot
	}
	slot := len(s.agentSlots)
	s.agentSlots[agentID] = slot
	return slot
}

func (s *chromeState) trackCardInvalidate(rc sdk.ToolRenderContext) uint64 {
	if s == nil || rc.State == nil {
		return 0
	}
	if existing, ok := rc.State["ansiInvID"].(uint64); ok && existing != 0 {
		if rc.Invalidate != nil {
			s.mu.Lock()
			if !s.closed {
				if s.cards == nil {
					s.cards = map[uint64]func(){}
				}
				s.cards[existing] = rc.Invalidate
			}
			s.mu.Unlock()
		}
		return existing
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0
	}
	if s.cards == nil {
		s.cards = map[uint64]func(){}
	}
	s.nextCardID++
	id := s.nextCardID
	if rc.Invalidate != nil {
		s.cards[id] = rc.Invalidate
	}
	s.mu.Unlock()
	rc.State["ansiInvID"] = id
	return id
}

// recordTodoSnapshot registers a completed successful todo snapshot card
// (`!isError && !isPartial && details.phases != nil`) and displaces any
// earlier live todo snapshot card in this session by invalidating it so it
// re-renders empty (upstream: event-controller.ts:2376-2386,
// tool-execution.ts:119-128). Returns whether cardID itself is displaced.
func (s *chromeState) recordTodoSnapshot(cardID uint64, displaceable bool) bool {
	if s == nil || cardID == 0 {
		return false
	}
	var prevInv func()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	if s.displacedTodoCardID[cardID] {
		s.mu.Unlock()
		return true
	}
	if displaceable && s.activeTodoCardID != cardID {
		if prev := s.activeTodoCardID; prev != 0 {
			if s.displacedTodoCardID == nil {
				s.displacedTodoCardID = map[uint64]bool{}
			}
			s.displacedTodoCardID[prev] = true
			prevInv = s.cards[prev]
		}
		s.activeTodoCardID = cardID
	}
	s.mu.Unlock()
	if prevInv != nil {
		prevInv()
	}
	return false
}

func (s *chromeState) isTodoDisplaced(cardID uint64) bool {
	if s == nil || cardID == 0 {
		return false
	}
	s.mu.Lock()
	displaced := s.displacedTodoCardID[cardID]
	s.mu.Unlock()
	return displaced
}
func (s *chromeState) onSurfaceChange(native bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	c := s.sessionCtx
	hasSess := s.hasSession
	wasLoaded := s.chromeLoaded
	pinnedErr := s.data.PinnedError
	fns := make([]func(), 0, len(s.cards))
	for _, fn := range s.cards {
		fns = append(fns, fn)
	}
	if native {
		s.stopWorkingTickerLocked()
		if wasLoaded {
			s.chromeLoaded = false
		}
	}
	s.mu.Unlock()

	if hasSess {
		if native {
			if wasLoaded {
				_ = c.SetHeaderRenderer(nil)
				_ = c.SetFooterRenderer(nil)
				_ = c.SetWidgetRenderer(statusBandWidgetKey, nil)
				_ = c.SetEditorComponent(nil)
				c.SetWorkingVisible(true)
			}
			if pinnedErr != "" {
				s.syncNativeErrorBanner(c, pinnedErr)
			}
		} else {
			_ = c.SetWidget(nativeErrorBannerWidgetKey, nil)
			s.installTerminalHeaderFooter(c)
		}
	}
	for _, fn := range fns {
		fn()
	}
}

// syncNativeErrorBanner publishes or clears the structured `omp-error-banner`
// above-editor widget on the native Tern surface (`omp.errorBanner` kit.View).
// No-op when surface.Native() is false.
func (s *chromeState) syncNativeErrorBanner(ctx sdk.Context, pinnedErr string) {
	if !surface.Native() || !ctx.HasUI() {
		return
	}
	if view, ok := BuildNativeErrorBannerView(pinnedErr); ok {
		_ = ctx.SetWidget(nativeErrorBannerWidgetKey, view)
		return
	}
	_ = ctx.SetWidget(nativeErrorBannerWidgetKey, nil)
}

// formatModeSegment turns extension status["mode"] labels (set by
// internal/modes/state.go: "PLAN", "PLAN (paused)", "GOAL ...", "GOAL (paused)")
// into omp's status-line mode segment (`🗺 Plan`, `🗺 Plan ⏸`, `🎯 Goal ...`).
// upstream: packages/tui/src/status-line/segments.ts:453-555
func formatModeSegment(raw string) (text string, color string) {
	m := flattenLine(raw)
	if m == "" {
		return "", ""
	}
	upper := strings.ToUpper(m)
	switch {
	case upper == "PLAN":
		return unicodeSymbols.iconPlan + " Plan", "accent"
	case upper == "PLAN (PAUSED)":
		return unicodeSymbols.iconPlan + " Plan " + unicodeSymbols.iconPause, "warning"
	case upper == "GOAL (PAUSED)":
		return unicodeSymbols.iconPause + " Goal", "warning"
	case upper == "GOAL" || strings.HasPrefix(upper, "GOAL "):
		rest := strings.TrimSpace(m[len("GOAL"):])
		if rest != "" {
			return unicodeSymbols.iconGoal + " Goal " + rest, "accent"
		}
		return unicodeSymbols.iconGoal + " Goal", "accent"
	default:
		return m, "accent"
	}
}

func (s *chromeState) startTurn() {
	s.mu.Lock()
	now := time.Now()
	s.data.Working = true
	s.data.WorkingMessage = defaultWorkingMessage
	s.data.WorkingStartedAt = now
	s.data.SpinnerGlyph = ompActivitySpinnerFrames[0]
	hadPinnedErr := s.data.PinnedError != ""
	s.data.PinnedError = ""
	s.data.ShowRetryHint = false
	s.data.RetryAttempt = 0
	s.data.RetryMaxAttempts = 0
	s.data.RetryReason = ""
	s.data.RetryDeadline = time.Time{}
	s.data.RetryTotalSeconds = 0
	s.lastIntent = ""
	s.turnStartedAt = now
	s.turnInput = 0
	s.turnOutput = 0
	s.turnCacheRead = 0
	s.turnCacheWrite = 0
	s.turnCost = 0
	s.turnHasUsage = false
	s.turnPremiumCounted = false
	s.lastTokPerSec = 0
	s.stopWorkingTickerLocked()
	c := s.sessionCtx
	hasSess := s.hasSession
	var stopCh chan struct{}
	if !s.closed && s.chromeLoaded && !surface.Native() {
		stopCh = make(chan struct{})
		s.workingTickStop = stopCh
	}
	s.mu.Unlock()
	if stopCh != nil {
		go s.runWorkingTicker(stopCh)
	}
	if hadPinnedErr && hasSess && surface.Native() {
		s.syncNativeErrorBanner(c, "")
	}
	if hasSess {
		s.maybeStartAutoTitle(c)
	}
	if hasSess {
		s.updateTerminalTitle(c)
	}
	s.requestFooterRepaint()
}
func (s *chromeState) endTurn(ctx sdk.Context) {
	s.mu.Lock()
	s.data.Working = false
	s.data.WorkingMessage = ""
	s.data.WorkingStartedAt = time.Time{}
	s.data.SpinnerGlyph = ""
	s.lastIntent = ""
	s.stopWorkingTickerLocked()
	s.data.StreamLive = false

	var (
		shouldPublish bool
		rec           surface.TurnUsageRecord
	)
	if s.turnHasUsage {
		s.turnSeq++
		var elapsedMs int64
		if !s.turnStartedAt.IsZero() {
			elapsedMs = time.Since(s.turnStartedAt).Milliseconds()
			if elapsedMs < 0 {
				elapsedMs = 0
			}
			s.data.ActiveMs += elapsedMs
		}
		rec = surface.TurnUsageRecord{
			TurnSeq:     s.turnSeq,
			Input:       s.turnInput,
			Output:      s.turnOutput,
			CacheRead:   s.turnCacheRead,
			CacheWrite:  s.turnCacheWrite,
			Cost:        s.turnCost,
			ElapsedMs:   elapsedMs,
			TimestampMs: time.Now().UnixMilli(),
		}
		shouldPublish = true
	}
	s.turnHasUsage = false
	s.mu.Unlock()

	if shouldPublish && isTopLevelSession(ctx) {
		surface.RecordTurnUsage(rec)
	}
	s.maybeStartAutoTitle(ctx)
	s.updateTerminalTitle(ctx)
	s.requestFooterRepaint()
}

// runWorkingTicker advances the active brand spinner glyph and elapsed timer
// in the above-editor `omp-status-band` widget while a turn is running.
func (s *chromeState) runWorkingTicker(stopCh <-chan struct{}) {
	select {
	case <-stopCh:
		return
	default:
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	frame := 0
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			frame = (frame + 1) % len(ompActivitySpinnerFrames)
			s.mu.Lock()
			if s.closed || !s.data.Working || surface.Native() {
				s.mu.Unlock()
				return
			}
			s.data.SpinnerGlyph = ompActivitySpinnerFrames[frame]
			s.mu.Unlock()
			s.requestFooterRepaint()
			s.mu.Lock()
			c := s.sessionCtx
			hasSess := s.hasSession
			s.titleSpinnerFrame++
			s.mu.Unlock()
			if hasSess {
				s.updateTerminalTitle(c)
			}
		}
	}
}

// markBandOrderDirty flags `omp-status-band` to be re-anchored at the bottom
// of PiG's above-editor widget container (below any newly-mounted TODO HUD)
// on the next status-band repaint.
func (s *chromeState) markBandOrderDirty() {
	s.mu.Lock()
	s.bandOrderDirty = true
	s.mu.Unlock()
	s.requestFooterRepaint()
}

func (s *chromeState) setIntent(intent string) bool {
	s.mu.Lock()
	if intent == "" || intent == s.lastIntent {
		s.mu.Unlock()
		return false
	}
	s.lastIntent = intent
	s.data.WorkingMessage = intent
	s.mu.Unlock()
	s.requestFooterRepaint()
	return true
}
func (s *chromeState) installChrome(ctx sdk.Context) {
	if !ctx.HasUI() {
		return
	}
	_ = ctx.SetWorkingIndicator(sdk.WorkingIndicatorOptions{
		"frames":     ompActivitySpinnerFrames,
		"intervalMs": 80,
	})

	sid, _ := ctx.GetSessionID()
	s.mu.Lock()
	s.sessionCtx = ctx
	s.hasSession = true
	s.data.Cwd = dirs.StandardizeMacOSPath(ctx.Cwd())
	s.data.SessionID = sid
	s.mu.Unlock()
	s.refreshAll(ctx)
	s.updateTerminalTitle(ctx)
	if !surface.Native() {
		s.installTerminalHeaderFooter(ctx)
	}
}

func (s *chromeState) installTerminalHeaderFooter(ctx sdk.Context) {
	s.mu.Lock()
	if s.closed || s.chromeLoaded {
		s.mu.Unlock()
		return
	}
	s.chromeLoaded = true
	tipIdx := s.tipIndex
	ver := s.version
	var stopCh chan struct{}
	if s.data.Working && s.workingTickStop == nil && !surface.Native() {
		stopCh = make(chan struct{})
		s.workingTickStop = stopCh
	}
	s.mu.Unlock()

	_ = ctx.SetHeaderRenderer(func(width int) []string {
		return RenderWelcomeLines(ctx.UITheme(), ver, width, tipIdx)
	})
	// Suppress PiG's built-in working loader/border row so only omp's
	// `  ⎋ Working…` row + active `⠋ Ns` brand in `omp-status-band` render.
	ctx.SetWorkingVisible(false)
	// Draw omp's status band (with embedded context gauge, working row, and
	// pinned provider error banner) in an above-editor widget (`omp-status-band`)
	// directly above omp's unboxed `╰─ ` band-composer editor.
	// Install a zero-row footer renderer to suppress PiG's duplicate stock
	// footer while still observing host FooterData changes (git branch, `/plan`).
	_ = ctx.SetWidgetRenderer(statusBandWidgetKey, func(width int) []string {
		return RenderStatusBandWidget(ctx.UITheme(), s.snapshot(ctx), width)
	})
	_ = ctx.SetEditorComponent(func(base *sdk.Editor) sdk.EditorComponent {
		return newOmpBandEditor(base, ctx)
	})
	_ = ctx.SetFooterRenderer(func(width int) []string {
		s.onFooterDataChanged(ctx)
		if settingString(ctx, "statusLine.preset", "") == "compact" && settingString(ctx, "composer.shape", "band") != "band" {
			return RenderCompactFooter(ctx.UITheme(), s.snapshot(ctx), width)
		}
		return []string{}
	})
	if stopCh != nil {
		go s.runWorkingTicker(stopCh)
	}
}

// modeStatusFromFooter reads the active mode label published by internal/modes
// via ctx.SetStatus("omp:mode", ...), falling back to "mode" for callers that
// use the unprefixed key.
func modeStatusFromFooter(fd sdk.FooterData) string {
	statuses := fd.ExtensionStatuses()
	if len(statuses) == 0 {
		return ""
	}
	if m := strings.TrimSpace(statuses["omp:mode"]); m != "" {
		return m
	}
	return strings.TrimSpace(statuses["mode"])
}

// onFooterDataChanged compares the latest FooterData snapshot (git branch,
// mode status) against what the status band last rendered and nudges a
// band repaint when anything changed (e.g. `/plan` toggled via SetStatus).
func (s *chromeState) onFooterDataChanged(ctx sdk.Context) {
	fd := ctx.FooterData()
	br, _ := fd.GitBranch()
	mode := modeStatusFromFooter(fd)
	s.mu.Lock()
	changed := br != s.data.GitBranch || mode != s.data.ModeLabel
	if changed {
		s.data.GitBranch = br
		s.data.ModeLabel = mode
	}
	s.mu.Unlock()
	if changed {
		s.requestFooterRepaint()
	}
}

// requestFooterRepaint refreshes the above-editor `omp-status-band` widget
// without ever touching editor text (`SetEditorText`) or delegating the
// editor (`SetEditorComponent`).
//
// Ordering: `SetWidgetRenderer` updates the existing `omp-status-band` proxy
// in place; when `omp-todo` is mounted above the editor, clearing and
// re-setting `omp-status-band` only when `s.bandOrderDirty` is set (after a
// `todo` tool finishes) keeps `omp-status-band` directly above PiG's editor
// and below the TODO HUD without ever racing user keystrokes or paste.
func (s *chromeState) requestFooterRepaint() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed || !s.hasSession || !s.chromeLoaded || surface.Native() {
		s.mu.Unlock()
		return
	}
	s.footerRepaintQueued = true
	if s.footerRepaintRunning {
		s.mu.Unlock()
		return
	}
	s.footerRepaintRunning = true
	c := s.sessionCtx
	s.mu.Unlock()

	go func() {
		for {
			s.mu.Lock()
			if s.closed || !s.hasSession || !s.chromeLoaded || !s.footerRepaintQueued || surface.Native() {
				s.footerRepaintRunning = false
				s.footerRepaintQueued = false
				s.mu.Unlock()
				return
			}
			s.footerRepaintQueued = false
			c = s.sessionCtx
			reorder := s.bandOrderDirty
			s.bandOrderDirty = false
			s.mu.Unlock()

			if reorder {
				_ = c.SetWidgetRenderer(statusBandWidgetKey, nil)
			}
			_ = c.SetWidgetRenderer(statusBandWidgetKey, func(width int) []string {
				return RenderStatusBandWidget(c.UITheme(), s.snapshot(c), width)
			})
		}
	}()
}

const inlineReportWidgetKey = "omp-inline-report"

// ShowInlineReportWidget displays omp's inline rounded report panel
// (`╭─ Title ───╮ ... │ ⎋ to close │ ╰───╯`) above `omp-status-band` and keeps
// `omp-status-band` directly above the editor, matching omp's `report-panel.ts`.
func ShowInlineReportWidget(ctx sdk.Context, title string, bodyLines []string) {
	theme := ctx.UITheme()
	linesCopy := append([]string(nil), bodyLines...)
	_ = ctx.SetWidgetRenderer(inlineReportWidgetKey, func(width int) []string {
		if width < 20 {
			width = 122
		}
		innerW := width - 4
		titleChunk := " " + title + " "
		fillW := max(0, width-3-tui.VisibleWidth(titleChunk))
		topLine := Fg(theme, "border", "╭─") +
			Bold(theme, Fg(theme, "accent", titleChunk)) +
			Fg(theme, "border", strings.Repeat("─", fillW)+"╮")
		botLine := Fg(theme, "border", "╰"+strings.Repeat("─", width-2)+"╯")
		leftWall := Fg(theme, "border", "│") + " "
		rightWall := " " + Fg(theme, "border", "│")
		frameRow := func(content string) string {
			pad := strings.Repeat(" ", max(0, innerW-tui.VisibleWidth(content)))
			return leftWall + content + pad + rightWall
		}
		footer := Fg(theme, "muted", "⎋ to close")
		out := make([]string, 0, len(linesCopy)+5)
		out = append(out, topLine, frameRow(""))
		for _, line := range linesCopy {
			out = append(out, frameRow(line))
		}
		out = append(out, frameRow(""), frameRow(footer), botLine)
		return out
	})
	// Re-mount status band after the report widget so the report sits ABOVE the band,
	// matching omp's layout (report panel -> status band -> ╰─ prompt).
	if st := chromeSession(ctx); st != nil {
		st.mu.Lock()
		st.bandOrderDirty = true
		st.mu.Unlock()
		st.requestFooterRepaint()
	}
}

// ClearInlineReportWidget dismisses the active inline report panel if any.
func ClearInlineReportWidget(ctx sdk.Context) {
	_ = ctx.SetWidgetRenderer(inlineReportWidgetKey, nil)
}

// HideStatusBand temporarily hides the above-editor `omp-status-band` widget
// while an inline sheet overlay replaces the editor slot, matching omp.
func HideStatusBand(ctx sdk.Context) {
	_ = ctx.SetWidgetRenderer(statusBandWidgetKey, nil)
}

// RestoreStatusBand re-mounts `omp-status-band` after an inline sheet closes.
func RestoreStatusBand(ctx sdk.Context) {
	st := chromeSession(ctx)
	if st == nil {
		return
	}
	_ = ctx.SetWidgetRenderer(statusBandWidgetKey, func(width int) []string {
		return RenderStatusBandWidget(ctx.UITheme(), st.snapshot(ctx), width)
	})
}

// snapshot returns the cached StatusLineData merged with cheap in-process
// FooterData reads (no host IPC calls per refresh).
func (s *chromeState) snapshot(ctx sdk.Context) StatusLineData {
	s.mu.Lock()
	d := s.data
	s.mu.Unlock()
	compact := settingBool(ctx, "statusLine.compactThinkingLevel", true)
	d.CompactThinkingLevel = &compact
	d.Preset = settingString(ctx, "statusLine.preset", "")
	if left, ok := settingStringSlice(ctx, "statusLine.leftSegments"); ok && len(left) > 0 {
		d.LeftSegments = left
	}
	if right, ok := settingStringSlice(ctx, "statusLine.rightSegments"); ok && len(right) > 0 {
		d.RightSegments = right
	}
	d.Separator = settingString(ctx, "statusLine.separator", "")
	d.SymbolPreset = settingString(ctx, "symbolPreset", "")
	d.Transparent = settingBool(ctx, "statusLine.transparent", false)
	d.DisableSessionAccent = !settingBool(ctx, "statusLine.sessionAccent", true)
	showHooks := settingBool(ctx, "statusLine.showHookStatus", true)
	d.ShowHookStatus = &showHooks
	d.ContextLineMode = settingString(ctx, "statusLine.contextLine", "embedded")
	d.AutoCompactDisabled = !settingBool(ctx, "compaction.enabled", true)
	if shape := settingString(ctx, "composer.shape", "band"); shape != "" && shape != "band" {
		d.OmitTopBand = true
	}
	if d.SessionID != "" {
		d.SessionPinned = ompsession.LoadPins(ompsession.AgentDir())[d.SessionID]
	}
	fd := ctx.FooterData()
	if br, ok := fd.GitBranch(); ok {
		d.GitBranch = br
	}
	if m := modeStatusFromFooter(fd); m != "" {
		d.ModeLabel = m
	}
	if statuses := fd.ExtensionStatuses(); len(statuses) > 0 {
		var hooks []string
		for k, v := range statuses {
			if k == "omp:mode" || k == "mode" {
				continue
			}
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				hooks = append(hooks, trimmed)
			}
		}
		if len(hooks) > 0 {
			sort.Strings(hooks)
			d.HookStatuses = hooks
		}
	}
	if SubagentCount != nil {
		d.Subagents = SubagentCount(ctx)
	}
	if JobsSummary != nil {
		count, glance, spark := JobsSummary(ctx)
		d.JobsCount = count
		d.JobGlanceText = glance
		d.JobGlanceSpark = spark
	}
	d.ReduceMotion = settingBool(ctx, "tui.reduceMotion", false)
	d.Now = time.Now()
	return d
}

// refreshAll runs once at session_start to seed model, thinking, context,
// session name, model catalog metadata, and initial branch cost before
// installing the chrome.
func (s *chromeState) refreshAll(ctx sdk.Context) {
	s.updateModel(ctx)
	s.publishModelCatalog(ctx)
	s.installThinkingApplier(ctx)
	s.updateThinking(ctx)
	s.updateContext(ctx)
	s.updateSessionInfo(ctx)
	s.seedBranchCost(ctx)
	s.updateTreeMetrics(ctx)
	s.maybeRefreshPR(ctx)
	s.publishComposerMeta(ctx)
}

// installThinkingApplier registers the active session's thinking-level setter
// so Tern's model picker slider can apply thinking effort immediately.
func (s *chromeState) installThinkingApplier(ctx sdk.Context) {
	surface.SetThinkingApplier(func(level string) {
		if level == "" {
			return
		}
		s.mu.Lock()
		closed := s.closed
		c := s.sessionCtx
		s.mu.Unlock()
		if closed {
			return
		}
		go func() {
			c.SetThinkingLevel(level)
		}()
	})
}

// publishModelCatalog snapshots ModelRegistry.GetAll() into surface.SetModels
// so the Tern frontend's model picker can display Ctx, $/M, free/ctx badges,
// and each model's supported thinking slider steps.
func (s *chromeState) publishModelCatalog(ctx sdk.Context) {
	models, err := ctx.ModelRegistry().GetAll()
	if err != nil || len(models) == 0 {
		return
	}
	out := make([]surface.ModelMeta, 0, len(models))
	for _, raw := range models {
		id := strField(raw, "id")
		if id == "" {
			continue
		}
		provider := strField(raw, "provider")
		name := strField(raw, "name")
		if name == "" {
			name = id
		}
		shown := strings.TrimPrefix(name, "Claude ")
		reasoning, _ := raw["reasoning"].(bool)
		ctxWin, _ := intField(raw, "contextWindow")
		var inCost, outCost, cacheRead, cacheWrite float64
		if costMap, ok := raw["cost"].(map[string]any); ok {
			inCost, _ = floatField(costMap, "input")
			outCost, _ = floatField(costMap, "output")
			cacheRead, _ = floatField(costMap, "cacheRead")
			cacheWrite, _ = floatField(costMap, "cacheWrite")
		}
		var levels []string
		if reasoning {
			levels = sdk.GetSupportedThinkingLevels(raw)
		}
		out = append(out, surface.ModelMeta{
			ID:                  id,
			Provider:            provider,
			Name:                shown,
			ContextWindow:       ctxWin,
			InputCostPer1M:      inCost,
			OutputCostPer1M:     outCost,
			CacheReadCostPer1M:  cacheRead,
			CacheWriteCostPer1M: cacheWrite,
			Reasoning:           reasoning,
			ThinkingLevels:      levels,
		})
	}
	if len(out) > 0 {
		surface.SetModels(out)
	}
}

func (s *chromeState) updateModel(ctx sdk.Context) bool {
	model, err := ctx.GetModelInfo()
	if err != nil || model == nil {
		return false
	}
	name := model.Name
	if name == "" {
		name = model.ID
	}
	shown := strings.TrimPrefix(name, "Claude ")
	// The Tern composer gets only the model id from the host; the frontend
	// member looks the shown name up here.
	surface.SetModelDisplayName(model.ID, shown)
	var levels []string
	var rawModel map[string]any
	if raw, rerr := ctx.ModelRegistry().Find(model.Provider, model.ID); rerr == nil && raw != nil {
		rawModel = raw
		if model.Reasoning {
			levels = sdk.GetSupportedThinkingLevels(raw)
		}
	}
	hasVision := modelSendsImageInputOnWire(rawModel)
	var premMult float64
	if rawModel != nil {
		if m, ok := floatField(rawModel, "premiumRequestMultiplier"); ok && m > 0 {
			premMult = m
		}
	}
	surface.UpsertModel(surface.ModelMeta{
		ID:                  model.ID,
		Provider:            model.Provider,
		Name:                shown,
		ContextWindow:       model.ContextWindow,
		InputCostPer1M:      model.InputCostPer1M,
		OutputCostPer1M:     model.OutputCostPer1M,
		CacheReadCostPer1M:  model.CacheReadCostPer1M,
		CacheWriteCostPer1M: model.CacheWriteCostPer1M,
		Reasoning:           model.Reasoning,
		ThinkingLevels:      levels,
	})
	usingSub := isProviderUsingSubscription(ctx, model, rawModel)
	s.mu.Lock()
	s.data.ModelID = model.ID
	s.data.ModelProvider = model.Provider
	s.data.ModelName = shown
	s.data.ModelReasoning = model.Reasoning
	s.data.ModelHasVision = hasVision
	s.data.UsingSub = usingSub
	s.inCostPer1M = model.InputCostPer1M
	s.outCostPer1M = model.OutputCostPer1M
	s.cacheReadPer1M = model.CacheReadCostPer1M
	s.cacheWritePer1M = model.CacheWriteCostPer1M
	s.modelProvider = model.Provider
	s.modelID = model.ID
	s.modelWindow = model.ContextWindow
	s.modelHasVision = hasVision
	s.modelPremiumMult = premMult
	s.mu.Unlock()
	return true
}

func (s *chromeState) refreshModel(ctx sdk.Context) {
	if pending := surface.ConsumePendingThinkingLevel(); pending != "" {
		ctx.SetThinkingLevel(pending)
	}
	if s.updateModel(ctx) {
		s.requestFooterRepaint()
	}
	s.publishModelCatalog(ctx)
	s.publishComposerMeta(ctx)
}

func (s *chromeState) updateThinking(ctx sdk.Context) bool {
	lvl, err := ctx.GetThinkingLevel()
	if err != nil {
		return false
	}
	s.mu.Lock()
	s.data.ThinkingLevel = lvl
	s.mu.Unlock()
	return true
}

func (s *chromeState) refreshThinking(ctx sdk.Context) {
	if s.updateThinking(ctx) {
		s.requestFooterRepaint()
	}
}

func (s *chromeState) updateContext(ctx sdk.Context) bool {
	var zero sdk.Context
	if ctx == zero {
		return false
	}
	usage, err := ctx.GetContextUsage()
	if err != nil || usage == nil {
		return false
	}
	tokens := usage.Tokens
	percent := usage.Percent
	// PiG's GetContextUsage returns tokens=0 / percent=0 before any turn has
	// recorded usage; when the host provides BaselineTokens (system prompt +
	// active tool schemas), use it as the pre-turn estimate (matching omp
	// 19.4.7's `─2%─` pre-turn context figure). Otherwise treat 0 as unknown.
	if tokens == nil || *tokens <= 0 {
		if usage.BaselineTokens != nil && *usage.BaselineTokens > 0 {
			bt := *usage.BaselineTokens
			tokens = &bt
			if usage.ContextWindow > 0 {
				pct := float64(bt) / float64(usage.ContextWindow) * 100.0
				percent = &pct
			} else {
				percent = nil
			}
		} else {
			tokens = nil
			percent = nil
		}
	}
	s.mu.Lock()
	s.data.ContextTokens = tokens
	s.data.ContextWindow = usage.ContextWindow
	s.data.ContextPercent = percent
	s.mu.Unlock()
	s.publishComposerMeta(ctx)
	return true
}

func (s *chromeState) updateSessionInfo(ctx sdk.Context) bool {
	name, err := ctx.GetSessionName()
	if err != nil {
		return false
	}
	s.mu.Lock()
	if name == nil {
		s.data.SessionName = ""
	} else {
		s.data.SessionName = *name
	}
	s.mu.Unlock()
	return true
}

func (s *chromeState) refreshSessionInfo(ctx sdk.Context) {
	if s.updateSessionInfo(ctx) {
		s.requestFooterRepaint()
		s.updateTerminalTitle(ctx)
	}
}

func (s *chromeState) seedBranchCost(ctx sdk.Context) {
	branch, err := ctx.GetBranch()
	if err != nil {
		return
	}
	s.mu.Lock()
	inP, outP, crP, cwP := s.inCostPer1M, s.outCostPer1M, s.cacheReadPer1M, s.cacheWritePer1M
	s.mu.Unlock()

	var totalCost float64
	var totalIn, totalOut, totalCR, totalCW int
	for _, entry := range branch {
		if entry.Usage != nil {
			totalIn += entry.Usage.Input
			totalOut += entry.Usage.Output
			totalCR += entry.Usage.CacheRead
			totalCW += entry.Usage.CacheWrite
			if inP > 0 || outP > 0 || crP > 0 || cwP > 0 {
				totalCost += (float64(entry.Usage.Input)*inP +
					float64(entry.Usage.Output)*outP +
					float64(entry.Usage.CacheRead)*crP +
					float64(entry.Usage.CacheWrite)*cwP) / 1_000_000.0
			}
		}
	}
	s.mu.Lock()
	s.data.EstimatedCost = totalCost
	s.data.TokensIn = totalIn
	s.data.TokensOut = totalOut
	s.data.TokensCacheRead = totalCR
	s.data.TokensCacheWrite = totalCW
	s.countedUsageEntry = len(branch)
	s.mu.Unlock()
}

// onTurnEnd updates context usage and accumulates this turn's usage cost
// incrementally from the event payload (avoiding O(session) GetBranch IPC),
// then repaints the status line.
func (s *chromeState) onTurnEnd(ctx sdk.Context, data map[string]any) {
	s.updateContext(ctx)
	if msg := asMap(data["message"]); msg != nil {
		if usage := asMap(msg["usage"]); usage != nil {
			inTok, _ := floatField(usage, "input")
			outTok, _ := floatField(usage, "output")
			crTok, _ := floatField(usage, "cacheRead")
			cwTok, _ := floatField(usage, "cacheWrite")
			premReq, _ := floatField(usage, "premiumRequests")
			var explicitCost float64
			if costMap := asMap(usage["cost"]); costMap != nil {
				explicitCost, _ = floatField(costMap, "total")
			}

			s.mu.Lock()
			var stepCost float64
			if explicitCost > 0 {
				stepCost = explicitCost
			} else if s.inCostPer1M > 0 || s.outCostPer1M > 0 || s.cacheReadPer1M > 0 || s.cacheWritePer1M > 0 {
				stepCost = (inTok*s.inCostPer1M +
					outTok*s.outCostPer1M +
					crTok*s.cacheReadPer1M +
					cwTok*s.cacheWritePer1M) / 1_000_000.0
			}
			s.data.EstimatedCost += stepCost
			if inTok > 0 || outTok > 0 || crTok > 0 || cwTok > 0 || stepCost > 0 {
				inInt := int(math.Round(inTok))
				outInt := int(math.Round(outTok))
				crInt := int(math.Round(crTok))
				cwInt := int(math.Round(cwTok))
				s.turnInput += inInt
				s.turnOutput += outInt
				s.turnCacheRead += crInt
				s.turnCacheWrite += cwInt
				s.data.TokensIn += inInt
				s.data.TokensOut += outInt
				s.data.TokensCacheRead += crInt
				s.data.TokensCacheWrite += cwInt
				s.turnCost += stepCost
				s.turnHasUsage = true
				if crInt > 0 {
					s.data.PromptCacheState = "warm"
				} else if cwInt > 0 || inInt > 0 {
					s.data.PromptCacheState = "cold"
				}
			}
			if premReq > 0 {
				s.premiumRequests += premReq
				s.turnPremiumCounted = true
			} else if !s.turnPremiumCounted && s.modelPremiumMult > 0 && (inTok > 0 || outTok > 0) {
				s.premiumRequests += s.modelPremiumMult
				s.turnPremiumCounted = true
			}
			if s.turnOutput > 0 && !s.turnStartedAt.IsZero() {
				elapsedMs := time.Since(s.turnStartedAt).Milliseconds()
				if elapsedMs >= 100 {
					s.lastTokPerSec = float64(s.turnOutput) / (float64(elapsedMs) / 1000.0)
					s.data.TokensPerSecond = s.lastTokPerSec
				}
			}
			s.mu.Unlock()
		}
		// Pin omp's error banner above the band (terminal) or as a structured
		// `omp.errorBanner` dock widget (native Tern) when a turn ends with a
		// provider error (upstream: interactive-mode.ts:9128-9139,
		// overlays/error-banner.ts:26-93). Cleared on next agent_start.
		if strings.EqualFold(strField(msg, "stopReason"), "error") {
			errMsg := strings.TrimSpace(strField(msg, "errorMessage"))
			if errMsg == "" {
				errMsg = "Request failed"
			}
			s.mu.Lock()
			s.data.PinnedError = errMsg
			s.data.ShowRetryHint = true
			s.mu.Unlock()
			if surface.Native() {
				s.syncNativeErrorBanner(ctx, errMsg)
			}
		}
	}
	s.maybeStartAutoTitle(ctx)
	s.updateTreeMetrics(ctx)
	s.maybeRefreshPR(ctx)
	s.publishComposerMeta(ctx)
	s.requestFooterRepaint()
}
func (s *chromeState) refreshFooter(ctx sdk.Context) {
	s.updateContext(ctx)
	s.requestFooterRepaint()
}

// ═══════════════════════════════════════════════════════════════════════════
// Compaction boundaries & live composer metadata
// upstream:
//   packages/agent/src/compaction/compaction.ts:341-437
//   packages/coding-agent/src/session/context-usage-runtime.ts:20-37
//   packages/coding-agent/src/session/speculation-lead.ts:13-24
//   packages/coding-agent/src/session/compaction-methods.ts:45-51,119-136
// ═══════════════════════════════════════════════════════════════════════════

const (
	defaultCompactionReserveTokens = 16384
	defaultCompactionThresholdCeil = 690000
	speculationLeadFraction        = 0.125
	speculationLeadMinTokens       = 8192
	speculationLeadMaxTokens       = 32000
)

var defaultCompactionMethodOrder = []string{
	"remote",
	"snapcompact",
	"handoff",
	"shake",
	"soft",
}

type compactionPolicy struct {
	Enabled          bool
	Strategy         string
	ThresholdTokens  int
	ThresholdPercent float64
	ReserveTokens    int
	HasReserveTokens bool
	BaseWindowTokens int
	AsyncEnabled     bool
	MethodOrder      []string
	RemoteEndpoint   string
}

// modelSendsImageInputOnWire mirrors sendsImageInputOnWire in
// packages/ai/src/providers/vision-guard.ts:58-62.
func modelSendsImageInputOnWire(raw map[string]any) bool {
	if raw == nil {
		return false
	}
	hasImage := false
	switch in := raw["input"].(type) {
	case []string:
		for _, m := range in {
			if m == "image" {
				hasImage = true
				break
			}
		}
	case []any:
		for _, el := range in {
			if s, ok := el.(string); ok && s == "image" {
				hasImage = true
				break
			}
		}
	}
	if !hasImage {
		return false
	}
	if transport, _ := raw["transport"].(string); transport == "pi-native" {
		return true
	}
	if compat, ok := raw["compat"].(map[string]any); ok {
		if strip, _ := compat["stripImageInput"].(bool); strip {
			return false
		}
	}
	return true
}

func readCompactionPolicy(ctx sdk.Context) compactionPolicy {
	p := compactionPolicy{
		Enabled:          settingBool(ctx, "compaction.enabled", true),
		Strategy:         settingString(ctx, "compaction.strategy", ""),
		ThresholdTokens:  -1,
		ThresholdPercent: -1,
		AsyncEnabled:     settingBool(ctx, "compaction.asyncEnabled", true),
		RemoteEndpoint:   settingString(ctx, "compaction.remoteEndpoint", ""),
	}
	if v, ok := settingFloat(ctx, "compaction.thresholdTokens", -1); ok {
		p.ThresholdTokens = int(math.Floor(v))
	}
	if v, ok := settingFloat(ctx, "compaction.thresholdPercent", -1); ok {
		p.ThresholdPercent = v
	}
	if v, ok := settingFloat(ctx, "compaction.reserveTokens", defaultCompactionReserveTokens); ok {
		p.ReserveTokens = int(math.Floor(v))
		p.HasReserveTokens = true
	}
	if order, ok := settingStringSlice(ctx, "compaction.methodOrder"); ok && len(order) > 0 {
		p.MethodOrder = order
	} else {
		p.MethodOrder = defaultCompactionMethodOrder
	}
	return p
}

// effectiveReserveTokens mirrors compaction.ts:341-343.
func effectiveReserveTokens(contextWindow int, p compactionPolicy) int {
	reserve := defaultCompactionReserveTokens
	if p.HasReserveTokens {
		reserve = p.ReserveTokens
	}
	prop := int(math.Floor(float64(contextWindow) * 0.15))
	if prop > reserve {
		return prop
	}
	return reserve
}

// resolveBudgetReserveTokens mirrors compaction.ts:357-366.
func resolveBudgetReserveTokens(contextWindow int, p compactionPolicy) int {
	reserveTokens := effectiveReserveTokens(contextWindow, p)
	proportionalReserveTokens := max(1, int(math.Floor(float64(contextWindow)*0.15)))
	reserveWasDefaulted := !p.HasReserveTokens
	defaultReserveIsEffectivelyImpossible := reserveWasDefaulted && reserveTokens >= contextWindow-proportionalReserveTokens
	reserveExceedsWindow := reserveTokens >= contextWindow
	if defaultReserveIsEffectivelyImpossible || reserveExceedsWindow {
		return proportionalReserveTokens
	}
	return reserveTokens
}

// promptBudgetTokens mirrors compaction.ts:403-405.
func promptBudgetTokens(contextWindow int, p compactionPolicy) int {
	return max(0, min(contextWindow-1, contextWindow-resolveBudgetReserveTokens(contextWindow, p)))
}

// resolveThresholdTokens mirrors omp 19.4.7 compaction.ts:435-467.
func resolveThresholdTokens(contextWindow int, p compactionPolicy) int {
	if p.ThresholdTokens > 0 {
		if p.ThresholdTokens >= contextWindow {
			return promptBudgetTokens(contextWindow, p)
		}
		return min(contextWindow-1, max(1, p.ThresholdTokens))
	}
	scaledFromBase := p.BaseWindowTokens > 0
	if scaledFromBase && p.BaseWindowTokens < contextWindow {
		contextWindow = p.BaseWindowTokens
	}
	if math.IsNaN(p.ThresholdPercent) || math.IsInf(p.ThresholdPercent, 0) || p.ThresholdPercent <= 0 {
		budget := promptBudgetTokens(contextWindow, p)
		if !scaledFromBase {
			return min(budget, defaultCompactionThresholdCeil)
		}
		return budget
	}
	clamped := min(99.0, max(1.0, p.ThresholdPercent))
	return int(math.Floor(float64(contextWindow) * (clamped / 100.0)))
}

// resolveSpeculationLeadTokens mirrors speculation-lead.ts:19-24.
func resolveSpeculationLeadTokens(thresholdTokens int) int {
	scaled := int(math.Floor(float64(thresholdTokens) * speculationLeadFraction))
	return min(speculationLeadMaxTokens, max(speculationLeadMinTokens, scaled))
}

// resolveSpeculationMethod mirrors compaction-methods.ts:119-136.
func resolveSpeculationMethod(hasVision bool, p compactionPolicy) string {
	seen := make(map[string]bool, len(p.MethodOrder))
	for _, candidate := range p.MethodOrder {
		switch candidate {
		case "remote", "snapcompact", "handoff", "shake", "soft":
		default:
			continue
		}
		if seen[candidate] {
			continue
		}
		seen[candidate] = true

		var available bool
		switch candidate {
		case "remote":
			available = strings.TrimSpace(p.RemoteEndpoint) != ""
		case "snapcompact":
			available = hasVision
		default:
			available = true
		}
		if !available {
			continue
		}
		if candidate == "remote" || candidate == "handoff" || candidate == "soft" {
			return candidate
		}
		return ""
	}
	return ""
}

// computeCompactionBoundaries mirrors getSessionCompactionBoundaries +
// computeCompactionBoundaries (context-usage-runtime.ts:20-37, context-usage.ts:99-115).
func computeCompactionBoundaries(p compactionPolicy, contextWindow int, hasVision bool) (hasBoundaries bool, thresholdPct float64, specPct float64) {
	if contextWindow <= 0 || !p.Enabled || p.Strategy == "off" {
		return false, 0, 0
	}
	threshold := resolveThresholdTokens(contextWindow, p)
	if threshold <= 0 || threshold > contextWindow {
		return false, 0, 0
	}
	thresholdPct = (float64(threshold) / float64(contextWindow)) * 100.0
	if p.AsyncEnabled && resolveSpeculationMethod(hasVision, p) != "" {
		lead := resolveSpeculationLeadTokens(threshold)
		specPct = (float64(max(0, threshold-lead)) / float64(contextWindow)) * 100.0
	}
	return true, thresholdPct, specPct
}

func (s *chromeState) publishComposerMeta(ctx sdk.Context) {
	if !isTopLevelSession(ctx) {
		return
	}
	s.mu.Lock()
	cw := s.data.ContextWindow
	if cw <= 0 {
		cw = s.modelWindow
	}
	hasVision := s.modelHasVision
	prem := s.premiumRequests
	tokPerSec := s.lastTokPerSec
	s.mu.Unlock()

	p := readCompactionPolicy(ctx)
	hasBounds, threshPct, specPct := computeCompactionBoundaries(p, cw, hasVision)
	specState := ""
	if hasBounds && specPct > 0 {
		specState = "idle"
	}
	surface.UpdateComposerMeta(func(m *surface.ComposerMeta) {
		m.HasBoundaries = hasBounds
		m.AutoCompactEnabled = p.Enabled && p.Strategy != "off"
		m.ThresholdPercent = threshPct
		m.SpeculationPercent = specPct
		m.SpeculationState = specState
		m.PremiumRequests = prem
		m.TokensPerSec = tokPerSec
	})
}

// ═══════════════════════════════════════════════════════════════════════════
// Live status-segment feeds: PR lookup, provider usage/quota headers,
// stream activity, session tree metrics, compaction counter, retry status.
// ═══════════════════════════════════════════════════════════════════════════

var (
	retryAttemptRe = regexp.MustCompile(`(?i)(?:attempt|retry)\s+(\d+)\s*(?:/|of)\s*(\d+)`)
	retrySecondsRe = regexp.MustCompile(`(?i)\b(\d+(?:\.\d+)?)\s*s\b`)
)

// onEditorWorkingStatus receives live host working/retry status snapshots from
// ompBandEditor.SetWorkingStatusIndicator and populates RetryAttempt/Deadline
// so RenderRetryWorkingRow renders live during auto-retry.
func (s *chromeState) onEditorWorkingStatus(status *sdk.EditorStatus) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if status == nil || !strings.EqualFold(status.Kind, "retry") {
		changed := s.data.RetryAttempt != 0 || s.data.RetryMaxAttempts != 0
		s.data.RetryAttempt = 0
		s.data.RetryMaxAttempts = 0
		s.data.RetryReason = ""
		s.data.RetryDeadline = time.Time{}
		s.data.RetryTotalSeconds = 0
		s.mu.Unlock()
		if changed {
			s.requestFooterRepaint()
		}
		return
	}
	msg := strings.TrimSpace(StripANSI(status.Message))
	attempt, maxAttempts := 1, 3
	if m := retryAttemptRe.FindStringSubmatch(msg); len(m) == 3 {
		if a, err := strconv.Atoi(m[1]); err == nil && a > 0 {
			attempt = a
		}
		if mx, err := strconv.Atoi(m[2]); err == nil && mx >= attempt {
			maxAttempts = mx
		}
	}
	remSec := 0
	if m := retrySecondsRe.FindStringSubmatch(msg); len(m) == 2 {
		if f, err := strconv.ParseFloat(m[1], 64); err == nil && f > 0 {
			remSec = int(math.Ceil(f))
		}
	}
	s.data.RetryAttempt = attempt
	s.data.RetryMaxAttempts = maxAttempts
	s.data.RetryReason = msg
	if remSec > 0 {
		s.data.RetryDeadline = time.Now().Add(time.Duration(remSec) * time.Second)
		if s.data.RetryTotalSeconds < remSec {
			s.data.RetryTotalSeconds = remSec
		}
	}
	s.data.ShowRetryHint = false
	s.mu.Unlock()
	s.requestFooterRepaint()
}

// onSessionCompact increments the compaction counter and repaints the band.
func (s *chromeState) onSessionCompact(ctx sdk.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.data.Compactions++
	s.mu.Unlock()
	s.updateContext(ctx)
	s.requestFooterRepaint()
}

// onProviderStreamEvent marks the session stream live while provider SSE chunks
// arrive so the `stream` status segment reflects active streaming.
func (s *chromeState) onProviderStreamEvent(_ map[string]any) {
	if s == nil {
		return
	}
	now := time.Now()
	s.mu.Lock()
	wasLive := s.data.StreamLive
	s.data.StreamLive = true
	s.lastStreamAt = now
	s.mu.Unlock()
	if !wasLive {
		s.requestFooterRepaint()
	}
}

// onAfterProviderResponse parses rate-limit / quota response headers and prompt
// cache indicators from `after_provider_response` payloads into StatusLineData.
func (s *chromeState) onAfterProviderResponse(_ sdk.Context, data map[string]any) {
	if s == nil || data == nil {
		return
	}
	headers := extractLowerHeaders(data["headers"])
	if len(headers) == 0 {
		if resp := asMap(data["response"]); resp != nil {
			headers = extractLowerHeaders(resp["headers"])
		}
	}
	if len(headers) == 0 {
		return
	}
	changed := false
	s.mu.Lock()
	if q := parseQuotaFromHeaders(headers); q != nil {
		s.data.Quota = q
		changed = true
	}
	if cacheHdr := headers["x-cache"]; cacheHdr != "" {
		if strings.Contains(strings.ToLower(cacheHdr), "hit") {
			s.data.PromptCacheState = "warm"
			changed = true
		} else if strings.Contains(strings.ToLower(cacheHdr), "miss") {
			s.data.PromptCacheState = "cold"
			changed = true
		}
	}
	s.mu.Unlock()
	if changed {
		s.requestFooterRepaint()
	}
}

func extractLowerHeaders(raw any) map[string]string {
	m := asMap(raw)
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		lk := strings.ToLower(strings.TrimSpace(k))
		switch val := v.(type) {
		case string:
			out[lk] = strings.TrimSpace(val)
		case []any:
			if len(val) > 0 {
				if s, ok := val[0].(string); ok {
					out[lk] = strings.TrimSpace(s)
				}
			}
		}
	}
	return out
}

func parseQuotaFromHeaders(headers map[string]string) *StatusQuota {
	parseUtil := func(key string) (float64, bool) {
		raw := headers[key]
		if raw == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		if f <= 1.0 && f >= 0 {
			f *= 100.0
		}
		return f, true
	}
	parseResetMin := func(key string) *int {
		raw := headers[key]
		if raw == "" {
			return nil
		}
		if ts, err := strconv.ParseInt(raw, 10, 64); err == nil && ts > 0 {
			mins := int(math.Max(0, math.Round(time.Until(time.Unix(ts, 0)).Minutes())))
			return &mins
		}
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			mins := int(math.Max(0, math.Round(time.Until(t).Minutes())))
			return &mins
		}
		return nil
	}
	q := &StatusQuota{}
	anySet := false
	// Anthropic unified rate-limit headers
	if pct, ok := parseUtil("anthropic-ratelimit-unified-5h-utilization"); ok {
		q.FiveHour = &StatusQuotaWindow{Percent: pct, Reset: parseResetMin("anthropic-ratelimit-unified-5h-reset")}
		anySet = true
	}
	if pct, ok := parseUtil("anthropic-ratelimit-unified-7d-utilization"); ok {
		var resetHr *int
		if m := parseResetMin("anthropic-ratelimit-unified-7d-reset"); m != nil {
			h := (*m + 30) / 60
			resetHr = &h
		}
		q.SevenDay = &StatusQuotaWindow{Percent: pct, Reset: resetHr}
		anySet = true
	}
	// OpenAI / generic x-ratelimit-remaining-tokens + x-ratelimit-limit-tokens
	if !anySet {
		remStr := headers["x-ratelimit-remaining-tokens"]
		limStr := headers["x-ratelimit-limit-tokens"]
		if remStr != "" && limStr != "" {
			rem, err1 := strconv.ParseFloat(remStr, 64)
			lim, err2 := strconv.ParseFloat(limStr, 64)
			if err1 == nil && err2 == nil && lim > 0 {
				usedPct := math.Max(0, math.Min(100, ((lim-rem)/lim)*100.0))
				q.FiveHour = &StatusQuotaWindow{Percent: usedPct}
				anySet = true
			}
		}
	}
	if !anySet {
		return nil
	}
	return q
}

// updateTreeMetrics computes session branch tree counts (active branch index,
// total leaf branches, and entries ahead of the last branch point) from
// ctx.GetEntries() / ctx.GetBranch() for the `tree` status segment.
func (s *chromeState) updateTreeMetrics(ctx sdk.Context) {
	var zero sdk.Context
	if s == nil || ctx == zero {
		return
	}
	entries, err := ctx.GetEntries()
	if err != nil || len(entries) == 0 {
		return
	}
	type treeNode struct {
		ID       string `json:"id"`
		ParentID string `json:"parentId"`
	}
	children := make(map[string][]string, len(entries))
	var order []string
	hasNode := make(map[string]bool, len(entries))
	for _, raw := range entries {
		var n treeNode
		if json.Unmarshal(raw, &n) != nil || n.ID == "" {
			continue
		}
		hasNode[n.ID] = true
		order = append(order, n.ID)
		if n.ParentID != "" {
			children[n.ParentID] = append(children[n.ParentID], n.ID)
		}
	}
	var leaves []string
	for _, id := range order {
		if len(children[id]) == 0 {
			leaves = append(leaves, id)
		}
	}
	if len(leaves) <= 1 {
		s.mu.Lock()
		s.data.TreeBranchIndex = 0
		s.data.TreeBranchCount = 0
		s.data.TreeAhead = 0
		s.mu.Unlock()
		return
	}
	leafID, _ := ctx.GetLeafID()
	activeIdx := 1
	if leafID != nil && *leafID != "" {
		for i, id := range leaves {
			if id == *leafID {
				activeIdx = i + 1
				break
			}
		}
	}
	ahead := 0
	if branch, err := ctx.GetBranch(); err == nil && len(branch) > 0 {
		for i := len(branch) - 1; i >= 0; i-- {
			if len(children[branch[i].ID]) > 1 {
				ahead = len(branch) - 1 - i
				break
			}
		}
	}
	s.mu.Lock()
	s.data.TreeBranchIndex = activeIdx
	s.data.TreeBranchCount = len(leaves)
	s.data.TreeAhead = ahead
	s.mu.Unlock()
}

// maybeRefreshPR asynchronously resolves the current git branch's open GitHub PR
// number and URL via `gh pr view --json number,url` (throttled to 60s per branch).
func (s *chromeState) maybeRefreshPR(ctx sdk.Context) {
	var zero sdk.Context
	if s == nil || ctx == zero {
		return
	}
	fd := ctx.FooterData()
	branch, _ := fd.GitBranch()
	cwd := ctx.Cwd()
	if branch == "" || cwd == "" || branch == "HEAD" {
		return
	}
	s.mu.Lock()
	if s.closed || s.prInFlight || (s.prBranch == branch && time.Since(s.prFetchedAt) < 60*time.Second) {
		s.mu.Unlock()
		return
	}
	s.prInFlight = true
	s.prBranch = branch
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			s.prInFlight = false
			s.prFetchedAt = time.Now()
			s.mu.Unlock()
		}()
		if _, err := exec.LookPath("gh"); err != nil {
			return
		}
		cmdCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cmdCtx, "gh", "pr", "view", "--json", "number,url")
		cmd.Dir = cwd
		out, err := cmd.Output()
		if err != nil {
			return
		}
		var pr struct {
			Number int    `json:"number"`
			URL    string `json:"url"`
		}
		if json.Unmarshal(out, &pr) != nil || pr.Number <= 0 {
			return
		}
		s.mu.Lock()
		changed := s.data.PRNumber != pr.Number || s.data.PRURL != pr.URL
		s.data.PRNumber = pr.Number
		s.data.PRURL = pr.URL
		s.mu.Unlock()
		if changed {
			s.requestFooterRepaint()
		}
	}()
}
