package advisor

import (
	"strings"
	"testing"
)

// The advisor's system prompt is omp's prompts/advisor/system.md: before
// v19.8.8 the port sent only its first 21 lines, without the <critical> and
// <completeness> sections that say when to stay silent and what each severity
// means.
func TestAdvisorSystemPromptIsWholeUpstreamText(t *testing.T) {
	got := buildAdvisorSystemPrompt(3, " shared ", "", []string{"<watchdog/>"})
	for _, want := range []string{
		"User, code-quality, robustness advocate; peer-shadow main agent.",
		"- Surface commentary via `advise`: max 3 non-blockers/update (`blocker` exempt).",
		"<critical>\nAdvise only on concrete technical risk",
		"NEVER raise backwards compatibility unless user or standing project rule explicitly requires it:",
		"<completeness>\n**`nit`**",
		"MAY suggest approach/fix after enough exploration for confidence. Offer better designs, not only warning.\n\nshared\n\n<watchdog/>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("system prompt lacks %q", want)
		}
	}
	// Nothing the port does not do: it sends no mid-turn update heading and
	// renders no labelled tool results.
	for _, absent := range []string{"{{", "in progress — more steps follow", "Ask input", "Tool result"} {
		if strings.Contains(got, absent) {
			t.Errorf("system prompt mentions %q", absent)
		}
	}
	if !strings.Contains(renderAdvisorSystemPrompt(0), "max 4 non-blockers/update") {
		t.Errorf("a zero budget should read as omp's default of 4")
	}
}
