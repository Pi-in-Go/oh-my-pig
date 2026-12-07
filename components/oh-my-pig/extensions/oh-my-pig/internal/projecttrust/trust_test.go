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
	"github.com/MichaelKinsy/pigpen/oh-my-pig/internal/projecttrust"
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
	t           *testing.T
	nc          net.Conn
	cwd         string
	sessionID   string
	hostTrusted bool
	hostErr     string
	trustCalls  atomic.Int32

	writeMu  sync.Mutex
	mu       sync.Mutex
	handlers map[string][]int
	pending  map[string]chan trustWireFrame
	notifies []string
	nextID   int
	runDone  chan error
}

func startTrustHost(t *testing.T, ext *sdk.Extension, cwd, sessionID string, hostTrusted bool) *trustFakeHost {
	t.Helper()
	hostConn, extConn := net.Pipe()
	h := &trustFakeHost{
		t:           t,
		nc:          hostConn,
		cwd:         cwd,
		sessionID:   sessionID,
		hostTrusted: hostTrusted,
		handlers:    map[string][]int{},
		pending:     map[string]chan trustWireFrame{},
		runDone:     make(chan error, 1),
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
	case "isProjectTrusted":
		h.trustCalls.Add(1)
		if h.hostErr != "" {
			errMsg = h.hostErr
		} else {
			res = map[string]any{"trusted": h.hostTrusted}
		}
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

func canonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err == nil {
		p = abs
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = real
	}
	return filepath.Clean(p)
}

func writeTrustFile(t *testing.T, agentDir string, entries map[string]*bool) {
	t.Helper()
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "trust.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestExplicitTrustHelperRuleAndCaching(t *testing.T) {
	projecttrust.ResetForTests()
	t.Cleanup(projecttrust.ResetForTests)

	agentDir := t.TempDir()
	t.Setenv("PIG_CODING_AGENT_DIR", agentDir)
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)

	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Host answers TRUE, empty trust store -> UNTRUSTED.
	t.Run("host true with empty store is untrusted", func(t *testing.T) {
		projecttrust.ResetForTests()
		ext := sdk.New("pt-1")
		var got bool
		ext.Tool("check", "check", map[string]any{"type": "object"}, func(ctx sdk.Context, _ map[string]any) (any, error) {
			got = projecttrust.IsTrusted(ctx)
			// Second call in same session hits cache (only 1 host call).
			_ = projecttrust.IsTrusted(ctx)
			return sdk.ToolResult{Content: "ok"}, nil
		})
		h := startTrustHost(t, ext, repo, "s1", true)
		if _, err := h.callTool("check", map[string]any{}); err != "" {
			t.Fatalf("callTool: %s", err)
		}
		if got {
			t.Fatal("expected untrusted when trust.json is empty even if host answers true")
		}
		if h.trustCalls.Load() != 1 {
			t.Fatalf("expected 1 cached host isProjectTrusted call, got %d", h.trustCalls.Load())
		}
	})

	// 2. Stored true on ancestor -> TRUSTED for subdir.
	t.Run("stored true on ancestor trusts subdir", func(t *testing.T) {
		projecttrust.ResetForTests()
		tr := true
		writeTrustFile(t, agentDir, map[string]*bool{canonicalPath(parent): &tr})
		ext := sdk.New("pt-2")
		var got bool
		ext.Tool("check", "check", map[string]any{"type": "object"}, func(ctx sdk.Context, _ map[string]any) (any, error) {
			got = projecttrust.IsTrusted(ctx)
			return sdk.ToolResult{Content: "ok"}, nil
		})
		h := startTrustHost(t, ext, sub, "s2", true)
		if _, err := h.callTool("check", map[string]any{}); err != "" {
			t.Fatalf("callTool: %s", err)
		}
		if !got {
			t.Fatal("expected trusted via ancestor entry in trust.json")
		}
	})

	// 3. Stored false on child overrides ancestor true -> UNTRUSTED.
	t.Run("stored false on child overrides ancestor true", func(t *testing.T) {
		projecttrust.ResetForTests()
		tr, fa := true, false
		writeTrustFile(t, agentDir, map[string]*bool{
			canonicalPath(parent): &tr,
			canonicalPath(repo):   &fa,
		})
		ext := sdk.New("pt-3")
		var got bool
		ext.Tool("check", "check", map[string]any{"type": "object"}, func(ctx sdk.Context, _ map[string]any) (any, error) {
			got = projecttrust.IsTrusted(ctx)
			return sdk.ToolResult{Content: "ok"}, nil
		})
		h := startTrustHost(t, ext, sub, "s3", true)
		if _, err := h.callTool("check", map[string]any{}); err != "" {
			t.Fatalf("callTool: %s", err)
		}
		if got {
			t.Fatal("expected stored false on nearer ancestor to deny trust")
		}
	})

	// 4. Host answers FALSE even with stored true -> UNTRUSTED.
	t.Run("host false overrides stored true", func(t *testing.T) {
		projecttrust.ResetForTests()
		tr := true
		writeTrustFile(t, agentDir, map[string]*bool{canonicalPath(repo): &tr})
		ext := sdk.New("pt-4")
		var got bool
		ext.Tool("check", "check", map[string]any{"type": "object"}, func(ctx sdk.Context, _ map[string]any) (any, error) {
			got = projecttrust.IsTrusted(ctx)
			return sdk.ToolResult{Content: "ok"}, nil
		})
		h := startTrustHost(t, ext, repo, "s4", false)
		if _, err := h.callTool("check", map[string]any{}); err != "" {
			t.Fatalf("callTool: %s", err)
		}
		if got {
			t.Fatal("expected host false to deny trust")
		}
	})

	// 5. defaultProjectTrust: "always" trusts when undecided, but stored false still denies.
	t.Run("defaultProjectTrust always", func(t *testing.T) {
		projecttrust.ResetForTests()
		alwaysAgentDir := t.TempDir()
		t.Setenv("PIG_CODING_AGENT_DIR", alwaysAgentDir)
		t.Setenv("PI_CODING_AGENT_DIR", alwaysAgentDir)
		if err := os.WriteFile(filepath.Join(alwaysAgentDir, "settings.json"), []byte(`{"defaultProjectTrust":"always"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if !projecttrust.IsStoredTrusted(repo, alwaysAgentDir) {
			t.Fatal("expected defaultProjectTrust=always to trust undecided repo")
		}
		fa := false
		writeTrustFile(t, alwaysAgentDir, map[string]*bool{canonicalPath(repo): &fa})
		if projecttrust.IsStoredTrusted(repo, alwaysAgentDir) {
			t.Fatal("expected explicit stored false to override defaultProjectTrust=always")
		}
	})
}

func TestStartupWarningShownOnceByKindAndCount(t *testing.T) {
	projecttrust.ResetForTests()
	t.Cleanup(projecttrust.ResetForTests)

	agentDir := t.TempDir()
	t.Setenv("PIG_CODING_AGENT_DIR", agentDir)
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)

	repo := t.TempDir()
	// Populate multiple Class A project files.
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
	h := startTrustHost(t, ext, repo, "warn-sess", true)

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
		"Untrusted project: ignored",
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
