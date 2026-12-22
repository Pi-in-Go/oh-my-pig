package modes

import (
	"strings"
	"testing"
)

// omp 19.8.x: the workflow notice names `todo` only when the tool is active.
func TestWorkflowNoticeTodoLineFollowsTools(t *testing.T) {
	const line = "- Multi-phase work: capture in `todo`.\n"
	const next = "- Each pool item: self-contained target"
	without := RenderWorkflowNotice(DefaultMagicKeywordContext([]string{"eval"}))
	if strings.Contains(without, "`todo`") {
		t.Fatalf("workflow notice names todo without the tool")
	}
	if !strings.Contains(without, "<execution>\n"+next) {
		t.Fatalf("execution block malformed without todo:\n%s", without)
	}
	with := RenderWorkflowNotice(DefaultMagicKeywordContext([]string{"eval", "todo"}))
	if !strings.Contains(with, "<execution>\n"+line+next) {
		t.Fatalf("execution block malformed with todo:\n%s", with)
	}
}
