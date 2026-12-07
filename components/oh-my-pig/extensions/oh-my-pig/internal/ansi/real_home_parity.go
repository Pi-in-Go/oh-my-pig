package ansi

import (
	"path/filepath"
	"strings"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// ═══════════════════════════════════════════════════════════════════════════
// Real-home first-screen parity helpers:
//   1. Subscription detection (`(sub)` segment) via ModelRegistry OAuth/auth
//   2. Terminal title rule (`π > <dir|session>`, `tui.titlePrefix`,
//      `tui.titleSpinner`)
//
// upstream:
//   packages/coding-agent/src/config/model-registry.ts:3350-3355
//   packages/coding-agent/src/utils/title-generator.ts:390-586
// ═══════════════════════════════════════════════════════════════════════════

// subscriptionOAuthProviders mirrors PiG's ai.IsOAuthSubscriptionProvider and
// omp's subscription OAuth providers (GitHub Copilot, Claude/Anthropic OAuth,
// OpenAI Codex OAuth, Google Gemini CLI / Antigravity OAuth, etc.).
var subscriptionOAuthProviders = map[string]bool{
	"github-copilot":     true,
	"anthropic":          true,
	"openai-codex":       true,
	"google-gemini-cli":  true,
	"google-antigravity": true,
	"kimi-coding":        true,
	"cursor":             true,
	"windsurf":           true,
}

// isProviderUsingSubscription reports whether model's provider is backed by a
// subscription credential, matching upstream model-registry.ts:3353
// (`authStorage.credentials.hasSubscription(provider)`) and PiG's
// footerUsingSubscription.
func isProviderUsingSubscription(ctx sdk.Context, model *sdk.ModelInfo, rawModel map[string]any) bool {
	if model == nil || model.Provider == "" {
		return false
	}
	provider := strings.ToLower(strings.TrimSpace(model.Provider))
	if provider == "kimi-coding" {
		return true
	}
	// Check live ModelRegistry OAuth status first (works even when the model
	// catalog carries list pricing for subscription providers like github-copilot).
	var zero sdk.Context
	if ctx != zero {
		probe := rawModel
		if probe == nil {
			probe = map[string]any{"provider": model.Provider, "id": model.ID}
		}
		if usingOAuth, err := ctx.ModelRegistry().IsUsingOAuth(probe); err == nil && usingOAuth {
			if subscriptionOAuthProviders[provider] {
				return true
			}
		}
		if st, err := ctx.ModelRegistry().GetProviderAuthStatus(model.Provider); err == nil && st.Configured {
			src := strings.ToLower(st.Source)
			lbl := strings.ToLower(st.Label)
			if strings.Contains(src, "oauth") || strings.Contains(lbl, "oauth") || strings.Contains(lbl, "subscription") {
				if subscriptionOAuthProviders[provider] {
					return true
				}
			}
		}
	}
	return model.InputCostPer1M == 0 && model.OutputCostPer1M == 0 && subscriptionOAuthProviders[provider]
}

// ── Terminal Title ──────────────────────────────────────────────────────────
// upstream: packages/coding-agent/src/utils/title-generator.ts:471-521

var titleSpinnerFrames = map[string][]string{
	"braille":  ompActivitySpinnerFrames,
	"centered": {"⠙", "⠸", "⠴", "⠦", "⠇", "⠋"}, // upstream WBt.centered: 0x2819,0x2838,0x28B0,0x28E0,0x28C4,0x2846,0x2807,0x280B
	"pulse":    {"○", "◔", "◑", "◕", "●", "◕", "◑", "◔"},
	"dots":     {"⠁", "⠂", "⠄", "⠠", "⠐", "⠈"},
	"line":     {"-", "\\", "|", "/"},
}

func init() {
	// Exact upstream centered braille frames (title-generator.ts:473).
	titleSpinnerFrames["centered"] = []string{"\u2819", "\u2838", "\u28B0", "\u28E0", "\u28C4", "\u2846", "\u2807", "\u280B"}
}

func sanitizeTitlePart(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		}
		sb.WriteRune(r)
	}
	return strings.TrimSpace(sb.String())
}

