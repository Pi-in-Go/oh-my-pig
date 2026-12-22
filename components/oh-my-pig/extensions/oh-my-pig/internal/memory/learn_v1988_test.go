package memory

import (
	"os"
	"testing"

	"github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/autolearn"
)

// upstream: packages/coding-agent/src/tools/learn.ts requestedSkill (46b0feb3e7)
func TestLearnBlankSkillPlaceholderIsLessonOnly(t *testing.T) {
	agentDir, _ := setupMemoryTestEnv(t, map[string]any{
		SettingMemoryBackend:     BackendLocal,
		autolearn.SettingEnabled: true,
	})
	var zero sdk.Context
	refreshed := 0
	RefreshSkills = func(sdk.Context) error {
		refreshed++
		return nil
	}

	res, err := ExecuteLearn(zero, LearnParams{
		Memory: "Prefer table tests for parsers",
		Skill:  &LearnSkillPayload{Action: "create", Name: "", Description: "  ", Body: "\n"},
	})
	if err != nil {
		t.Fatalf("a blank skill placeholder must not fail the lesson: %v", err)
	}
	if res.IsError || res.Content != "Lesson stored." {
		t.Fatalf("got isError=%v content=%q", res.IsError, res.Content)
	}
	if details, _ := res.Details.(map[string]any); details["skill"] != nil {
		t.Fatalf("details = %#v", res.Details)
	}
	if refreshed != 0 {
		t.Fatalf("skills refreshed %d times for a lesson-only call", refreshed)
	}
	if entries, _ := os.ReadDir(autolearn.ManagedSkillsDir(agentDir)); len(entries) != 0 {
		t.Fatalf("a managed skill was written: %v", entries)
	}

	// One non-blank field still goes to skill validation.
	if _, err := ExecuteLearn(zero, LearnParams{
		Memory: "Another lesson",
		Skill:  &LearnSkillPayload{Action: "create", Body: "1. Do it."},
	}); err == nil {
		t.Fatal("a skill with a body and no name must still be validated and refused")
	}
	if RequestedSkill(nil) != nil {
		t.Fatal("nil stays nil")
	}
}
