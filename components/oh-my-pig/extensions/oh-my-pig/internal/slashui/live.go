package slashui

import (
	"fmt"
	"math"
	"strings"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/activeset"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/providerwire"
)

// LiveStateProvider supplies live session state for dynamic slash-command
// descriptions. Every field is optional; nil/zero falls back cleanly without
// inventing values.
type LiveStateProvider struct {
	// Setting reads an omp extension setting value (wired to settings.Any).
	Setting func(ctx sdk.Context, key string) any

	// ExtendedContext reports the session-scoped /extended-context override, if set.
	ExtendedContext func(ctx sdk.Context) (bool, bool)

	// ModeState returns the current mode string from internal/modes.Current
	// ("plan", "plan_paused", "goal", "goal_paused", "loop", "loop_paused", "").
	ModeState func(ctx sdk.Context) string

	// VibeActive reports whether vibe mode is active (internal/vibe.Active).
	VibeActive func(ctx sdk.Context) bool

	// TodoCounts returns (total, open, inProgress, done) tasks for the session.
	TodoCounts func(ctx sdk.Context) (total, open, inProgress, done int, ok bool)

	// JobCounts returns (running, recent) background jobs for the session.
	JobCounts func(ctx sdk.Context) (running, recent int, ok bool)

	// ModelPresetCount returns the number of saved model presets.
	ModelPresetCount func(ctx sdk.Context) (int, bool)

	// SkillCount returns the number of available skills (when known).
	SkillCount func(ctx sdk.Context) int
	// ToolCounts returns (activeAdvertised, allAvailable) tool counts, excluding
	// tools mounted as bash commands (e.g. ast_edit, debug, lsp) from active.
	ToolCounts func(ctx sdk.Context) (active, all int, ok bool)
}

// snapshot holds per-query live facts fetched at most once per GetSuggestions call.
type snapshot struct {
	ctx   sdk.Context
	state *LiveStateProvider

	modelLoaded bool
	model       *sdk.ModelInfo

	usageLoaded bool
	usage       *sdk.ContextUsage

	toolsLoaded bool
	activeTools int
	allTools    int

	thinkingLoaded bool
	thinkingLevel  string

	idleLoaded bool
	isIdle     bool

	modeLoaded bool
	mode       string

	vibeLoaded bool
	vibeOn     bool
}

func newSnapshot(ctx sdk.Context, state *LiveStateProvider) *snapshot {
	return &snapshot{ctx: ctx, state: state}
}

func (s *snapshot) settingBool(key string, fallback bool) bool {
	if s.state == nil || s.state.Setting == nil {
		return fallback
	}
	if b, ok := s.state.Setting(s.ctx, key).(bool); ok {
		return b
	}
	return fallback
}

func (s *snapshot) getModel() *sdk.ModelInfo {
	if !s.modelLoaded {
		s.modelLoaded = true
		if m, err := s.ctx.GetModelInfo(); err == nil {
			s.model = m
		}
	}
	return s.model
}

func (s *snapshot) getContextUsage() *sdk.ContextUsage {
	if !s.usageLoaded {
		s.usageLoaded = true
		if u, err := s.ctx.GetContextUsage(); err == nil {
			s.usage = effectiveContextUsage(u)
		}
	}
	return s.usage
}

// effectiveContextUsage returns the host's context usage as reported.
// PiG's GetContextUsage has no BaselineTokens field, so a pre-turn 0 stays 0.
func effectiveContextUsage(u *sdk.ContextUsage) *sdk.ContextUsage {
	return u
}

func (s *snapshot) getToolCounts() (active, all int) {
	if !s.toolsLoaded {
		s.toolsLoaded = true
		if s.state != nil && s.state.ToolCounts != nil {
			if a, t, ok := s.state.ToolCounts(s.ctx); ok {
				s.activeTools = a
				s.allTools = t
				return s.activeTools, s.allTools
			}
		}
		if a, err := activeset.Get(s.ctx); err == nil {
			s.activeTools = len(a)
		}
		if t, err := s.ctx.GetAllTools(); err == nil {
			s.allTools = len(t)
		}
	}
	return s.activeTools, s.allTools
}

