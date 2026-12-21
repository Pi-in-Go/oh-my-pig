package ompsession

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/lifecycle"
)

// AgentDir resolves the agent config directory (defaults to ~/.omp/agent or $OMP_AGENT_DIR).
var AgentDir = defaultAgentDir

// Setting reads an effective setting key for ctx (wired by wiring.go -> settings.Any).
var Setting func(ctx sdk.Context, key string) any

// JudgeTitleDrift evaluates whether the current session title still fits recent user prompts,
// returning a score in [0, 1] (values < TitleDriftThreshold trigger auto-regeneration).
// Wired optionally or overridden in tests.
var JudgeTitleDrift func(ctx sdk.Context, title string, recentPrompts []string) (float64, bool)

// RegenerateTitle generates a fresh title for the session from recent user prompts.
var RegenerateTitle func(ctx sdk.Context, recentPrompts []string) (string, bool)

type activeSession struct {
	sessionID     string
	sessionFile   string
	lease         *OwnershipLease
	titleSource   TitleSource
	lastKnownName string
	promptsSince  int
	recentPrompts []string
}

type runtimeManager struct {
	mu           sync.Mutex
	sessions     map[string]*activeSession
	historyStore *HistoryStore
	historyDir   string
}

var defaultRuntime = &runtimeManager{
	sessions: make(map[string]*activeSession),
}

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

// Register wires session lifecycle handlers for ownership leases, composer draft
// persistence (save on shutdown/switch, restore on start), prompt history recording,
// line-1 title slot in-place updates, and title drift detection.
func Register(e *sdk.Extension) {
	lifecycle.OnEnd("ompsession", defaultRuntime.releaseSession)
	registerRuntime(e, defaultRuntime)
}

func registerRuntime(e *sdk.Extension, m *runtimeManager) {
	e.OnEvent(sdk.EventSessionStart, m.onSessionStart)
	e.OnEvent(sdk.EventInput, m.onInput)
	e.OnEvent(sdk.EventTurnEnd, m.onTurnEnd)
	e.OnEvent(sdk.EventSessionInfoChanged, m.onSessionInfoChanged)
	e.OnEvent(sdk.EventSessionBeforeSwitch, m.onSessionBeforeSwitch)
	e.OnEvent(sdk.EventSessionShutdown, m.onSessionShutdown)
}

func (m *runtimeManager) ensureHistoryLocked(agentDir string) *HistoryStore {
	if m.historyStore != nil && m.historyDir == agentDir {
		return m.historyStore
	}
	hs, err := OpenHistoryStore(agentDir)
	if err != nil {
		return nil
	}
	m.historyStore = hs
	m.historyDir = agentDir
	return hs
}

// HistoryStoreFor returns the shared prompt history store for AgentDir().
func HistoryStoreFor() *HistoryStore {
	defaultRuntime.mu.Lock()
	defer defaultRuntime.mu.Unlock()
	return defaultRuntime.ensureHistoryLocked(AgentDir())
}

func sessionMetaOf(ctx sdk.Context) (sid, file, cwd string) {
	var zero sdk.Context
	if ctx == zero {
		return "", "", ""
	}
	if id, err := ctx.GetSessionID(); err == nil {
		sid = strings.TrimSpace(id)
	}
	if f, err := ctx.GetSessionFile(); err == nil && f != nil {
		file = strings.TrimSpace(*f)
	}
	cwd = ctx.Cwd()
	return sid, file, cwd
}

func (m *runtimeManager) releaseSession(sid string) {
	if sid == "" {
		return
	}
	m.mu.Lock()
	st := m.sessions[sid]
	delete(m.sessions, sid)
	m.mu.Unlock()
	if st != nil && st.lease != nil {
		st.lease.Release()
	}
	releaseGuardState(sid)
}

func (m *runtimeManager) onSessionStart(ctx sdk.Context, _ map[string]any) (any, error) {
	sid, file, _ := sessionMetaOf(ctx)
	if sid == "" {
		return nil, nil
	}
	agentDir := AgentDir()
	ownersDir := filepath.Join(agentDir, "session-owners")

	var lease *OwnershipLease
	if held, ownerPID := IsSessionOwnedElsewhere(ownersDir, sid); held {
		ctx.Notify(
			"Session is currently open in another process (PID "+itoa(ownerPID)+"); concurrent writes may conflict.",
			"warning",
		)
	} else if l, err := AcquireOwnershipLease(ownersDir, sid); err == nil {
		lease = l
	}

	// Restore persisted composer draft if present and editor is currently empty.
	if file != "" {
		if draft, ok := ConsumeDraft(file); ok && draft != "" {
			if cur, err := ctx.GetEditorText(); err != nil || strings.TrimSpace(cur) == "" {
				ctx.SetEditorText(draft)
			}
		}
	}

	var curName string
	if namePtr, err := ctx.GetSessionName(); err == nil && namePtr != nil {
		curName = strings.TrimSpace(*namePtr)
	}

	m.mu.Lock()
	if prev := m.sessions[sid]; prev != nil && prev.lease != nil {
		prev.lease.Release()
	}
	m.sessions[sid] = &activeSession{
		sessionID:     sid,
		sessionFile:   file,
		lease:         lease,
		titleSource:   TitleSourceAuto,
		lastKnownName: curName,
	}
	m.mu.Unlock()
	return nil, nil
}

func (m *runtimeManager) saveCurrentDraft(ctx sdk.Context, sid string) {
	m.mu.Lock()
	st := m.sessions[sid]
	file := ""
	if st != nil {
		file = st.sessionFile
	}
	m.mu.Unlock()
	if file == "" {
		_, file, _ = sessionMetaOf(ctx)
	}
	if file == "" {
		return
	}
	if text, err := ctx.GetEditorText(); err == nil {
		_ = SaveDraft(file, text)
	}
}

