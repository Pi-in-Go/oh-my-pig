package toolcmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/lifecycle"
)

// upstream: packages/coding-agent/test/tool-command-host.test.ts
// ("checks a path-named field typed as %s only if it can hold a path",
// "runs an MCP search after cd", "forwards the shell directory into an MCP
// tool's cwd marked x-omp-path: cwd")

func guardSchema(t *testing.T, props string) json.RawMessage {
	t.Helper()
	return json.RawMessage(`{"type":"object","properties":` + props + `}`)
}

func twoDirs(t *testing.T) (session, elsewhere string) {
	t.Helper()
	session = t.TempDir()
	elsewhere = filepath.Join(t.TempDir(), "sub")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	return session, elsewhere
}

func TestShellCwdGuardSkipsFieldsThatCannotHoldAPath(t *testing.T) {
	session, elsewhere := twoDirs(t)
	cases := []struct {
		name     string
		property string
		args     map[string]any
		refused  bool
	}{
		{"a number", `{"type":"integer"}`, map[string]any{}, false},
		{"a boolean", `{"type":"boolean"}`, map[string]any{}, false},
		{"a nullable number", `{"anyOf":[{"type":"number"},{"type":"null"}]}`, map[string]any{}, false},
		{"a string enum", `{"enum":["all","one"]}`, map[string]any{}, true},
		{"an array of strings", `{"type":"array","items":{"type":"string"}}`, map[string]any{}, true},
		{"a nullable string", `{"type":["string","null"]}`, map[string]any{}, true},
		{"untyped", `{}`, map[string]any{}, true},
		{"a number given explicitly", `{"type":"number"}`, map[string]any{"max_per_file": float64(3)}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			schema := guardSchema(t, `{"max_per_file":`+tc.property+`}`)
			what, refused := applyShellCwd(tc.args, schema, false, elsewhere, session)
			if refused != tc.refused {
				t.Fatalf("refused = %v (%q), want %v", refused, what, tc.refused)
			}
		})
	}
}

func TestShellCwdGuardPathValues(t *testing.T) {
	session, elsewhere := twoDirs(t)
	schema := guardSchema(t, `{"path":{"type":"string"}}`)
	cases := []struct {
		name    string
		args    map[string]any
		shell   string
		want    string
		refused bool
	}{
		{"relative path after cd", map[string]any{"path": "input.txt"}, elsewhere, "--path input.txt", true},
		{"omitted path after cd", map[string]any{}, elsewhere, "--path (omitted)", true},
		{"absolute path after cd", map[string]any{"path": filepath.Join(session, "a")}, elsewhere, "", false},
		{"home path after cd", map[string]any{"path": "~/a"}, elsewhere, "", false},
		{"url after cd", map[string]any{"path": "https://example.com/a"}, elsewhere, "", false},
		{"host:port is no filesystem path", map[string]any{"path": "localhost:8080/"}, elsewhere, "", false},
		{"relative path in the session directory", map[string]any{"path": "input.txt"}, session, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			what, refused := applyShellCwd(tc.args, schema, false, tc.shell, session)
			if refused != tc.refused || what != tc.want {
				t.Fatalf("got (%q, %v), want (%q, %v)", what, refused, tc.want, tc.refused)
			}
		})
	}
}

