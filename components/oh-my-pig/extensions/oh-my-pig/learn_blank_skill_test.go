package ohmypig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/approval"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/autolearn"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/memory"
)

// The approval tier of `learn` and the tool itself must read a blank `skill`
// the same way: a skill is never written unless the write-tier prompt for it
// was shown. Driven through the assembled extension: host argument
// validation, the approval gate on tool_call, then the real tool.
func TestLearnBlankSkillIsALessonAndWritesNoSkill(t *testing.T) {
	type row struct {
		name      string
		skill     any
		omitSkill bool
		lesson    bool   // the call must store the lesson and no skill
		wantSkill string // managed skill expected on disk, "" for none
		// hostRefuses: the schema requires `action`, so the host refuses the
		// call before the gate or the tool sees it.
		hostRefuses bool
	}
	rows := []row{
		{name: "three blank strings", skill: map[string]any{"name": "", "description": "", "body": ""}, hostRefuses: true, lesson: true},
		{name: "whitespace only", skill: map[string]any{"action": "update", "name": " \t", "description": "\n", "body": "  "}, lesson: true},
		{name: "blank with action", skill: map[string]any{"action": "create", "name": "", "description": "", "body": ""}, lesson: true},
		{name: "null", skill: nil, lesson: true},
		{name: "no skill key", omitSkill: true, lesson: true},
		{name: "named skill", skill: map[string]any{"action": "create", "name": "deploy-notes", "description": "when deploying", "body": "Check the release notes."}, wantSkill: "deploy-notes"},
		{name: "name only", skill: map[string]any{"action": "create", "name": "x-only", "description": "", "body": ""}},
		{name: "field missing", skill: map[string]any{"description": "", "body": ""}},
		{name: "null name", skill: map[string]any{"name": nil, "description": "", "body": ""}},
		{name: "numeric name", skill: map[string]any{"name": 1, "description": "", "body": ""}},
		{name: "blank string", skill: "  "},
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			fakeHome := t.TempDir()
			agentDir := filepath.Join(fakeHome, ".pig", "agent")
			t.Setenv("HOME", fakeHome)
			t.Setenv("USERPROFILE", fakeHome)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))
			t.Setenv("PIG_CODING_AGENT_DIR", agentDir)
			t.Setenv("PI_CODING_AGENT_DIR", agentDir)
			if err := os.MkdirAll(agentDir, 0o755); err != nil {
				t.Fatal(err)
			}
			writeConfig := func(_ *testing.T, _ string, body string) {
				if err := os.WriteFile(filepath.Join(agentDir, "config.yml"), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			writeConfig(t, fakeHome, "autolearn:\n  enabled: true\nmemory:\n  backend: local\ntools:\n  approvalMode: always-ask\n")

			var mu sync.Mutex
			var prompts []string
			h := startFakeHost(t, Extension(), fakeHostOptions{
				SessionID: "sess-learn-blank-" + strings.ReplaceAll(tc.name, " ", "-"),
				Cwd:       t.TempDir(),
				Mode:      "tui",
				HasUI:     true,
				FakeHome:  fakeHome,
				SelectAnswer: func(title string, options []string) (string, bool) {
					mu.Lock()
					prompts = append(prompts, title)
					mu.Unlock()
					for _, option := range options {
						if strings.HasPrefix(option, "Approve") {
							return option, true
						}
					}
					return "", false
				},
			})
			h.emitEvent(sdk.EventSessionStart, nil)
			h.emitBeforeAgentStart()

			args := map[string]any{"memory": "Run the linter before every commit in this repository."}
			if !tc.omitSkill {
				args["skill"] = tc.skill
			}
			raw, err := h.callTool("learn", "call-1", args)

			mu.Lock()
			var learnPrompts []string
			for _, p := range prompts {
				if strings.HasPrefix(p, "Allow tool: learn") {
					learnPrompts = append(learnPrompts, p)
				}
			}
			mu.Unlock()

			var written []string
			entries, _ := os.ReadDir(autolearn.ManagedSkillsDir(agentDir))
			for _, entry := range entries {
				written = append(written, entry.Name())
			}
			// The rule that must never break, whatever the row expects.
			if len(written) > 0 && len(learnPrompts) == 0 {
				t.Fatalf("skill %v was written without an approval prompt", written)
			}
			if tc.wantSkill == "" && len(written) > 0 {
				t.Fatalf("no skill expected, found %v", written)
			}
			if tc.wantSkill != "" && (len(written) != 1 || written[0] != tc.wantSkill) {
				t.Fatalf("skills on disk = %v, want %q (err %v, result %s)", written, tc.wantSkill, err, raw)
			}
			// With memory.backend local every `learn` is a write and asks (the
			// port is stricter than omp here), so each call that ran was prompted.
			if err == nil && len(learnPrompts) == 0 {
				t.Fatalf("learn ran without a prompt under always-ask: %s", raw)
			}
			if tc.lesson {
				if err != nil {
					if tc.hostRefuses {
						return
					}
					t.Fatalf("lesson-only call failed: %v", err)
				}
				if out := decodeToolOutcome(t, raw); out.IsError || !strings.Contains(string(raw), `"content":"Lesson stored."`) {
					t.Fatalf("lesson-only call did not store just the lesson: %s", raw)
				}
			}
		})
	}
}

// The same call must not be a lesson to the approval gate and a skill to the
// tool. The reverse (a needless prompt) is allowed.
func TestLearnSkillTierAgreesWithTheTool(t *testing.T) {
	for _, raw := range []string{
		`{"memory":"m"}`,
		`{"memory":"m","skill":null}`,
		`{"memory":"m","skill":{"name":"","description":"","body":""}}`,
		`{"memory":"m","skill":{"action":"create","name":" ","description":"\t","body":"\n"}}`,
		`{"memory":"m","skill":{"action":"create","name":"x","description":"","body":""}}`,
		`{"memory":"m","skill":{"action":"create","name":"","description":"d","body":""}}`,
		`{"memory":"m","skill":{"action":"create","name":"","description":"","body":"b"}}`,
		`{"memory":"m","skill":{"description":"","body":""}}`,
		`{"memory":"m","skill":{"name":null,"description":"","body":""}}`,
		`{"memory":"m","skill":{"name":1,"description":"","body":""}}`,
		`{"memory":"m","skill":{"name":"","description":"","body":"","action":"create","extra":"x"}}`,
		`{"memory":"m","skill":{}}`,
		`{"memory":"m","skill":"  "}`,
		`{"memory":"m","skill":"named"}`,
		`{"memory":"m","skill":[]}`,
		`{"memory":"m","skill":true}`,
		`{"memory":"m","skill":{"name":"\u00a0","description":"","body":""}}`,
		`{"memory":"m","skill":{"name":"\u200b","description":"","body":""}}`,
	} {
		var input map[string]any
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			t.Fatal(err)
		}
		gateSaysSkill := approval.EvaluateToolDecision(sdk.Context{}, "learn", input).Tier != approval.TierRead
		var params memory.LearnParams
		toolSaysSkill := json.Unmarshal([]byte(raw), &params) == nil && memory.RequestedSkill(params.Skill) != nil
		if toolSaysSkill && !gateSaysSkill {
			t.Errorf("%s: the tool would write a skill the gate treats as a lesson", raw)
		}
	}
}
