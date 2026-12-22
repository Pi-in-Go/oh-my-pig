package modes

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/filelock"
)

const (
	modelPresetsUsage = "Usage: /modelpreset [list | save <name> | switch <name> | clear | delete <name>]"
	noPresetsMessage  = "No model presets saved. Use /modelpreset save <name> to create one."
)

var (
	validPresetNameRE = regexp.MustCompile(`^[a-zA-Z][\w-]*$`)
	errPresetNotFound = errors.New("preset not found")
)

// ModelPreset is a named snapshot of the session's model, thinking level,
// and optional model role assignments.
// upstream: packages/coding-agent/src/config/model-presets.ts
type ModelPreset struct {
	Model                string            `json:"model,omitempty"`
	DefaultThinkingLevel string            `json:"defaultThinkingLevel,omitempty"`
	ModelRoles           map[string]string `json:"modelRoles,omitempty"`
}

type modelPresetStore struct {
	Presets map[string]ModelPreset `json:"presets"`
}

func isValidModelPresetName(name string) bool {
	return validPresetNameRE.MatchString(name)
}

func modelPresetsPath(ctx sdk.Context) (string, error) {
	if AgentDirForContext != nil {
		if dir := strings.TrimSpace(AgentDirForContext(ctx)); dir != "" {
			return filepath.Join(dir, "model-presets.json"), nil
		}
	}
	if v := strings.TrimSpace(os.Getenv("PIG_CODING_AGENT_DIR")); v != "" {
		return filepath.Join(expandPlanTilde(v), "model-presets.json"), nil
	}
	if cfgHome, err := ctx.ConfigHome(); err == nil && strings.TrimSpace(cfgHome) != "" {
		return filepath.Join(strings.TrimSpace(cfgHome), "agent", "model-presets.json"), nil
	}
	if v := strings.TrimSpace(os.Getenv("PIG_HOME")); v != "" {
		return filepath.Join(expandPlanTilde(v), "agent", "model-presets.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".pig", "agent", "model-presets.json"), nil
}

func loadModelPresets(path string) (*modelPresetStore, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &modelPresetStore{Presets: map[string]ModelPreset{}}, nil
		}
		return nil, err
	}
	var st modelPresetStore
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("failed to parse model presets %s: %w", path, err)
	}
	if st.Presets == nil {
		st.Presets = map[string]ModelPreset{}
	}
	return &st, nil
}

func saveModelPresets(path string, st *modelPresetStore) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return filelock.AtomicWriteFile(path, data, 0o600)
}

func updateModelPresets(path string, mutate func(st *modelPresetStore) (bool, error)) error {
	return filelock.WithLock(path, filelock.DefaultTimeout, func() error {
		st, err := loadModelPresets(path)
		if err != nil {
			return err
		}
		changed, err := mutate(st)
		if err != nil || !changed {
			return err
		}
		return saveModelPresets(path, st)
	})
}

