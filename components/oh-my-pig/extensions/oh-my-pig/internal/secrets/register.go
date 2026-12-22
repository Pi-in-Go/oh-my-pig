package secrets

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ansi"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/lifecycle"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/projecttrust"
)

// Setting reads an effective setting key for ctx (wired by wiring.go -> settings.Any).
var Setting func(ctx sdk.Context, key string) any

// AgentDir resolves the agent config directory (defaults to ~/.omp/agent or $OMP_AGENT_DIR).
var AgentDir = defaultAgentDir

// SecretsMode is the tri-state `secrets.enabled` setting value.
type SecretsMode string

const (
	ModeAuto SecretsMode = "auto"
	ModeOn   SecretsMode = "on"
	ModeOff  SecretsMode = "off"
)

const secretsCommandUsage = "Usage: /secrets [list | add [name] | rm <name>]. Enter values only in the hidden prompt."

var atSecretMentionRe = regexp.MustCompile(`@s:([a-z0-9][a-z0-9._-]{0,63})`)

type sessionState struct {
	mode      SecretsMode
	obf       *Obfuscator
	projector *WireAliasProjector
	vault     *Vault
}

type manager struct {
	mu       sync.Mutex
	sessions map[string]*sessionState
}

func newManager() *manager {
	return &manager{sessions: make(map[string]*sessionState)}
}

var defaultManager = newManager()

func defaultAgentDir() string {
	if v := strings.TrimSpace(os.Getenv("PIG_CODING_AGENT_DIR")); v != "" {
		return v
	}
	if d, err := sdk.AgentDir(); err == nil && strings.TrimSpace(d) != "" {
		return strings.TrimSpace(d)
	}
	if v := strings.TrimSpace(os.Getenv("PIG_HOME")); v != "" {
		return filepath.Join(v, "agent")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".pig/agent"
	}
	return filepath.Join(home, ".pig", "agent")
}

func ompFallbackAgentDir() string {
	if v := strings.TrimSpace(os.Getenv("OMP_AGENT_DIR")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".omp", "agent")
}

func resolveMode(ctx sdk.Context) SecretsMode {
	if Setting != nil {
		if s, ok := Setting(ctx, "secrets.enabled").(string); ok {
			switch SecretsMode(strings.ToLower(strings.TrimSpace(s))) {
			case ModeOn:
				return ModeOn
			case ModeOff:
				return ModeOff
			case ModeAuto:
				return ModeAuto
			}
		}
	}
	return ModeAuto
}

// PasteEnabled reports whether secret placeholders can appear in ctx's
// session: `secrets.enabled` is anything but off.
// upstream: packages/coding-agent/src/secrets/settings.ts (isSecretsPasteEnabled)
func PasteEnabled(ctx sdk.Context) bool {
	return resolveMode(ctx) != ModeOff
}

func sessionIDOf(ctx sdk.Context) string {
	var zero sdk.Context
	if ctx == zero {
		return ""
	}
	if id, err := ctx.GetSessionID(); err == nil && strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return "default"
}

func cwdOf(ctx sdk.Context) string {
	var zero sdk.Context
	if ctx == zero {
		return ""
	}
	return ctx.Cwd()
}

// Register wires omp's secrets lifecycle, input paste detection & `@s:` mention
// activation, outbound context/provider-request obfuscation, tool-call argument
// deobfuscation, tool-result obfuscation, and `/secrets` slash command.
func Register(e *sdk.Extension) {
	lifecycle.OnEnd("secrets", defaultManager.cleanupSession)
	registerWithManager(e, defaultManager)
}