func (m *runtimeManager) onSessionBeforeSwitch(ctx sdk.Context, _ map[string]any) (any, error) {
	sid, _, _ := sessionMetaOf(ctx)
	if sid != "" {
		m.saveCurrentDraft(ctx, sid)
	}
	return nil, nil
}

func (m *runtimeManager) onSessionShutdown(ctx sdk.Context, _ map[string]any) (any, error) {
	sid, _, _ := sessionMetaOf(ctx)
	if sid != "" {
		m.saveCurrentDraft(ctx, sid)
		m.releaseSession(sid)
	}
	return nil, nil
}

// onInput records submitted user prompts into the deduplicated prompt history store
// and tracks recent prompts for title drift checks.
func (m *runtimeManager) onInput(ctx sdk.Context, data map[string]any) (any, error) {
	text, _ := data["text"].(string)
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || strings.HasPrefix(trimmed, "/") {
		return nil, nil
	}
	sid, file, cwd := sessionMetaOf(ctx)
	agentDir := AgentDir()

	m.mu.Lock()
	if hs := m.ensureHistoryLocked(agentDir); hs != nil {
		_ = hs.Add(trimmed, cwd, sid)
	}
	if sid != "" {
		st := m.sessions[sid]
		if st == nil {
			st = &activeSession{sessionID: sid, sessionFile: file, titleSource: TitleSourceAuto}
			m.sessions[sid] = st
		}
		st.promptsSince++
		st.recentPrompts = append(st.recentPrompts, trimmed)
		if len(st.recentPrompts) > 6 {
			st.recentPrompts = st.recentPrompts[len(st.recentPrompts)-6:]
		}
	}
	m.mu.Unlock()
	return nil, nil
}

// onSessionInfoChanged mirrors user/auto session renames into the line-1 fixed-width
// title slot when the session file starts with one, and locks titleSource="user" when
// renamed externally.
func (m *runtimeManager) onSessionInfoChanged(ctx sdk.Context, data map[string]any) (any, error) {
	sid, file, _ := sessionMetaOf(ctx)
	if sid == "" {
		return nil, nil
	}
	name := ""
	if n, ok := data["name"].(string); ok {
		name = strings.TrimSpace(n)
	} else if ptr, err := ctx.GetSessionName(); err == nil && ptr != nil {
		name = strings.TrimSpace(*ptr)
	}
	if name == "" {
		return nil, nil
	}
	m.mu.Lock()
	st := m.sessions[sid]
	if st == nil {
		st = &activeSession{sessionID: sid, sessionFile: file, titleSource: TitleSourceUser}
		m.sessions[sid] = st
	}
	if file == "" {
		file = st.sessionFile
	}
	if name != st.lastKnownName {
		st.lastKnownName = name
		if src, ok := data["titleSource"].(string); ok && src == string(TitleSourceAuto) {
			st.titleSource = TitleSourceAuto
		} else {
			st.titleSource = TitleSourceUser
		}
	}
	src := st.titleSource
	m.mu.Unlock()

	if file != "" {
		_, _ = OverwriteTitleSlotInPlace(file, name, src, time.Now().UTC().Format(time.RFC3339Nano))
	}
	return nil, nil
}

// onTurnEnd runs title drift classification every N user prompts (configured via
// `title.driftInterval`, default 5) and regenerates the title when ShouldRegenerateTitle
// returns true.
func (m *runtimeManager) onTurnEnd(ctx sdk.Context, data map[string]any) (any, error) {
	if sid, _, _ := sessionMetaOf(ctx); sid != "" && data != nil {
		RecordTurnUsageAndMarkers(ctx, sid, data)
	}
	if JudgeTitleDrift == nil || RegenerateTitle == nil {
		return nil, nil
	}
	sid, file, _ := sessionMetaOf(ctx)
	if sid == "" {
		return nil, nil
	}
	interval := 5
	if Setting != nil {
		switch v := Setting(ctx, "title.driftInterval").(type) {
		case int:
			if v > 0 {
				interval = v
			}
		case float64:
			if int(v) > 0 {
				interval = int(v)
			}
		}
	}

	m.mu.Lock()
	st := m.sessions[sid]
	if st == nil || st.promptsSince < interval || st.titleSource == TitleSourceUser {
		m.mu.Unlock()
		return nil, nil
	}
	curTitle := st.lastKnownName
	recent := append([]string(nil), st.recentPrompts...)
	src := st.titleSource
	if file == "" {
		file = st.sessionFile
	}
	st.promptsSince = 0
	m.mu.Unlock()

	if curTitle == "" {
		if ptr, err := ctx.GetSessionName(); err == nil && ptr != nil {
			curTitle = strings.TrimSpace(*ptr)
		}
	}
	if curTitle == "" {
		return nil, nil
	}
	score, ok := JudgeTitleDrift(ctx, curTitle, recent)
	if !ok || !ShouldRegenerateTitle(src, score) {
		return nil, nil
	}
	newTitle, ok := RegenerateTitle(ctx, recent)
	if !ok || strings.TrimSpace(newTitle) == "" {
		return nil, nil
	}
	newTitle = strings.TrimSpace(newTitle)
	if err := ctx.SetSessionName(newTitle); err == nil {
		m.mu.Lock()
		if s := m.sessions[sid]; s != nil {
			s.lastKnownName = newTitle
			s.titleSource = TitleSourceAuto
		}
		m.mu.Unlock()
		if file != "" {
			_, _ = OverwriteTitleSlotInPlace(file, newTitle, TitleSourceAuto, time.Now().UTC().Format(time.RFC3339Nano))
		}
	}
	return nil, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