func sortedPresetNames(st *modelPresetStore) []string {
	names := make([]string, 0, len(st.Presets))
	for k := range st.Presets {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// modelPresetBaseline is what a session was on before its first preset switch:
// `/modelpreset clear` goes back to it.
type modelPresetBaseline struct {
	model    string
	thinking string
	roles    map[string]any
}

// handleModelPresetCommand implements `/modelpreset [save|switch|clear|delete|list] [name]`.
//
// A switch here applies the preset's roles as a session override of
// `modelRoles`; it never rewrites the saved config, so another session is not
// moved (the 19.6.1 change). `clear` leaves the preset for the roles, model and
// thinking level the session had before its first switch.
// upstream: packages/coding-agent/src/slash-commands/builtin-modes.ts runPresetsCommand (v19.8.8)
func (m *manager) handleModelPresetCommand(ctx sdk.Context, args string) error {
	path, err := modelPresetsPath(ctx)
	if err != nil {
		notifyError(ctx, fmt.Sprintf("Failed to resolve model presets path: %v", err))
		return nil
	}
	trimmed := strings.TrimSpace(args)
	if trimmed == "" && ctx.HasUI() {
		st, err := loadModelPresets(path)
		if err != nil {
			notifyError(ctx, err.Error())
			return nil
		}
		names := sortedPresetNames(st)
		if len(names) == 0 {
			notifyInfo(ctx, noPresetsMessage)
			return nil
		}
		items := make([]pickerItemSpec, len(names))
		for i, n := range names {
			items[i] = pickerItemSpec{id: n, label: n}
		}
		pickedVal, err := showInlineSheet(ctx, "Switch to model preset", newSelectSheetOverlay(ctx.UITheme(), "Switch to model preset", items, 0, 32, 10, "⏎ select · ⎋ cancel", true))
		if err != nil {
			return nil
		}
		if picked, ok := pickedVal.(string); ok && picked != "" {
			trimmed = "switch " + picked
		} else {
			return nil
		}
	}

	fields := strings.Fields(trimmed)
	sub := "list"
	var name string
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
		if len(fields) > 1 {
			name = strings.Join(fields[1:], " ")
		}
	}

	switch sub {
	case "list":
		st, err := loadModelPresets(path)
		if err != nil {
			notifyError(ctx, err.Error())
			return nil
		}
		names := sortedPresetNames(st)
		if len(names) == 0 {
			notifyInfo(ctx, noPresetsMessage)
		} else {
			notifyInfo(ctx, fmt.Sprintf("Model presets: %s", strings.Join(names, ", ")))
		}
		return nil

	case "save":
		if name == "" {
			notifyWarn(ctx, "Usage: /modelpreset save <name>")
			return nil
		}
		if !isValidModelPresetName(name) {
			notifyWarn(ctx, fmt.Sprintf("Invalid preset name %q: use a letter, then letters, digits, - or _", name))
			return nil
		}
		thinkingLevel, _ := ctx.GetThinkingLevel()
		preset := ModelPreset{
			Model:                ctx.ModelQualified(),
			DefaultThinkingLevel: thinkingLevel,
		}
		if Setting != nil {
			if rawRoles, ok := Setting(ctx, "modelRoles").(map[string]any); ok && len(rawRoles) > 0 {
				roles := make(map[string]string, len(rawRoles))
				for k, v := range rawRoles {
					if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
						roles[k] = s
					}
				}
				if len(roles) > 0 {
					preset.ModelRoles = roles
				}
			}
		}
		if err := updateModelPresets(path, func(st *modelPresetStore) (bool, error) {
			st.Presets[name] = preset
			return true, nil
		}); err != nil {
			notifyError(ctx, fmt.Sprintf("Failed to save preset %q: %v", name, err))
			return nil
		}
		notifyInfo(ctx, fmt.Sprintf("Saved model preset %q", name))
		return nil

	case "clear":
		if name != "" {
			notifyWarn(ctx, "Usage: /modelpreset clear")
			return nil
		}
		m.clearModelPreset(ctx)
		return nil

	case "switch":
		if name == "" {
			notifyWarn(ctx, "Usage: /modelpreset switch <name>")
			return nil
		}
		m.applyNamedPreset(ctx, path, name)
		return nil

	case "delete":
		if name == "" {
			notifyWarn(ctx, "Usage: /modelpreset delete <name>")
			return nil
		}
		if err := updateModelPresets(path, func(st *modelPresetStore) (bool, error) {
			if _, ok := st.Presets[name]; !ok {
				return false, errPresetNotFound
			}
			delete(st.Presets, name)
			return true, nil
		}); err != nil {
			if errors.Is(err, errPresetNotFound) {
				notifyWarn(ctx, fmt.Sprintf("Preset not found: %s", name))
			} else {
				notifyError(ctx, fmt.Sprintf("Failed to delete preset %q: %v", name, err))
			}
			return nil
		}
		notifyInfo(ctx, fmt.Sprintf("Deleted model preset %q", name))
		return nil

	default:
		notifyWarn(ctx, modelPresetsUsage)
		return nil
	}
}