func registerWithManager(e *sdk.Extension, m *manager) {
	e.OnEvent(sdk.EventSessionStart, m.onSessionStart)
	e.OnEvent(sdk.EventInput, m.onInput)
	e.OnEvent(sdk.EventContext, m.onContext)
	e.OnEvent(sdk.EventBeforeProviderRequest, m.onBeforeProviderRequest)
	e.OnEvent(sdk.EventToolCall, m.onToolCall)
	e.OnEvent(sdk.EventToolResult, m.onToolResult)
	e.OnEvent(sdk.EventSessionShutdown, m.onSessionShutdown)
	registerSecurityScanTool(e)

	e.RegisterCommand("secrets", sdk.CommandOptions{
		Description: "Manage saved and session secrets (list, add, rm)",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			items := []sdk.AutocompleteItem{
				{Value: "list", Label: "list", Description: "List saved and session-only secrets"},
				{Value: "add", Label: "add", Description: "Save a secret using hidden input"},
				{Value: "rm", Label: "rm", Description: "Remove a saved secret"},
			}
			p := strings.ToLower(strings.TrimSpace(prefix))
			if p == "" {
				return items, nil
			}
			var out []sdk.AutocompleteItem
			for _, it := range items {
				if strings.HasPrefix(it.Value, p) {
					out = append(out, it)
				}
			}
			return out, nil
		},
		Handler: m.handleSecretsCommand,
	})
}

func (m *manager) cleanupSession(sessionID string) {
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	delete(m.sessions, sessionID)
	m.mu.Unlock()
}