func (s *snapshot) getThinkingLevel() string {
	if !s.thinkingLoaded {
		s.thinkingLoaded = true
		if lvl, err := s.ctx.GetThinkingLevel(); err == nil {
			s.thinkingLevel = strings.TrimSpace(lvl)
		}
	}
	return s.thinkingLevel
}

func (s *snapshot) getIsIdle() bool {
	if !s.idleLoaded {
		s.idleLoaded = true
		if idle, err := s.ctx.IsIdle(); err == nil {
			s.isIdle = idle
		} else {
			s.isIdle = true
		}
	}
	return s.isIdle
}

func (s *snapshot) getMode() string {
	if !s.modeLoaded {
		s.modeLoaded = true
		if s.state != nil && s.state.ModeState != nil {
			s.mode = s.state.ModeState(s.ctx)
		}
	}
	return s.mode
}

func (s *snapshot) getVibeActive() bool {
	if !s.vibeLoaded {
		s.vibeLoaded = true
		if s.state != nil && s.state.VibeActive != nil {
			s.vibeOn = s.state.VibeActive(s.ctx)
		}
	}
	return s.vibeOn
}

// liveDescription computes omp 19.4.7's live autocomplete description for cmdName.
// Returns "" when cmdName has no live description or required data is unavailable,
// in which case the caller keeps the static description.
//
// upstream:
//   - packages/coding-agent/src/slash-commands/builtin-lifecycle.ts
//   - packages/coding-agent/src/slash-commands/builtin-modes.ts
//   - packages/coding-agent/src/slash-commands/builtin-session.ts
//   - packages/coding-agent/src/slash-commands/builtin-collaboration.ts
//   - packages/coding-agent/src/slash-commands/builtin-control.ts
func (s *snapshot) liveDescription(cmdName string) string {
	switch cmdName {
	case "compact":
		u := s.getContextUsage()
		if u != nil && u.Percent != nil {
			return fmt.Sprintf("Compact: context %d%% used", int(math.Round(*u.Percent)))
		}
		if u != nil && u.ContextWindow > 0 && u.Tokens != nil {
			pct := float64(*u.Tokens) * 100.0 / float64(u.ContextWindow)
			return fmt.Sprintf("Compact: context %d%% used", int(math.Round(pct)))
		}
		return "Compact: context unavailable"

	case "context":
		u := s.getContextUsage()
		if u == nil || u.ContextWindow <= 0 || u.Tokens == nil {
			return "Context: unavailable"
		}
		pct := 0
		if u.Percent != nil {
			pct = int(math.Round(*u.Percent))
		} else {
			pct = int(math.Round(float64(*u.Tokens) * 100.0 / float64(u.ContextWindow)))
		}
		return fmt.Sprintf("Context: %d%% (%s/%s)", pct, formatCommas(*u.Tokens), formatCommas(u.ContextWindow))

	case "model", "switch":
		m := s.getModel()
		if m != nil && m.Provider != "" && m.ID != "" {
			return fmt.Sprintf("Model: %s/%s", m.Provider, m.ID)
		}
		return "Model: none selected"

	case "goal":
		if !s.settingBool("goal.enabled", true) {
			return "Goal: disabled in settings"
		}
		mode := s.getMode()
		if mode == "plan" || mode == "plan_paused" {
			return "Goal: blocked by plan mode"
		}
		if mode == "precise" {
			return "Goal: blocked by precise mode"
		}
		if mode == "goal" {
			return "Goal: active"
		}
		if mode == "goal_paused" {
			return "Goal: paused"
		}
		return "Goal: off"

	case "plan":
		if !s.settingBool("plan.enabled", true) {
			return "Plan: disabled in settings"
		}
		mode := s.getMode()
		if mode == "plan" || mode == "plan_paused" {
			return "Plan: on"
		}
		if mode == "goal" || mode == "goal_paused" {
			return "Plan: blocked by goal mode"
		}
		if mode == "precise" {
			return "Plan: blocked by precise mode"
		}
		return "Plan: off"

	case "plan-review":
		mode := s.getMode()
		if mode == "plan" || mode == "plan_paused" {
			return "Plan review: available"
		}
		return "Plan review: plan mode inactive"

	case "vibe":
		if s.getVibeActive() {
			return "Vibe: on"
		}
		mode := s.getMode()
		if mode == "plan" || mode == "plan_paused" {
			return "Vibe: blocked by plan mode"
		}
		if mode == "goal" || mode == "goal_paused" {
			return "Vibe: blocked by goal mode"
		}
		if mode == "precise" {
			return "Vibe: blocked by precise mode"
		}
		return "Vibe: off"

	case "precise":
		mode := s.getMode()
		if mode == "precise" {
			return "Precise: on"
		}
		if mode == "plan" || mode == "plan_paused" {
			return "Precise: blocked by plan mode"
		}
		if s.getVibeActive() {
			return "Precise: blocked by vibe mode"
		}
		if mode == "goal" || mode == "goal_paused" {
			return "Precise: blocked by goal mode"
		}
		return "Precise: off"

	case "loop":
		mode := s.getMode()
		if mode == "loop_paused" {
			return "Loop: paused"
		}
		if mode == "loop" {
			return "Loop: on"
		}
		return "Loop: off"

	case "modelpreset":
		if s.state != nil && s.state.ModelPresetCount != nil {
			if n, ok := s.state.ModelPresetCount(s.ctx); ok {
				if n > 0 {
					return fmt.Sprintf("Presets: %d saved", n)
				}
				return "Presets: none saved"
			}
		}
		return ""

	case "effort":
		lvl := s.getThinkingLevel()
		if lvl == "" {
			return "Thinking: model default"
		}
		return "Thinking: " + lvl

	case "skillful":
		if s.settingBool("skillful", true) {
			return "Skill listing: on"
		}
		return "Skill listing: off"

	case "extended-context":
		if s.state != nil && s.state.ExtendedContext != nil {
			if v, ok := s.state.ExtendedContext(s.ctx); ok {
				if v {
					return "Extended context: on"
				}
				return "Extended context: off"
			}
		}
		if s.settingBool("extendedContext", false) {
			return "Extended context: on"
		}
		return "Extended context: off"

	case "text-tools":
		if m := s.getModel(); m != nil {
			if providerwire.TextToolCallsAllowed(s.ctx, m.Provider, m.ID) {
				return "Text tool calls: on (dangerous)"
			}
		}
		return "Text tool calls: off"

	case "advisor":
		if s.settingBool("advisor.enabled", false) {
			return "Advisor: on"
		}
		return "Advisor: off"

	case "browser":
		if !s.settingBool("browser.enabled", true) {
			return "Browser: disabled"
		}
		if s.settingBool("browser.headless", true) {
			return "Browser: headless"
		}
		return "Browser: visible"

	case "todo":
		if s.state != nil && s.state.TodoCounts != nil {
			if total, open, inProgress, done, ok := s.state.TodoCounts(s.ctx); ok {
				if total == 0 {
					return "Todos: none"
				}
				return fmt.Sprintf("Todos: %d open (%d in progress, %d done)", open, inProgress, done)
			}
		}
		return ""

	case "jobs":
		if s.state != nil && s.state.JobCounts != nil {
			if running, recent, ok := s.state.JobCounts(s.ctx); ok {
				if running == 0 && recent == 0 {
					return "Jobs: none"
				}
				return fmt.Sprintf("Jobs: %d running, %d recent", running, recent)
			}
		}
		return ""

	case "tools":
		active, all := s.getToolCounts()
		if all == 0 {
			return "Tools: none available"
		}
		return fmt.Sprintf("Tools: %d active / %d available", active, all)

	case "force":
		active, _ := s.getToolCounts()
		if active == 0 {
			return "Force: no active tools"
		}
		return fmt.Sprintf("Force: %d active tools", active)

	case "clear":
		if !s.getIsIdle() {
			return "Clear: unavailable while streaming"
		}
		return "Clear: drop context, keep session"
	case "fresh":
		if !s.getIsIdle() {
			return "Fresh: unavailable while streaming"
		}
		return "Fresh: ready"

	case "login":
		return "Login: choose provider"

	default:
		return ""
	}
}

// formatCommas formats a non-negative integer with thousands separators (e.g. 16895 -> "16,895").
func formatCommas(n int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		b.WriteByte(',')
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}
