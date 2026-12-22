package agents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/jobs"
)

func TestAssembleYieldResultSectionsReplaceComplete(t *testing.T) {
	items := []YieldItem{
		{Data: map[string]any{"verdict": "old", "notes": []any{"stale"}}, HasData: true, Status: "success"},
		{Data: "new", HasData: true, Status: "success", Type: []string{"verdict"}},
		{Data: "fresh-note", HasData: true, Status: "success", Type: []string{"notes"}},
		{Status: "success", Type: "result"},
	}
	shapes := map[string]string{"verdict": "scalar", "notes": "array"}
	got := AssembleYieldResult(items, shapes)
	if got == nil || got.MissingData {
		t.Fatalf("unexpected nil/missing assembled result: %+v", got)
	}
	m, ok := got.Data.(map[string]any)
	if !ok {
		t.Fatalf("expected map data, got %T", got.Data)
	}
	if m["verdict"] != "new" {
		t.Fatalf("verdict = %v, want new", m["verdict"])
	}
	notes, _ := m["notes"].([]any)
	if !slices.Equal(notes, []any{"fresh-note"}) {
		t.Fatalf("notes = %v, want [fresh-note]", notes)
	}
}

func TestEndsRunOnYield(t *testing.T) {
	cases := []struct {
		name        string
		item        YieldItem
		forcedFinal bool
		want        bool
	}{
		{"untyped", YieldItem{Status: "success", Data: map[string]any{"ok": true}}, false, true},
		{"string type", YieldItem{Status: "success", Type: "summary"}, false, true},
		{"incremental", YieldItem{Status: "success", Type: []string{"notes"}}, false, false},
		{"incremental forcedFinal", YieldItem{Status: "success", Type: []string{"notes"}}, true, true},
		{"workpool complete", YieldItem{Status: "success", Type: []string{"item#1"}, Complete: true}, false, true},
		{"aborted section", YieldItem{Status: "aborted", Type: []string{"notes"}}, false, true},
	}
	for _, tc := range cases {
		if got := EndsRunOnYield(tc.item, tc.forcedFinal); got != tc.want {
			t.Errorf("%s: EndsRunOnYield = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSupersedesYieldPassiveVsHolding(t *testing.T) {
	passiveMsg := map[string]any{
		"role":       "custom",
		"customType": jobs.AsyncResultMessageType,
		"details": map[string]any{
			"jobs": []any{
				map[string]any{"jobId": "job-1", "holdsRun": false},
			},
		},
	}
	if SupersedesYield(passiveMsg) {
		t.Fatalf("expected passive-only async-result NOT to supersede yield")
	}

	holdingMsg := map[string]any{
		"role":       "custom",
		"customType": jobs.AsyncResultMessageType,
		"details": map[string]any{
			"jobs": []any{
				map[string]any{"jobId": "job-1", "holdsRun": false},
				map[string]any{"jobId": "job-2"},
			},
		},
	}
	if !SupersedesYield(holdingMsg) {
		t.Fatalf("expected mixed holding+passive async-result to supersede yield")
	}

	if SupersedesYield(map[string]any{"role": "assistant"}) {
		t.Fatalf("expected non-async-result message not to supersede yield")
	}
}

func TestSubagentPreservesYieldOnPassiveAsyncResult(t *testing.T) {
	for _, tc := range []struct {
		name       string
		passive    bool
		wantOutput string
		wantError  bool
	}{
		{name: "passive job preserves yield", passive: true, wantOutput: "FIRST: build started"},
		{name: "holding job supersedes yield", passive: false, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetAllRegistries(t)
			cfg := DefaultConfig()
			cfg.AsyncEnabled = false
			cfg.Structured = true
			rt := NewRuntime(cfg)
			ext := sdk.New("test-passive-subagent-yield")
			RegisterWithRuntime(ext, rt)

			h := startFakeHost(t, ext, fakeHostOptions{
				OnChild: func(h *fakeHost, child *fakeChildState, _ string) error {
					_, errMsg := h.callChildCustomTool(child.id, "yield", map[string]any{
						"data": map[string]any{"report": "FIRST: build started"},
					})
					if errMsg != "" {
						return nil
					}
					jobRow := map[string]any{"jobId": "job-1"}
					if tc.passive {
						jobRow["holdsRun"] = false
					}
					h.emitChildEvent(child, map[string]any{
						"type": "message_start",
						"message": map[string]any{
							"role":       "custom",
							"customType": jobs.AsyncResultMessageType,
							"details":    map[string]any{"jobs": []any{jobRow}},
						},
					})
					h.finishChildWithText(child, "")
					return nil
				},
			})

			res, errMsg := h.callTool("task", map[string]any{
				"context": "Run build check",
				"tasks": []any{
					map[string]any{
						"name":          "Worker",
						"agent":         "task",
						"task":          "check build",
						"solutionSpace": "bounded",
						"outputSchema": map[string]any{
							"type":       "object",
							"properties": map[string]any{"report": map[string]any{"type": "string"}},
							"required":   []string{"report"},
						},
					},
				},
			})
			if errMsg != "" {
				t.Fatalf("task call failed: %s", errMsg)
			}
			content, _ := res["content"].(string)
			if tc.wantError {
				if !strings.Contains(content, SubagentWarningMissingYield) {
					t.Fatalf("expected missing-yield warning after holding job superseded yield, got:\n%s", content)
				}
			} else {
				if !strings.Contains(content, tc.wantOutput) {
					t.Fatalf("expected preserved yield %q, got:\n%s", tc.wantOutput, content)
				}
			}
		})
	}
}

func TestFinalizeSubprocessOutputStringPreservation(t *testing.T) {
	schema := map[string]any{"type": "string"}
	res := FinalizeSubprocessOutput("[]", 0, "", false, false, nil, schema, "strict", "session")
	if res.ExitCode != 0 || res.StructuredOutput == nil || res.StructuredOutput.Data != "[]" {
		t.Fatalf("expected string \"[]\" preserved under string schema, got %+v", res)
	}
}

type stubJob struct {
	id       string
	kind     jobs.Kind
	status   string
	holdsRun bool
	done     chan struct{}
}

func (s *stubJob) ID() string            { return s.id }
func (s *stubJob) Kind() jobs.Kind       { return s.kind }
func (s *stubJob) Label() string         { return s.id }
func (s *stubJob) Started() time.Time    { return time.Now() }
func (s *stubJob) Done() <-chan struct{} { return s.done }
func (s *stubJob) Status() string        { return s.status }
func (s *stubJob) Output() string        { return "" }
func (s *stubJob) Result() string        { return "" }
func (s *stubJob) Cancel()               {}
func (s *stubJob) HoldsRun() bool        { return s.holdsRun }

func TestHeadlessOutputSchemaDefaultDoesNotRegisterYield(t *testing.T) {
	resetAllRegistries(t)
	SetHeadlessOutputSchema(nil)
	t.Cleanup(func() { SetHeadlessOutputSchema(nil) })

	rt := NewRuntime(DefaultConfig())
	ext := sdk.New("test-default-no-yield")
	RegisterWithRuntime(ext, rt)

	h := startFakeHost(t, ext, fakeHostOptions{SessionID: "sess-default"})
	if h.tools["yield"] {
		t.Fatalf("yield tool must NOT be registered when --output-schema is unset")
	}
	h.fireEvent(sdk.EventSessionStart, map[string]any{})
	for _, c := range h.calls {
		if c.Method == "register_tool" {
			if name, _ := c.Args["name"].(string); name == "yield" {
				t.Fatalf("yield tool must NOT be dynamically registered when --output-schema is unset")
			}
		}
	}
}

func TestHeadlessOutputSchemaPrintLifecycle(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"ok":    map[string]any{"type": "boolean"},
			"count": map[string]any{"type": "integer", "minimum": float64(1)},
		},
		"required":             []any{"ok", "count"},
		"additionalProperties": false,
	}

	t.Run("valid yield writes compact JSON and exits 0", func(t *testing.T) {
		resetAllRegistries(t)
		jobs.ResetForTests()
		var stdout, stderr bytes.Buffer
		gotExit := -1
		SetHeadlessOutputSchema(&HeadlessOutputSchemaConfig{
			Enabled:   true,
			Schema:    schema,
			Mode:      "strict",
			PrintMode: "text",
		})
		t.Cleanup(func() { SetHeadlessOutputSchema(nil) })

		rt := NewRuntime(DefaultConfig())
		ext := sdk.New("test-schema-ok")
		drv := &headlessOutputDriver{
			sessions: map[string]*headlessOutputRunState{},
			stdout:   func() io.Writer { return &stdout },
			stderr:   func() io.Writer { return &stderr },
			exitCode: func(c int) { gotExit = c },
		}
		RegisterWithRuntime(ext, rt)
		registerHeadlessOutputSchemaHooks(ext, rt, drv)

		h := startFakeHost(t, ext, fakeHostOptions{SessionID: "sess-ok"})
		h.fireEvent(sdk.EventSessionStart, map[string]any{})
		// Execute yield tool with valid data
		res, errMsg := h.callTool("yield", map[string]any{
			"data": map[string]any{"ok": true, "count": float64(2)},
		})
		if errMsg != "" {
			t.Fatalf("yield failed: %s", errMsg)
		}
		h.fireEvent(sdk.EventToolExecutionEnd, map[string]any{
			"toolName": "yield",
			"isError":  false,
			"result":   map[string]any{"content": res["content"], "details": res["details"]},
		})
		settleRaw := fireEventResult(h, sdk.EventAgentBeforeSettle, map[string]any{"outcome": "completed"})
		if settleRaw != nil {
			if cont, _ := settleRaw["continue"].(bool); cont {
				t.Fatalf("expected no continuation after valid yield, got %+v", settleRaw)
			}
		}
		h.fireEvent(sdk.EventAgentEnd, map[string]any{"messages": []any{map[string]any{"role": "assistant", "stopReason": "stop"}}})
		h.fireEvent(sdk.EventAgentSettled, map[string]any{})

		if gotExit != 0 {
			t.Fatalf("exitCode = %d, want 0 (stderr=%q)", gotExit, stderr.String())
		}
		var parsed map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &parsed); err != nil {
			t.Fatalf("stdout not valid JSON (%q): %v", stdout.String(), err)
		}
		if parsed["ok"] != true || parsed["count"] != float64(2) {
			t.Fatalf("unexpected stdout JSON: %+v", parsed)
		}
	})

	t.Run("reminder ladder pins toolChoice on final attempt and exits 4 if still missing", func(t *testing.T) {
		resetAllRegistries(t)
		jobs.ResetForTests()
		var stdout, stderr bytes.Buffer
		gotExit := -1
		var forcedTool string
		SetForcedToolChoice = func(_, tool string) { forcedTool = tool }
		ClearForcedToolChoice = func(_ string) {}
		t.Cleanup(func() {
			SetHeadlessOutputSchema(nil)
			SetForcedToolChoice = nil
			ClearForcedToolChoice = nil
		})

		SetHeadlessOutputSchema(&HeadlessOutputSchemaConfig{
			Enabled:   true,
			Schema:    schema,
			Mode:      "strict",
			PrintMode: "text",
		})
		rt := NewRuntime(DefaultConfig())
		ext := sdk.New("test-schema-ladder")
		drv := &headlessOutputDriver{
			sessions: map[string]*headlessOutputRunState{},
			stdout:   func() io.Writer { return &stdout },
			stderr:   func() io.Writer { return &stderr },
			exitCode: func(c int) { gotExit = c },
		}
		RegisterWithRuntime(ext, rt)
		registerHeadlessOutputSchemaHooks(ext, rt, drv)

		h := startFakeHost(t, ext, fakeHostOptions{SessionID: "sess-ladder"})
		h.fireEvent(sdk.EventSessionStart, map[string]any{})

		for i := 1; i <= 3; i++ {
			sr := fireEventResult(h, sdk.EventAgentBeforeSettle, map[string]any{"outcome": "completed", "entries": []any{}})
			if sr == nil || sr["continue"] != true {
				t.Fatalf("reminder %d: expected continue=true, got %+v", i, sr)
			}
		}
		if forcedTool != "yield" {
			t.Fatalf("expected SetForcedToolChoice(\"yield\") on 3rd reminder, got %q", forcedTool)
		}
		// 4th settle stops
		if sr := fireEventResult(h, sdk.EventAgentBeforeSettle, map[string]any{"outcome": "completed"}); sr != nil {
			t.Fatalf("expected 4th settle to return nil, got %+v", sr)
		}
		h.fireEvent(sdk.EventAgentSettled, map[string]any{})
		if gotExit != 4 {
			t.Fatalf("exitCode = %d, want 4", gotExit)
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout on failure, got %q", stdout.String())
		}
	})

	t.Run("strict vs permissive mode after 3 schema retries", func(t *testing.T) {
		for _, mode := range []string{"strict", "permissive"} {
			t.Run(mode, func(t *testing.T) {
				resetAllRegistries(t)
				jobs.ResetForTests()
				var stdout, stderr bytes.Buffer
				gotExit := -1
				SetHeadlessOutputSchema(&HeadlessOutputSchemaConfig{
					Enabled:   true,
					Schema:    schema,
					Mode:      mode,
					PrintMode: "text",
				})
				t.Cleanup(func() { SetHeadlessOutputSchema(nil) })

				rt := NewRuntime(DefaultConfig())
				ext := sdk.New("test-schema-mode-" + mode)
				drv := &headlessOutputDriver{
					sessions: map[string]*headlessOutputRunState{},
					stdout:   func() io.Writer { return &stdout },
					stderr:   func() io.Writer { return &stderr },
					exitCode: func(c int) { gotExit = c },
				}
				RegisterWithRuntime(ext, rt)
				registerHeadlessOutputSchemaHooks(ext, rt, drv)

				h := startFakeHost(t, ext, fakeHostOptions{SessionID: "sess-" + mode})
				h.fireEvent(sdk.EventSessionStart, map[string]any{})

				badArgs := map[string]any{"data": map[string]any{"ok": true, "count": float64(0)}}
				for attempt := 0; attempt < 3; attempt++ {
					res, _ := h.callTool("yield", badArgs)
					if isErr, _ := res["is_error"].(bool); !isErr {
						t.Fatalf("attempt %d: expected tool rejection", attempt+1)
					}
				}
				// 4th attempt is accepted with schemaOverridden=true
				res, _ := h.callTool("yield", badArgs)
				if isErr, _ := res["is_error"].(bool); isErr {
					t.Fatalf("4th attempt: expected overridden acceptance, got %+v", res)
				}
				h.fireEvent(sdk.EventToolExecutionEnd, map[string]any{
					"toolName": "yield",
					"isError":  false,
					"result":   map[string]any{"content": res["content"], "details": res["details"]},
				})
				h.fireEvent(sdk.EventAgentSettled, map[string]any{})

				if mode == "strict" {
					if gotExit != 4 {
						t.Fatalf("strict exitCode = %d, want 4", gotExit)
					}
					if stdout.Len() != 0 {
						t.Fatalf("strict expected empty stdout, got %q", stdout.String())
					}
				} else {
					if gotExit != 0 {
						t.Fatalf("permissive exitCode = %d, want 0", gotExit)
					}
					if !strings.Contains(stderr.String(), "Warning: the result does not match --output-schema") {
						t.Fatalf("permissive expected warning on stderr, got %q", stderr.String())
					}
					if !strings.Contains(stdout.String(), `"count":0`) {
						t.Fatalf("permissive expected stdout JSON, got %q", stdout.String())
					}
				}
			})
		}
	})

	t.Run("passive background job allows exit 0 while holding job exits 4", func(t *testing.T) {
		for _, passive := range []bool{true, false} {
			resetAllRegistries(t)
			jobs.ResetForTests()
			var stdout, stderr bytes.Buffer
			gotExit := -1
			SetHeadlessOutputSchema(&HeadlessOutputSchemaConfig{
				Enabled:   true,
				Schema:    schema,
				Mode:      "strict",
				PrintMode: "text",
				WaitAsync: false,
			})
			t.Cleanup(func() { SetHeadlessOutputSchema(nil) })

			rt := NewRuntime(DefaultConfig())
			ext := sdk.New("test-schema-bg")
			drv := &headlessOutputDriver{
				sessions: map[string]*headlessOutputRunState{},
				stdout:   func() io.Writer { return &stdout },
				stderr:   func() io.Writer { return &stderr },
				exitCode: func(c int) { gotExit = c },
			}
			RegisterWithRuntime(ext, rt)
			registerHeadlessOutputSchemaHooks(ext, rt, drv)

			h := startFakeHost(t, ext, fakeHostOptions{SessionID: "sess-bg"})
			h.fireEvent(sdk.EventSessionStart, map[string]any{})

			ch := make(chan struct{})
			defer close(ch)
			jobs.Add("sess-bg", &stubJob{id: "bg_1", kind: jobs.KindBash, status: "running", holdsRun: !passive, done: ch})

			res, _ := h.callTool("yield", map[string]any{
				"data": map[string]any{"ok": true, "count": float64(5)},
			})
			h.fireEvent(sdk.EventToolExecutionEnd, map[string]any{
				"toolName": "yield",
				"isError":  false,
				"result":   map[string]any{"content": res["content"], "details": res["details"]},
			})
			h.fireEvent(sdk.EventAgentSettled, map[string]any{})

			if passive && gotExit != 0 {
				t.Fatalf("passive bg job: gotExit=%d, want 0 (stderr=%q)", gotExit, stderr.String())
			}
			if !passive && gotExit != 4 {
				t.Fatalf("holding bg job: gotExit=%d, want 4", gotExit)
			}
		}
	})
}

func fireEventResult(h *fakeHost, event string, data map[string]any) map[string]any {
	h.t.Helper()
	var merged map[string]any
	for _, id := range h.handlers[event] {
		rawArgs, _ := json.Marshal(data)
		h.mu.Lock()
		h.nextID++
		reqID := fmt.Sprintf("ev-%d", h.nextID)
		ch := make(chan json.RawMessage, 1)
		h.pending[reqID] = ch
		h.mu.Unlock()
		h.write(map[string]any{
			"type": "request",
			"id":   reqID,
			"request": map[string]any{
				"method":     "event",
				"event":      event,
				"handler_id": id,
				"args":       json.RawMessage(rawArgs),
			},
		})
		select {
		case raw := <-ch:
			if len(raw) > 0 && string(raw) != "null" {
				var m map[string]any
				if json.Unmarshal(raw, &m) == nil && len(m) > 0 {
					if rawBR, hasBoundary := m["_pigBoundaryResult"]; hasBoundary {
						if br, ok := rawBR.(map[string]any); ok && len(br) > 0 {
							merged = br
						}
					} else {
						merged = m
					}
				}
			}
		case <-time.After(5 * time.Second):
			h.t.Fatalf("timed out waiting for event %s", event)
		}
	}
	return merged
}