// maybeApplyStartupPreset applies `--preset <name>` on session start (omp v19.3.0).
func (m *manager) maybeApplyStartupPreset(ctx sdk.Context) {
	raw, err := ctx.GetFlag("preset")
	if err != nil {
		return
	}
	name, ok := raw.(string)
	if !ok {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	path, err := modelPresetsPath(ctx)
	if err != nil {
		notifyWarn(ctx, fmt.Sprintf("Failed to resolve model presets path for --preset %q: %v", name, err))
		return
	}
	m.applyNamedPreset(ctx, path, name)
}

func (m *manager) applyNamedPreset(ctx sdk.Context, path, name string) {
	st, err := loadModelPresets(path)
	if err != nil {
		notifyError(ctx, err.Error())
		return
	}
	preset, ok := st.Presets[name]
	if !ok {
		notifyWarn(ctx, fmt.Sprintf("Preset not found: %s", name))
		return
	}
	targetModel := preset.Model
	if targetModel == "" && preset.ModelRoles != nil {
		targetModel = preset.ModelRoles["default"]
	}
	// Remember what the session was on before its first switch, for `clear`.
	sid := strictSessionID(ctx)
	var baseline *modelPresetBaseline
	if sid != "" {
		m.mu.Lock()
		known := m.stateLocked(sid).presetBaseline != nil
		m.mu.Unlock()
		if !known {
			baseline = &modelPresetBaseline{model: ctx.ModelQualified()}
			baseline.thinking, _ = ctx.GetThinkingLevel()
			if Setting != nil {
				if roles, ok := Setting(ctx, "modelRoles").(map[string]any); ok {
					baseline.roles = make(map[string]any, len(roles))
					for k, v := range roles {
						baseline.roles[k] = v
					}
				}
			}
		}
	}
	if targetModel != "" {
		switched, err := ctx.SetModelNamed(targetModel)
		if err != nil {
			notifyWarn(ctx, fmt.Sprintf("Failed to switch to preset %q: %v", name, err))
			return
		}
		if !switched {
			notifyWarn(ctx, fmt.Sprintf("Preset %q model unavailable: %s", name, targetModel))
			return
		}
	}
	if preset.DefaultThinkingLevel != "" {
		ctx.SetThinkingLevel(preset.DefaultThinkingLevel)
	}
	if len(preset.ModelRoles) > 0 && SetSetting != nil {
		rolesAny := make(map[string]any, len(preset.ModelRoles))
		for k, v := range preset.ModelRoles {
			rolesAny[k] = v
		}
		_ = SetSetting(ctx, "modelRoles", rolesAny, false)
	}
	if sid != "" {
		m.mu.Lock()
		if st := m.sessions[sid]; st != nil {
			if st.presetBaseline == nil {
				st.presetBaseline = baseline
			}
			st.presetName = name
		}
		m.mu.Unlock()
	}
	if targetModel != "" && preset.DefaultThinkingLevel != "" {
		notifyInfo(ctx, fmt.Sprintf("Switched to model preset %q (%s, thinking: %s)", name, targetModel, preset.DefaultThinkingLevel))
	} else if targetModel != "" {
		notifyInfo(ctx, fmt.Sprintf("Switched to model preset %q (%s)", name, targetModel))
	} else {
		notifyInfo(ctx, fmt.Sprintf("Switched to model preset %q", name))
	}
}

// clearModelPreset implements `/modelpreset clear`: the session leaves its preset
// for the roles, model and thinking level it had before its first switch.
// upstream: packages/coding-agent/src/config/model-presets.ts applyModelPreset(undefined), formatModelPresetSwitch
func (m *manager) clearModelPreset(ctx sdk.Context) {
	sid := strictSessionID(ctx)
	var baseline *modelPresetBaseline
	if sid != "" {
		m.mu.Lock()
		if st := m.sessions[sid]; st != nil {
			baseline = st.presetBaseline
		}
		m.mu.Unlock()
	}
	if baseline == nil {
		notifyInfo(ctx, "Session is on no model preset.")
		return
	}
	if SetSetting != nil {
		roles := baseline.roles
		if roles == nil {
			roles = map[string]any{}
		}
		if err := SetSetting(ctx, "modelRoles", roles, false); err != nil {
			notifyWarn(ctx, fmt.Sprintf("Model preset not cleared: %v", err))
			return
		}
	}
	m.mu.Lock()
	if st := m.sessions[sid]; st != nil {
		st.presetBaseline = nil
		st.presetName = ""
	}
	m.mu.Unlock()
	if baseline.model != "" {
		switched, err := ctx.SetModelNamed(baseline.model)
		if err != nil || !switched {
			reason := "model unavailable: " + baseline.model
			if err != nil {
				reason = err.Error()
			}
			notifyWarn(ctx, fmt.Sprintf("Session left its model preset, but the model was not switched: %s", reason))
			return
		}
	}
	thinking := ""
	if baseline.thinking != "" {
		ctx.SetThinkingLevel(baseline.thinking)
		thinking = " · " + baseline.thinking
	}
	notifyInfo(ctx, fmt.Sprintf("Left model preset; on config roles (%s%s)", baseline.model, thinking))
}