func (m *manager) ensureSession(ctx sdk.Context) *sessionState {
	sid := sessionIDOf(ctx)
	mode := resolveMode(ctx)
	trusted := projecttrust.IsTrusted(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.sessions[sid]
	if ok && st.mode == mode {
		return st
	}
	st = buildSessionState(cwdOf(ctx), AgentDir(), mode, trusted, st)
	m.sessions[sid] = st
	return st
}

func buildSessionState(cwd, agentDir string, mode SecretsMode, projectTrusted bool, prev *sessionState) *sessionState {
	st := &sessionState{mode: mode}
	fallbackDir := ompFallbackAgentDir()
	if filepath.Clean(fallbackDir) == filepath.Clean(agentDir) {
		fallbackDir = ""
	}
	if prev != nil && prev.vault != nil {
		st.vault = prev.vault
	} else if v, err := OpenVaultWithFallback(agentDir, fallbackDir, nil); err == nil {
		st.vault = v
	}
	if mode == ModeOff {
		return st
	}
	key := LoadOrCreatePlaceholderKeyWithFallback(agentDir, fallbackDir)
	var rules []Rule
	useBuiltins := false
	if mode == ModeOn {
		if fallbackDir != "" {
			rules = append(rules, parseSecretsYMLFile(filepath.Join(fallbackDir, "secrets.yml"))...)
		}
		rules = append(rules, LoadSecretsYMLWithTrust(cwd, agentDir, projectTrusted)...)
		rules = append(rules, ScanEnvSecrets(nil)...)
		useBuiltins = true
	}
	obf := NewObfuscator(key, rules, useBuiltins)
	// Preserve active named secrets across mode reconfigurations.
	if prev != nil && prev.obf != nil {
		prev.obf.mu.RLock()
		for _, info := range prev.obf.namedByID {
			_, _ = obf.RegisterNamedSecret(info.ID, info.Value, info.Ephemeral)
		}
		prev.obf.mu.RUnlock()
	}
	st.obf = obf
	st.projector = NewWireAliasProjector(obf)
	return st
}

func (m *manager) onSessionStart(ctx sdk.Context, _ map[string]any) (any, error) {
	_ = m.ensureSession(ctx)
	return nil, nil
}

func (m *manager) onSessionShutdown(ctx sdk.Context, _ map[string]any) (any, error) {
	m.cleanupSession(sessionIDOf(ctx))
	return nil, nil
}

// onInput activates `@s:<id>` vault mentions and runs paste secret detection on
// submitted user input when secrets.enabled != "off", replacing detected secrets
// with deterministic placeholders before they reach history or the model.
func (m *manager) onInput(ctx sdk.Context, data map[string]any) (any, error) {
	text, _ := data["text"].(string)
	if text == "" || strings.HasPrefix(strings.TrimSpace(text), "/") {
		return nil, nil
	}
	st := m.ensureSession(ctx)
	if st.mode == ModeOff || st.obf == nil {
		return nil, nil
	}

	changed := false
	out := text

	// 1. Activate and replace `@s:<id>` vault mentions.
	if strings.Contains(out, "@s:") && st.vault != nil {
		out = atSecretMentionRe.ReplaceAllStringFunc(out, func(match string) string {
			id := match[3:]
			if ph, ok := st.obf.PlaceholderForNamedSecret(id); ok {
				changed = true
				return ph
			}
			if val, ok := st.vault.Get(id); ok {
				if ph, err := st.obf.RegisterNamedSecret(id, val, false); err == nil {
					changed = true
					return ph
				}
			}
			return match
		})
	}

	// 2. Paste detection (3 stages: pattern, url-password, high-entropy; upstream 18675cc14c removed env-assignment).
	detected := DetectSecrets(out)
	if len(detected) > 0 {
		existing := map[string]bool{}
		st.obf.mu.RLock()
		for id := range st.obf.namedByID {
			existing[id] = true
		}
		st.obf.mu.RUnlock()

		// Replace from right to left so byte offsets stay valid.
		sort.Slice(detected, func(i, j int) bool { return detected[i].Start > detected[j].Start })
		for _, d := range detected {
			var ph string
			if existingID, ok := st.obf.FindNamedSecretIDByValue(d.Value); ok {
				ph, _ = st.obf.PlaceholderForNamedSecret(existingID)
			} else if st.vault != nil {
				if vaultID, ok := st.vault.FindIDByValue(d.Value); ok {
					ph, _ = st.obf.RegisterNamedSecret(vaultID, d.Value, false)
				}
			}
			if ph == "" {
				eid := GenerateEphemeralID(existing)
				existing[eid] = true
				var err error
				ph, err = st.obf.RegisterNamedSecret(eid, d.Value, true)
				if err != nil {
					continue
				}
			}
			out = out[:d.Start] + ph + out[d.End:]
			changed = true
		}
	}

	// 3. Apply obfuscator (for secrets.enabled=on rules/env/builtins).
	if obfOut := st.obf.Obfuscate(out); obfOut != out {
		out = obfOut
		changed = true
	}

	if !changed {
		return nil, nil
	}
	return map[string]any{
		"action": "transform",
		"text":   out,
	}, nil
}

// onContext obfuscates outbound conversation messages before provider serialization.
func (m *manager) onContext(ctx sdk.Context, data map[string]any) (any, error) {
	st := m.ensureSession(ctx)
	if st.mode == ModeOff || st.obf == nil {
		return nil, nil
	}
	rawMsgs, ok := data["messages"]
	if !ok || rawMsgs == nil {
		return nil, nil
	}
	obfMsgs := st.obf.ObfuscateValue(rawMsgs)
	return map[string]any{"messages": obfMsgs}, nil
}

// onBeforeProviderRequest obfuscates and projects internal placeholders to compact
// `$$SEC<n>$$` wire aliases on the outbound provider request payload.
func (m *manager) onBeforeProviderRequest(ctx sdk.Context, data map[string]any) (any, error) {
	st := m.ensureSession(ctx)
	if st.mode == ModeOff || st.obf == nil || st.projector == nil {
		return nil, nil
	}
	payload, ok := data["payload"]
	if !ok || payload == nil {
		return nil, nil
	}
	obfPayload := st.obf.ObfuscateValue(payload)
	projected := projectValueOutbound(st.projector, obfPayload)
	if reflect.DeepEqual(projected, payload) {
		return nil, nil
	}
	return projected, nil
}

func projectValueOutbound(p *WireAliasProjector, v any) any {
	switch x := v.(type) {
	case string:
		return p.ProjectOutbound(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = projectValueOutbound(p, item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = projectValueOutbound(p, val)
		}
		return out
	default:
		return v
	}
}

func canonicalizeValueInbound(p *WireAliasProjector, v any) any {
	switch x := v.(type) {
	case string:
		return p.CanonicalizeInbound(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = canonicalizeValueInbound(p, item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = canonicalizeValueInbound(p, val)
		}
		return out
	default:
		return v
	}
}

// onToolCall canonicalizes `$$SEC<n>$$` wire aliases and deobfuscates placeholders
// in tool call arguments so tools receive real secret values.
func (m *manager) onToolCall(ctx sdk.Context, data map[string]any) (any, error) {
	st := m.ensureSession(ctx)
	if st.mode == ModeOff || st.obf == nil {
		return nil, nil
	}
	input, ok := data["input"].(map[string]any)
	if !ok || input == nil {
		return nil, nil
	}
	canon := input
	if st.projector != nil {
		if m2, ok := canonicalizeValueInbound(st.projector, input).(map[string]any); ok {
			canon = m2
		}
	}
	deobf, ok := st.obf.DeobfuscateValue(canon).(map[string]any)
	if !ok {
		return nil, nil
	}
	// Mutate input in place (PiG chains EventToolCall input edits).
	for k, v := range deobf {
		input[k] = v
	}
	return nil, nil
}

// onToolResult obfuscates secrets in tool results before they enter model context.
func (m *manager) onToolResult(ctx sdk.Context, data map[string]any) (any, error) {
	st := m.ensureSession(ctx)
	if st.mode == ModeOff || st.obf == nil {
		return nil, nil
	}
	edits := map[string]any{}
	if content, ok := data["content"]; ok && content != nil {
		edits["content"] = st.obf.ObfuscateValue(content)
	}
	if details, ok := data["details"]; ok && details != nil {
		edits["details"] = st.obf.ObfuscateValue(details)
	}
	if len(edits) == 0 {
		return nil, nil
	}
	return edits, nil
}

// notify delivers a toast notification, safely no-oping on a zero sdk.Context
// in unit tests and optionally forwarding to notifyHook when set.
var notifyHook func(msg, level string)

func notify(ctx sdk.Context, msg, level string) {
	if notifyHook != nil {
		notifyHook(msg, level)
	}
	var zero sdk.Context
	if ctx != zero {
		ctx.Notify(msg, level)
	}
}

// handleSecretsCommand implements `/secrets [list | add [name] | rm <name> | rename <old> <new>]`.
// upstream: packages/coding-agent/src/slash-commands/builtin-session.ts:206-290
// upstream: packages/coding-agent/src/commands/secrets.ts:110-116 (`rename`)
func (m *manager) handleSecretsCommand(ctx sdk.Context, args string) error {
	fields := strings.Fields(strings.TrimSpace(args))
	if len(fields) > 3 {
		ctx.Notify(secretsCommandUsage, "warning")
		return nil
	}
	sub := ""
	arg := ""
	arg2 := ""
	if len(fields) >= 1 {
		sub = fields[0]
	}
	if len(fields) >= 2 {
		arg = fields[1]
	}
	if len(fields) >= 3 {
		arg2 = fields[2]
	}
	valid := false
	switch sub {
	case "", "list":
		valid = arg == "" && arg2 == ""
	case "add":
		valid = arg2 == ""
	case "rm":
		valid = arg != "" && arg2 == ""
	case "rename":
		valid = arg != "" && arg2 != ""
	}
	if !valid {
		ctx.Notify(secretsCommandUsage, "warning")
		return nil
	}

	st := m.ensureSession(ctx)
	if st.vault == nil {
		ctx.Notify("Could not access saved secrets.", "warning")
		return nil
	}

	switch sub {
	case "", "list":
		meta := st.vault.ListMeta()
		var saved []string
		for _, item := range meta {
			saved = append(saved, "  @s:"+item.ID)
		}
		if len(saved) == 0 {
			saved = []string{"  None"}
		}
		var eph []string
		if st.obf != nil {
			st.obf.mu.RLock()
			for _, info := range st.obf.namedByID {
				if info.Ephemeral && info.N > 0 {
					eph = append(eph, fmt.Sprintf("  🔒#%d (%s)", info.N, info.ID))
				}
			}
			st.obf.mu.RUnlock()
		}
		sort.Strings(eph)
		if len(eph) == 0 {
			eph = []string{"  None"}
		}
		storage := "user-secrets.json (OS keychain unavailable)"
		if st.vault.Encrypted() {
			storage = "OS keychain"
		}
		lines := append(append(
			[]string{"Storage: " + storage, "Saved secrets:"},
			saved...,
		), append([]string{"Session-only secrets:"}, eph...)...)
		if ctx.HasUI() && ctx.Mode() == "tui" {
			ansi.ShowInlineReportWidget(ctx, "Secrets", lines)
			return nil
		}
		ctx.Notify(strings.Join(lines, "\n"), "info")
		return nil
	case "rm":
		id, ok := NormalizeID(arg)
		if !ok || LooksLikeSecret(arg, "") {
			ctx.Notify("Invalid or unsafe secret name.", "warning")
			return nil
		}
		removed, err := st.vault.Delete(id)
		if err != nil {
			ctx.Notify("Could not access saved secrets.", "warning")
			return nil
		}
		if !removed {
			ctx.Notify("Saved secret not found.", "warning")
			return nil
		}
		if st.obf != nil {
			st.obf.RemoveNamedSecret(id)
		}
		ctx.Notify("Removed @s:"+id, "info")
		return nil

	case "rename":
		oldID, okOld := NormalizeID(arg)
		newID, okNew := NormalizeID(arg2)
		if !okOld || !okNew {
			notify(ctx, "Invalid secret name.", "warning")
			return nil
		}
		curVal, hasCur := st.vault.Get(oldID)
		if LooksLikeSecret(arg2, curVal) {
			notify(ctx, "The new name resembles a secret value. Choose a different name.", "warning")
			return nil
		}
		if err := st.vault.Rename(oldID, newID); err != nil {
			var se *StoreError
			if errors.As(err, &se) {
				notify(ctx, se.Error(), "warning")
			} else {
				notify(ctx, "Could not access saved secrets.", "warning")
			}
			return nil
		}
		if st.obf != nil && hasCur {
			st.obf.RemoveNamedSecret(oldID)
			_, _ = st.obf.RegisterNamedSecret(newID, curVal, false)
		}
		notify(ctx, fmt.Sprintf("Renamed @s:%s to @s:%s", oldID, newID), "info")
		return nil

	case "add":
		if st.mode == ModeOff {
			ctx.Notify("Secret protection is disabled. Change secrets.enabled to add a secret.", "warning")
			return nil
		}
		rawName := arg
		if rawName == "" {
			val, ok, err := ctx.Input("Name for the secret", "e.g. stripe-api-key")
			if err != nil || !ok {
				return nil
			}
			rawName, _ = val.(string)
		}
		id, ok := NormalizeID(rawName)
		if !ok || LooksLikeSecret(rawName, "") {
			ctx.Notify("Invalid or unsafe secret name.", "warning")
			return nil
		}
		valAny, ok, err := ctx.Input("Secret value", "")
		if err != nil || !ok {
			return nil
		}
		secretVal, _ := valAny.(string)
		if secretVal == "" {
			ctx.Notify("A secret value cannot be empty.", "warning")
			return nil
		}
		valSlug, _ := NormalizeID(secretVal)
		if id == valSlug || LooksLikeSecret(rawName, secretVal) {
			ctx.Notify("The name resembles a secret value. Choose a different name.", "warning")
			return nil
		}
		if st.vault.Has(id) {
			if prev, ok := st.vault.Get(id); ok && prev != secretVal {
				confirmAny, err := ctx.Confirm("Overwrite secret?", fmt.Sprintf("Replace the saved value for @s:%s?", id))
				if err != nil {
					return nil
				}
				if b, ok := confirmAny.(bool); !ok || !b {
					return nil
				}
			}
		}
		if _, err := st.vault.Set(id, secretVal); err != nil {
			ctx.Notify("Could not access saved secrets.", "warning")
			return nil
		}
		if st.obf != nil {
			if _, err := st.obf.RegisterNamedSecret(id, secretVal, false); err != nil {
				ctx.Notify("Secret saved, but it could not be activated in this session.", "warning")
				return nil
			}
		}
		ctx.Notify("Saved @s:"+id, "info")
		return nil
	}
	return nil
}