func TestShellCwdGuardSymlinkAliasIsTheSameDirectory(t *testing.T) {
	session := t.TempDir()
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(session, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	schema := guardSchema(t, `{"path":{"type":"string"}}`)
	if what, refused := applyShellCwd(map[string]any{"path": "a"}, schema, false, link, session); refused {
		t.Fatalf("alias of the session directory refused %q", what)
	}
}

func TestShellCwdGuardOptOutAndForwarding(t *testing.T) {
	session, elsewhere := twoDirs(t)

	// `"x-omp-path": false` marks a path-named field that is not local.
	remote := guardSchema(t, `{"path":{"type":"string","x-omp-path":false}}`)
	if what, refused := applyShellCwd(map[string]any{"path": "src/a.ts"}, remote, false, elsewhere, session); refused {
		t.Fatalf("opted-out field refused %q", what)
	}

	// `"x-omp-path": "cwd"` receives the shell directory when omitted.
	forward := guardSchema(t, `{"cwd":{"type":"string","x-omp-path":"cwd"},"path":{"type":"string"}}`)
	args := map[string]any{"path": "input.txt"}
	if what, refused := applyShellCwd(args, forward, false, elsewhere, session); refused {
		t.Fatalf("forwarding tool refused %q", what)
	}
	if !reflect.DeepEqual(args, map[string]any{"cwd": elsewhere, "path": "input.txt"}) {
		t.Fatalf("args = %v", args)
	}
	// An absolute cwd the caller supplied is kept.
	args = map[string]any{"cwd": session, "path": "input.txt"}
	if _, refused := applyShellCwd(args, forward, false, elsewhere, session); refused || args["cwd"] != session {
		t.Fatalf("explicit cwd changed or refused: %v", args)
	}
	// A parameter merely named `cwd` is not forwarded into.
	plain := guardSchema(t, `{"cwd":{"type":"string"}}`)
	args = map[string]any{}
	if what, refused := applyShellCwd(args, plain, false, elsewhere, session); !refused || what != "--cwd (omitted)" {
		t.Fatalf("got (%q, %v)", what, refused)
	}
}

func TestShellCwdGuardLeavesMCPArgumentsToTheServer(t *testing.T) {
	session, elsewhere := twoDirs(t)
	search := guardSchema(t, `{"query":{"type":"string"},"areaPath":{"type":"string"}}`)
	for _, args := range []map[string]any{
		{"query": "hello"},
		{"query": "hello", "areaPath": `Fabrikam\Web`},
	} {
		if what, refused := applyShellCwd(args, search, true, elsewhere, session); refused {
			t.Fatalf("MCP tool refused %q", what)
		}
		// The same call on a local tool is refused: the MCP exemption is what lets it through.
		if _, refused := applyShellCwd(args, search, false, elsewhere, session); !refused {
			t.Fatalf("local tool with args %v was not refused", args)
		}
	}
	// An MCP tool's explicit opt-in still gets the shell directory.
	runner := guardSchema(t, `{"cwd":{"type":"string","x-omp-path":"cwd"},"paths":{"type":"string"}}`)
	args := map[string]any{"paths": "a.test.ts"}
	if _, refused := applyShellCwd(args, runner, true, elsewhere, session); refused {
		t.Fatal("MCP forwarding tool refused")
	}
	if !reflect.DeepEqual(args, map[string]any{"cwd": elsewhere, "paths": "a.test.ts"}) {
		t.Fatalf("args = %v", args)
	}
	if !isMCPTool("mcp__areafix__search", "") || !isMCPTool("search", "mcp:areafix") || isMCPTool("lsp", "builtin") {
		t.Fatal("isMCPTool")
	}
}

// A mounted tool command run from a shell that left the session directory is
// refused before the tool runs, with omp's message and exit code 2.
func TestShellCwdGuardRefusesThroughTheCommandHost(t *testing.T) {
	ResetForTests()
	lifecycle.ResetForTests()
	t.Cleanup(func() {
		ResetForTests()
		lifecycle.ResetForTests()
	})
	Mountable("look", func(sdk.Context) bool { return true })
	executed := 0
	ext := sdk.New("test-cwd-guard")
	Register(ext)
	elsewhere := t.TempDir()
	ext.Tool("bash", "Shell.", sdk.Schema{
		"type":       "object",
		"properties": map[string]any{"command": map[string]any{"type": "string"}, "cwd": map[string]any{"type": "string"}},
	}, func(ctx sdk.Context, params map[string]any) (any, error) {
		cmd, _ := params["command"].(string)
		cwd, _ := params["cwd"].(string)
		dr := TryDirectWithOptions(ctx, cmd, DirectOptions{Cwd: cwd, Timeout: 5 * time.Second})
		return map[string]any{"output": dr.Output, "exitCode": dr.ExitCode, "handled": dr.Handled}, nil
	})
	host := startFakeHost(t, ext, fakeHostOptions{
		sessionID: "cwd-guard-1",
		allTools: []sdk.ToolInfo{
			{Name: "bash", Description: "Shell.", Exposure: sdk.ToolExposureDirect, Parameters: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}}}`)},
			{Name: "look", Description: "Looks.", Exposure: sdk.ToolExposureCodemode, Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)},
		},
		activeTools: []string{"bash"},
		executeTool: func(_ context.Context, callerID, name string, args map[string]any) sdk.AgentToolCallOutcome {
			executed++
			return sdk.AgentToolCallOutcome{
				ToolCall: sdk.ToolCall{Type: "toolCall", ID: callerID + "/1", Name: name, Arguments: args},
				Result:   sdk.AgentToolResult{Content: []sdk.ToolResultContent{{Type: "text", Text: "looked"}}},
			}
		},
	})
	if _, errMsg := host.emitEvent(sdk.EventSessionStart, nil); errMsg != "" {
		t.Fatalf("session_start: %s", errMsg)
	}
	run := func(command, cwd string) map[string]any {
		t.Helper()
		raw, errMsg := host.callTool("bash", map[string]any{"command": command, "cwd": cwd})
		if errMsg != "" {
			t.Fatalf("bash: %s", errMsg)
		}
		var res map[string]any
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := run("look --path input.txt", elsewhere)
	out, _ := res["output"].(string)
	if res["exitCode"] != float64(2) || executed != 0 || !strings.Contains(out, "look: `--path input.txt` would resolve against the session directory `") || !strings.Contains(out, "; pass an absolute path or cd back first") {
		t.Fatalf("relative path after cd: executed=%d res=%v", executed, res)
	}
	res = run("look --path "+filepath.Join(elsewhere, "input.txt"), elsewhere)
	if res["exitCode"] != float64(0) || executed != 1 {
		t.Fatalf("absolute path after cd: executed=%d res=%v", executed, res)
	}
	res = run("look --path input.txt", "")
	if res["exitCode"] != float64(0) || executed != 2 {
		t.Fatalf("relative path in the session directory: executed=%d res=%v", executed, res)
	}
}