func titleBasename(cwd string) string {
	if cwd == "" {
		return ""
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		abs = cwd
	}
	base := filepath.Base(abs)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return ""
	}
	return sanitizeTitlePart(base)
}

// FormatTerminalTitle formats omp's OSC 0 terminal title
// (upstream: packages/coding-agent/src/utils/title-generator.ts:501-518):
//   - idle + titleSpinner=true:  `π > <label>` (or `π >` when label empty)
//   - working + titleSpinner=true: `π <frame> <label>` (or `π : <label>` when reduced/static)
//   - titleSpinner=false: `π: <label>` (or `π` when label empty)
//   - non-empty `tui.titlePrefix` is prepended with a single space: `<prefix> <title>`.
func FormatTerminalTitle(sessionName, cwd string, working bool, frame int, spinnerEnabled bool, spinnerStyle string, prefix string) string {
	const brand = "π"
	label := sanitizeTitlePart(sessionName)
	if label == "" {
		label = titleBasename(cwd)
	}
	var core string
	if !spinnerEnabled {
		if label != "" {
			core = brand + ": " + label
		} else {
			core = brand
		}
	} else {
		sep := ">"
		if working {
			frames := titleSpinnerFrames[spinnerStyle]
			if len(frames) == 0 {
				frames = titleSpinnerFrames["centered"]
			}
			if frame < 0 {
				frame = 0
			}
			sep = frames[frame%len(frames)]
		}
		if label != "" {
			core = brand + " " + sep + " " + label
		} else {
			core = brand + " " + sep
		}
	}
	p := sanitizeTitlePart(prefix)
	if p != "" {
		return p + " " + core
	}
	return core
}

func (s *chromeState) updateTerminalTitle(ctx sdk.Context) {
	var zero sdk.Context
	if s == nil || ctx == zero || !ctx.HasUI() {
		return
	}
	s.mu.Lock()
	sessionName := s.data.SessionName
	cwd := s.data.Cwd
	working := s.data.Working
	frame := s.titleSpinnerFrame
	last := s.lastTerminalTitle
	s.mu.Unlock()

	if cwd == "" {
		cwd = ctx.Cwd()
	}
	spinnerEnabled := settingBool(ctx, "tui.titleSpinner", true)
	prefix := settingString(ctx, "tui.titlePrefix", "")
	style := settingString(ctx, "tui.titleSpinnerStyle", "centered")
	if settingBool(ctx, "tui.reduceMotion", false) && working {
		// Reduced motion keeps static `:` while working, matching title-generator.ts:506.
		spinnerEnabled = false
	}
	title := FormatTerminalTitle(sessionName, cwd, working, frame, spinnerEnabled, style, prefix)
	if title == "" || title == last {
		return
	}
	s.mu.Lock()
	s.lastTerminalTitle = title
	s.mu.Unlock()
	ctx.SetTitle(title)
}

// schedulePostBindTitleReapply re-sends omp's terminal title after
// session_start returns, because PiG's interactive_rebind.go:192 calls
// m.updateTerminalTitle() ("pig - <dir>") immediately after session_start.
func (s *chromeState) schedulePostBindTitleReapply(ctx sdk.Context) {
	var zero sdk.Context
	if s == nil || ctx == zero || !ctx.HasUI() {
		return
	}
	go func() {
		for _, delay := range []time.Duration{50 * time.Millisecond, 250 * time.Millisecond} {
			time.Sleep(delay)
			s.mu.Lock()
			closed := s.closed
			s.lastTerminalTitle = ""
			s.mu.Unlock()
			if closed {
				return
			}
			s.updateTerminalTitle(ctx)
		}
	}()
}
