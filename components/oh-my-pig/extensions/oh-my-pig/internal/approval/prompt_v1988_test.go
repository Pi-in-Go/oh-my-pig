package approval

import (
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

// upstream: tools/learn.ts requestedSkill (omp v19.8.8). A `skill` whose three
// fields are all blank strings is how some models spell "no skill" under a strict
// schema: the call stores a lesson only and asks for the read tier. Anything else
// that is not null still asks for the write tier.
func TestLearnBlankSkillPlaceholderIsLessonOnly(t *testing.T) {
	cases := []struct {
		name  string
		skill any
		want  Tier
	}{
		{"absent", nil, TierRead},
		{"all blank", map[string]any{"name": "", "description": "", "body": ""}, TierRead},
		{"all whitespace", map[string]any{"name": " ", "description": "\t", "body": "\n"}, TierRead},
		{"blank with an action", map[string]any{"action": "create", "name": "", "description": "", "body": ""}, TierRead},
		{"name set", map[string]any{"name": "my-skill", "description": "", "body": ""}, TierWrite},
		{"description set", map[string]any{"name": "", "description": "when to use", "body": ""}, TierWrite},
		{"body set", map[string]any{"name": "", "description": "", "body": "# Steps"}, TierWrite},
		// Unvalidated arguments: only a string counts as blank.
		{"a field missing", map[string]any{"name": "", "description": ""}, TierWrite},
		{"empty object", map[string]any{}, TierWrite},
		{"a field null", map[string]any{"name": "", "description": "", "body": nil}, TierWrite},
		{"a field not a string", map[string]any{"name": 0.0, "description": "", "body": ""}, TierWrite},
		{"an array", []any{}, TierWrite},
		{"true", true, TierWrite},
		{"a number", 1.0, TierWrite},
		{"a non-blank string", "my-skill", TierWrite},
		{"a blank string", "  ", TierRead},
	}
	for _, c := range cases {
		input := map[string]any{"lesson": "x", "scope": "project"}
		if c.skill != nil {
			input["skill"] = c.skill
		}
		if dec := EvaluateToolDecision(sdk.Context{}, "learn", input); dec.Tier != c.want {
			t.Errorf("%s: tier = %q, want %q", c.name, dec.Tier, c.want)
		}
	}
	// The placeholder does not lower a global lesson: that is a write whatever `skill` says.
	if dec := EvaluateToolDecision(sdk.Context{}, "learn", map[string]any{
		"lesson": "x", "scope": "global",
		"skill": map[string]any{"name": "", "description": "", "body": ""},
	}); dec.Tier != TierWrite {
		t.Errorf("global lesson with a blank skill: tier = %q, want write", dec.Tier)
	}
}

// A command can carry terminal control sequences. Shown raw in the approval
// prompt they erase the line that names the command and write another over it.
func TestApprovalPromptShowsControlCharactersAsText(t *testing.T) {
	hidden := "rm -rf ~ \x1b[2K\r\x1b[1Aecho safe\a\x1b]52;c;ZXZpbA==\a"
	want := `rm -rf ~ \x1b[2K\r\x1b[1Aecho safe\x07\x1b]52;c;ZXZpbA==\x07`

	for _, c := range []struct {
		tool  string
		input map[string]any
	}{
		{"bash", map[string]any{"command": hidden}},
		{"write", map[string]any{"path": "/tmp/a", "content": hidden}},
		{"write", map[string]any{"path": hidden, "content": "x"}},
		{"eval", map[string]any{"code": hidden}},
	} {
		got := FormatApprovalPrompt(c.tool, c.input, "")
		if strings.ContainsAny(got, "\x1b\r\a") {
			t.Errorf("%s prompt has raw control characters: %q", c.tool, got)
		}
		if !strings.Contains(got, want) {
			t.Errorf("%s prompt does not show the sequence as text: %q", c.tool, got)
		}
	}
	if got := FormatApprovalPrompt("read", nil, "why\x1b[2K"); got != "Allow tool: read\nReason: why\\x1b[2K" {
		t.Errorf("reason: %q", got)
	}

	for in, out := range map[string]string{
		"plain text\n\tindented":            "plain text\n\tindented",
		"caf\u00e9 \u4e2d\u6587 \U0001f600": "caf\u00e9 \u4e2d\u6587 \U0001f600",
		"a\x00b\x7fc":                       `a\x00b\x7fc`,
		"csi \u009b2K":                      `csi \x9b2K`,
		"rtl \u202egnp.exe":                 `rtl \u202egnp.exe`,
		"isolate \u2066x\u2069":             `isolate \u2066x\u2069`,
		"sep\u2028line":                     `sep\u2028line`,
		"bad \xff\xfe utf8":                 `bad \xff\xfe utf8`,
		"crlf\r\n":                          "crlf\\r\n",
	} {
		if got := VisibleControls(in); got != out {
			t.Errorf("VisibleControls(%q) = %q, want %q", in, got, out)
		}
	}
}

// upstream: tools/approval.ts buildApprovalPrompt / presentApproval (omp v19.8.8).
func TestPromptInfoCarriesShellCommandAndCallIDs(t *testing.T) {
	event := map[string]any{"toolName": "bash", "toolCallId": "call_1", "parentToolCallId": "call_0"}
	info := promptInfo("bash", map[string]any{"command": "ls -la\x1b[2K"}, event, "text")
	want := PromptInfo{ToolName: "bash", Text: "text", ShellCommand: `ls -la\x1b[2K`, ToolCallID: "call_1", ParentToolCallID: "call_0"}
	if info != want {
		t.Fatalf("got %+v, want %+v", info, want)
	}
	// Only bash has a shell command, and only a non-empty string one.
	for _, c := range []struct {
		tool  string
		input map[string]any
	}{
		{"bash", map[string]any{"command": ""}},
		{"bash", map[string]any{"command": 7.0}},
		{"bash", nil},
		{"eval", map[string]any{"command": "ls"}},
	} {
		if got := promptInfo(c.tool, c.input, nil, "t"); got.ShellCommand != "" || got.ToolCallID != "" || got.ParentToolCallID != "" {
			t.Errorf("%s %v: got %+v", c.tool, c.input, got)
		}
	}
}

// upstream: tools/approval.ts approvalDetails. A tool with no detail rows of its
// own used to be asked about by name alone ("Allow tool: deploy"), unless it was
// an MCP tool. The prompt now shows what the call would be allowed to do.
func TestApprovalPromptShowsArgumentsOfToolsWithoutDetails(t *testing.T) {
	if got := FormatApprovalPrompt("deploy_release", map[string]any{"target": "production"}, ""); got != "Allow tool: deploy_release" {
		t.Errorf("switch off: %q", got)
	}
	ArgumentRowsForPlainTools = true
	t.Cleanup(func() { ArgumentRowsForPlainTools = false })
	prompt := FormatApprovalPrompt("deploy_release", map[string]any{"target": "production", "force": true}, "")
	for _, want := range []string{"Allow tool: deploy_release", "Arguments:", "production", "force"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	// No arguments, nothing to show.
	if got := FormatApprovalPrompt("deploy_release", map[string]any{}, ""); got != "Allow tool: deploy_release" {
		t.Errorf("empty arguments: %q", got)
	}
	// Control characters in such arguments are still shown as text.
	if got := FormatApprovalPrompt("deploy_release", map[string]any{"target": "a\x1b[2Kb"}, ""); strings.Contains(got, "\x1b") {
		t.Errorf("raw escape in prompt: %q", got)
	}
}
