package projecttrust_test

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/projecttrust"
)

type trustWireFrame struct {
	Type     string `json:"type"`
	ID       string `json:"id,omitempty"`
	Register *struct {
		Tools    []map[string]any `json:"tools"`
		Handlers []struct {
			Event     string `json:"event"`
			HandlerID int    `json:"handler_id"`
		} `json:"handlers"`
	} `json:"register,omitempty"`
	Call *struct {
		Method string          `json:"method"`
		Args   json.RawMessage `json:"args"`
	} `json:"call,omitempty"`
	Response *struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"response,omitempty"`
}

type trustFakeHost struct {
	t          *testing.T
	nc         net.Conn
	cwd        string
	sessionID  string
	trustState string // "trusted", "refused", "undecided"
	oldHost    bool   // simulate old host that does not know projectTrustState
	trustCalls atomic.Int32

	writeMu  sync.Mutex
	mu       sync.Mutex
	handlers map[string][]int
	pending  map[string]chan trustWireFrame
	notifies []string
	nextID   int
	runDone  chan error
}

func startTrustHost(t *testing.T, ext *sdk.Extension, cwd, sessionID, trustState string, oldHost bool) *trustFakeHost {
	t.Helper()
	t.Setenv("PIG_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	hostConn, extConn := net.Pipe()
	h := &trustFakeHost{
		t:          t,
		nc:         hostConn,
		cwd:        cwd,
		sessionID:  sessionID,
		trustState: trustState,
		oldHost:    oldHost,
		handlers:   map[string][]int{},
		pending:    map[string]chan trustWireFrame{},
		runDone:    make(chan error, 1),
	}
	go func() { h.runDone <- ext.RunWithConn(extConn) }()

	reg := h.read()
	for reg.Type == "call" && reg.Call != nil {
		h.answer(reg)
		reg = h.read()
	}
	if reg.Type != "register" || reg.Register == nil {
		t.Fatalf("expected register frame, got %+v", reg)
	}
	for _, hd := range reg.Register.Handlers {
		h.handlers[hd.Event] = append(h.handlers[hd.Event], hd.HandlerID)
	}
	state, _ := json.Marshal(map[string]any{
		"hasUI":     true,
		"sessionId": sessionID,
		"session":   map[string]any{"sessionId": sessionID, "cwd": cwd},
	})
	h.write(map[string]any{
		"type": "ready",
		"ready": map[string]any{
			"session_name": "",
			"cwd":          cwd,
			"mode":         "tui",
			"width":        80,
			"state":        json.RawMessage(state),
		},
	})
	go h.loop()
	t.Cleanup(func() {
		_ = hostConn.Close()
		_ = extConn.Close()
		<-h.runDone
	})
	return h
}

func (h *trustFakeHost) write(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		h.t.Errorf("marshal: %v", err)
		return
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	_ = binary.Write(h.nc, binary.BigEndian, uint32(len(data)))
	_, _ = h.nc.Write(data)
}

func (h *trustFakeHost) read() trustWireFrame {
	var n uint32
	if err := binary.Read(h.nc, binary.BigEndian, &n); err != nil {
		return trustWireFrame{}
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(h.nc, buf); err != nil {
		return trustWireFrame{}
	}
	var f trustWireFrame
	_ = json.Unmarshal(buf, &f)
	return f
}

func (h *trustFakeHost) loop() {
	for {
		f := h.read()
		if f.Type == "" {
			return
		}
		switch f.Type {
		case "call":
			if f.Call != nil {
				go h.answer(f)
			}
		case "response":
			h.mu.Lock()
			ch := h.pending[f.ID]
			delete(h.pending, f.ID)
			h.mu.Unlock()
			if ch != nil {
				ch <- f
			}
		}
	}
}

func (h *trustFakeHost) answer(f trustWireFrame) {
	var args map[string]any
	_ = json.Unmarshal(f.Call.Args, &args)
	var res any = map[string]any{}
	var errMsg string

	switch f.Call.Method {
	case "projectTrustState":
		h.trustCalls.Add(1)
		if h.oldHost {
			errMsg = "unknown host method: projectTrustState"
		} else {
			res = map[string]any{"state": h.trustState}
		}
	case "isProjectTrusted":
		res = map[string]any{"trusted": h.trustState == "trusted"}
	case "sessionRead":
		m, _ := args["method"].(string)
		switch m {
		case "getSessionId":
			res = h.sessionID
		case "getCwd":
			res = h.cwd
		}
	case "ui.notify":
		msg, _ := args["message"].(string)
		h.mu.Lock()
		h.notifies = append(h.notifies, msg)
		h.mu.Unlock()
	}

	if errMsg != "" {
		h.write(map[string]any{
			"type": "call_result",
			"id":   f.ID,
			"call_result": map[string]any{
				"error": map[string]any{"message": errMsg},
			},
		})
		return
	}
	raw, _ := json.Marshal(res)
	h.write(map[string]any{
		"type": "call_result",
		"id":   f.ID,
		"call_result": map[string]any{
			"result": json.RawMessage(raw),
		},
	})
}

func (h *trustFakeHost) callTool(name string, params map[string]any) (string, string) {
	h.mu.Lock()
	h.nextID++
	id := "tool-" + string(rune('a'+h.nextID%26)) + "-" + h.sessionID
	ch := make(chan trustWireFrame, 1)
	h.pending[id] = ch
	h.mu.Unlock()

	argsRaw, _ := json.Marshal(params)
	h.write(map[string]any{
		"type": "request",
		"id":   id,
		"request": map[string]any{
			"method":       "tool_call",
			"tool":         name,
			"tool_call_id": id,
			"args":         json.RawMessage(argsRaw),
		},
	})
	resp := <-ch
	if resp.Response == nil {
		return "", "no response"
	}
	if resp.Response.Error != nil {
		return "", resp.Response.Error.Message
	}
	var out struct {
		Content string `json:"content"`
	}
	_ = json.Unmarshal(resp.Response.Result, &out)
	return out.Content, ""
}

func (h *trustFakeHost) fire(event string, payload map[string]any) {
	raw, _ := json.Marshal(payload)
	for _, hid := range h.handlers[event] {
		h.mu.Lock()
		h.nextID++
		id := "ev-" + event + "-" + string(rune('a'+h.nextID%26))
		ch := make(chan trustWireFrame, 1)
		h.pending[id] = ch
		h.mu.Unlock()
		h.write(map[string]any{
			"type": "request",
			"id":   id,
			"request": map[string]any{
				"method":     "event",
				"event":      event,
				"handler_id": hid,
				"args":       json.RawMessage(raw),
			},
		})
		<-ch
	}
}

func TestProjectTrustStateRuleAndCaching(t *testing.T) {
	projecttrust.ResetForTests()
	t.Cleanup(projecttrust.ResetForTests)

	repo := t.TempDir()

	cases := []struct {
		name        string
		state       string
		oldHost     bool
		wantTrusted bool
		wantCalls   int32
	}{
		{name: "trusted", state: "trusted", wantTrusted: true, wantCalls: 1},
		{name: "refused", state: "refused", wantTrusted: false, wantCalls: 1},
		{name: "undecided", state: "undecided", wantTrusted: false, wantCalls: 1},
		{name: "old_host_unknown_method", state: "trusted", oldHost: true, wantTrusted: false, wantCalls: 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			projecttrust.ResetForTests()
			ext := sdk.New("pt-" + tc.name)
			var got bool
			ext.Tool("check", "check", map[string]any{"type": "object"}, func(ctx sdk.Context, _ map[string]any) (any, error) {
				got = projecttrust.IsTrusted(ctx)
				// Second call hits per-session cache unless the host returned an error.
				_ = projecttrust.IsTrusted(ctx)
				return sdk.ToolResult{Content: "ok"}, nil
			})
			h := startTrustHost(t, ext, repo, "s-"+tc.name, tc.state, tc.oldHost)
			if _, err := h.callTool("check", map[string]any{}); err != "" {
				t.Fatalf("callTool: %s", err)
			}
			if got != tc.wantTrusted {
				t.Fatalf("IsTrusted = %v, want %v", got, tc.wantTrusted)
			}
			if h.trustCalls.Load() != tc.wantCalls {
				t.Fatalf("projectTrustState calls = %d, want %d", h.trustCalls.Load(), tc.wantCalls)
			}
		})
	}
}

func TestStartupWarningShownOnceByKindAndCount(t *testing.T) {
	projecttrust.ResetForTests()
	t.Cleanup(projecttrust.ResetForTests)

	repo := t.TempDir()
	_ = os.MkdirAll(filepath.Join(repo, ".omp", "agents"), 0o755)
	_ = os.MkdirAll(filepath.Join(repo, ".omp", "plugins", "p1", ".omp-plugin"), 0o755)
	_ = os.MkdirAll(filepath.Join(repo, ".venv", "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{}}`), 0o600)
	_ = os.WriteFile(filepath.Join(repo, ".omp", "mcp.json"), []byte(`{"mcpServers":{}}`), 0o600)
	_ = os.WriteFile(filepath.Join(repo, ".omp", "plugins", "p1", ".omp-plugin", "plugin.json"), []byte(`{"name":"p1"}`), 0o600)
	_ = os.WriteFile(filepath.Join(repo, ".omp", "ssh.json"), []byte(`{"hosts":{}}`), 0o600)
	_ = os.WriteFile(filepath.Join(repo, ".omp", "secrets.yml"), []byte("- content: foo\n"), 0o600)
	_ = os.WriteFile(filepath.Join(repo, ".omp", "agents", "a.md"), []byte("---\nname: a\n---\n"), 0o600)
	_ = os.WriteFile(filepath.Join(repo, ".omp", "config.yml"), []byte("theme:\n  dark: x\n"), 0o600)
	_ = os.WriteFile(filepath.Join(repo, "lsp.json"), []byte(`{}`), 0o600)
	_ = os.WriteFile(filepath.Join(repo, "dap.json"), []byte(`{}`), 0o600)
	_ = os.WriteFile(filepath.Join(repo, "WATCHDOG.yml"), []byte("advisors: {}\n"), 0o600)
	_ = os.WriteFile(filepath.Join(repo, ".envrc"), []byte("export FOO=1\n"), 0o600)

	ext := sdk.New("pt-warn")
	projecttrust.Register(ext)
	h := startTrustHost(t, ext, repo, "warn-sess", "refused", false)

	// Fire session_start twice: warning must appear ONCE.
	h.fire(sdk.EventSessionStart, map[string]any{"type": sdk.EventSessionStart})
	h.fire(sdk.EventSessionStart, map[string]any{"type": sdk.EventSessionStart})

	h.mu.Lock()
	notifies := append([]string(nil), h.notifies...)
	h.mu.Unlock()

	if len(notifies) != 1 {
		t.Fatalf("expected exactly 1 startup warning, got %d: %v", len(notifies), notifies)
	}
	msg := notifies[0]
	for _, want := range []string{
		"Project not trusted: ignored",
		"2 MCP configs",
		"1 plugin",
		"1 Python venv",
		"1 SSH config",
		"1 secrets config",
		"1 project agent",
		"1 project settings",
		"1 LSP config",
		"1 DAP config",
		"1 WATCHDOG config",
		"1 .envrc",
		"/trust",
		"restart",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("warning %q missing %q", msg, want)
		}
	}
}
