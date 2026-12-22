package ompsession

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

type fakeSessionHost struct {
	t           *testing.T
	nc          net.Conn
	mu          sync.Mutex
	cwd         string
	sessionID   string
	sessionFile string
	sessionName string
	editorText  string
	notices     []string
	handlers    map[string]int
	pending     map[string]chan json.RawMessage
	nextID      int
	writeMu     sync.Mutex
	runDone     chan error
	customCall  func(method string, args map[string]any) (any, bool)
}

type fakeWireFrame struct {
	Type     string `json:"type"`
	ID       string `json:"id,omitempty"`
	Register *struct {
		Handlers []struct {
			Event     string `json:"event"`
			HandlerID int    `json:"handler_id"`
		} `json:"handlers"`
	} `json:"register,omitempty"`
	Response *struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"response,omitempty"`
	Call *struct {
		Method string          `json:"method"`
		Args   json.RawMessage `json:"args"`
	} `json:"call,omitempty"`
}

func startFakeSessionHost(t *testing.T, ext *sdk.Extension, cwd, sid, sfile string) *fakeSessionHost {
	t.Helper()
	hostSide, extSide := net.Pipe()
	h := &fakeSessionHost{
		t:           t,
		nc:          hostSide,
		cwd:         cwd,
		sessionID:   sid,
		sessionFile: sfile,
		handlers:    make(map[string]int),
		pending:     make(map[string]chan json.RawMessage),
		runDone:     make(chan error, 1),
	}
	go func() { h.runDone <- ext.RunWithConn(extSide) }()

	regFrame := h.readFrame()
	if regFrame.Register != nil {
		for _, hd := range regFrame.Register.Handlers {
			h.handlers[hd.Event] = hd.HandlerID
		}
	}
	state, _ := json.Marshal(map[string]any{"hasUI": true})
	h.writeFrame(map[string]any{"type": "ready", "ready": map[string]any{
		"session_name": sid,
		"cwd":          cwd,
		"mode":         "tui",
		"width":        100,
		"height":       40,
		"state":        json.RawMessage(state),
	}})
	go h.readLoop()
	t.Cleanup(func() {
		_ = hostSide.Close()
		<-h.runDone
	})
	return h
}

func (h *fakeSessionHost) writeFrame(v any) {
	b, _ := json.Marshal(v)
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
	h.writeMu.Lock()
	_, _ = h.nc.Write(hdr[:])
	_, _ = h.nc.Write(b)
	h.writeMu.Unlock()
}

func (h *fakeSessionHost) readFrame() fakeWireFrame {
	var hdr [4]byte
	if _, err := io.ReadFull(h.nc, hdr[:]); err != nil {
		return fakeWireFrame{}
	}
	n := binary.BigEndian.Uint32(hdr[:])
	buf := make([]byte, n)
	if _, err := io.ReadFull(h.nc, buf); err != nil {
		return fakeWireFrame{}
	}
	var f fakeWireFrame
	_ = json.Unmarshal(buf, &f)
	return f
}

func (h *fakeSessionHost) readLoop() {
	for {
		f := h.readFrame()
		if f.Type == "" {
			return
		}
		switch f.Type {
		case "response":
			h.mu.Lock()
			ch := h.pending[f.ID]
			delete(h.pending, f.ID)
			h.mu.Unlock()
			if ch != nil && f.Response != nil {
				ch <- f.Response.Result
			}
		case "call":
			if f.Call != nil {
				res := h.handleHostCall(f.Call.Method, f.Call.Args)
				h.writeFrame(map[string]any{
					"type":        "call_result",
					"id":          f.ID,
					"call_result": map[string]any{"result": res},
				})
			}
		}
	}
}

func (h *fakeSessionHost) handleHostCall(method string, raw json.RawMessage) any {
	var args map[string]any
	_ = json.Unmarshal(raw, &args)
	h.mu.Lock()
	defer h.mu.Unlock()
	switch method {
	case "getSessionID", "session.getID", "session_get_id", "get_session_id":
		return map[string]any{"sessionId": h.sessionID, "session_id": h.sessionID}
	case "getSessionFile", "session.getFile", "session_get_file":
		return map[string]any{"sessionFile": h.sessionFile, "file": h.sessionFile}
	case "getSessionName", "session.getName", "session_get_name":
		if h.sessionName == "" {
			return map[string]any{}
		}
		return map[string]any{"name": h.sessionName}
	case "setSessionName", "session.setName", "session_set_name":
		if n, ok := args["name"].(string); ok {
			h.sessionName = n
		}
		return map[string]any{"ok": true}
	case "ui.getEditorText", "getEditorText":
		return map[string]any{"text": h.editorText}
	case "ui.setEditorText", "setEditorText":
		if txt, ok := args["text"].(string); ok {
			h.editorText = txt
		}
		return map[string]any{"ok": true}
	case "ui.notify", "notify":
		if msg, ok := args["message"].(string); ok {
			h.notices = append(h.notices, msg)
		}
		return map[string]any{"ok": true}
	default:
		if h.customCall != nil {
			if out, ok := h.customCall(method, args); ok {
				return out
			}
		}
		return map[string]any{}
	}
}

func (h *fakeSessionHost) emit(event string, data map[string]any) {
	h.t.Helper()
	hid, ok := h.handlers[event]
	if !ok {
		h.t.Fatalf("no handler registered for %q", event)
	}
	h.mu.Lock()
	h.nextID++
	id := "ev-" + itoa(h.nextID)
	ch := make(chan json.RawMessage, 1)
	h.pending[id] = ch
	h.mu.Unlock()
	evJSON, _ := json.Marshal(data)
	h.writeFrame(map[string]any{
		"type": "request",
		"id":   id,
		"request": map[string]any{
			"method":     "event",
			"event":      event,
			"handler_id": hid,
			"args":       json.RawMessage(evJSON),
		},
	})
	<-ch
}

func (h *fakeSessionHost) runCommand(name, args string) {
	h.t.Helper()
	h.mu.Lock()
	h.nextID++
	id := "cmd-" + itoa(h.nextID)
	ch := make(chan json.RawMessage, 1)
	h.pending[id] = ch
	h.mu.Unlock()
	h.writeFrame(map[string]any{
		"type": "request",
		"id":   id,
		"request": map[string]any{
			"method": "command",
			"tool":   name,
			"args":   json.RawMessage(`"` + args + `"`),
		},
	})
	<-ch
}

func TestWiredSessionLifecycleDraftLeaseHistoryTitleDriftAndPin(t *testing.T) {
	agentDir := t.TempDir()
	cwd := t.TempDir()
	sessFile := filepath.Join(agentDir, "sess-wired.jsonl")

	// Seed session file with a valid 256-byte line-1 title slot.
	slot, err := FormatTitleSlot("Initial Auto Title", TitleSourceAuto, "2026-12-06T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessFile, append(slot, []byte(`{"type":"session","id":"sess-wired"}`+"\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	// Pre-save a draft to verify restore on session_start.
	if err := SaveDraft(sessFile, "restored draft text"); err != nil {
		t.Fatal(err)
	}

	origAgentDir := AgentDir
	origSetting := Setting
	origJudge := JudgeTitleDrift
	origRegen := RegenerateTitle
	t.Cleanup(func() {
		AgentDir = origAgentDir
		Setting = origSetting
		JudgeTitleDrift = origJudge
		RegenerateTitle = origRegen
	})
	AgentDir = func() string { return agentDir }
	Setting = func(_ sdk.Context, key string) any {
		if key == "title.driftInterval" {
			return 2
		}
		return nil
	}
	JudgeTitleDrift = func(_ sdk.Context, _ string, _ []string) (float64, bool) {
		return 0.2, true // < 0.5 triggers drift regeneration
	}
	RegenerateTitle = func(_ sdk.Context, _ []string) (string, bool) {
		return "Drifted New Title", true
	}

	m := &runtimeManager{sessions: make(map[string]*activeSession)}
	ext := sdk.New("test-ompsession-wired")
	registerRuntime(ext, m)

	h := startFakeSessionHost(t, ext, cwd, "sess-wired", sessFile)
	h.sessionName = "Initial Auto Title"

	// 1. session_start acquires ownership lease and restores persisted draft into editor.
	h.emit(sdk.EventSessionStart, map[string]any{})
	h.mu.Lock()
	gotDraft := h.editorText
	h.mu.Unlock()
	if gotDraft != "restored draft text" {
		t.Fatalf("session_start did not restore draft: got %q", gotDraft)
	}
	ownersDir := filepath.Join(agentDir, "session-owners")
	if _, err := os.Stat(ownerLeasePath(ownersDir, "sess-wired")); err != nil {
		t.Fatalf("ownership lease not created on session_start: %v", err)
	}

	// 2. EventInput records prompt history and feeds title-drift counter.
	h.emit(sdk.EventInput, map[string]any{"text": "refactor payment retries"})
	h.emit(sdk.EventInput, map[string]any{"text": "add idempotency keys"})
	hs, err := OpenHistoryStore(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if hits := hs.Search(HistoryQuery{Query: "idempotency", Cwd: cwd}); len(hits) != 1 {
		t.Fatalf("EventInput did not persist prompt history: %+v", hits)
	}

	// 3. EventTurnEnd triggers title drift regeneration and updates line-1 title slot in place.
	h.emit(sdk.EventTurnEnd, map[string]any{})
	h.mu.Lock()
	gotName := h.sessionName
	h.mu.Unlock()
	if gotName != "Drifted New Title" {
		t.Fatalf("EventTurnEnd did not regenerate drifted title: got %q", gotName)
	}
	rawFile, _ := os.ReadFile(sessFile)
	rec, ok := ParseTitleSlot(string(rawFile[:TitleSlotSize]))
	if !ok || rec.Title != "Drifted New Title" {
		t.Fatalf("line-1 title slot not updated in place: %+v", rec)
	}

	// 4. Pin store toggles pin in session-pins.json.
	if pinned, err := TogglePin(agentDir, "sess-wired"); err != nil || !pinned || !LoadPins(agentDir)["sess-wired"] {
		t.Fatalf("TogglePin did not pin sess-wired: pinned=%v err=%v", pinned, err)
	}

	// 5. session_shutdown saves current editor draft and releases ownership lease.
	h.mu.Lock()
	h.editorText = "unsent goodbye draft"
	h.mu.Unlock()
	h.emit(sdk.EventSessionShutdown, map[string]any{})
	if saved, ok := ConsumeDraft(sessFile); !ok || saved != "unsent goodbye draft" {
		t.Fatalf("session_shutdown did not save draft: (%q, %v)", saved, ok)
	}
	if _, err := os.Stat(ownerLeasePath(ownersDir, "sess-wired")); !os.IsNotExist(err) {
		t.Fatalf("session_shutdown did not release ownership lease: err=%v", err)
	}
}
