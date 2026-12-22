package snapcompact

import "testing"

// upstream: packages/snapcompact/src/snapcompact.ts providerFrameBudget (ffcfb95ef4),
// packages/snapcompact/test/snapcompact.test.ts
func TestProviderFrameBudgetIsHalfTheImageBudget(t *testing.T) {
	cases := []struct {
		name   string
		target ModelTarget
		want   int
	}{
		{"groq: five images, two frames", ModelTarget{Provider: "groq", ID: "x"}, 2},
		{"cursor claude: twenty images", ModelTarget{Provider: "cursor", ID: "claude-sonnet-5"}, 10},
		{"bedrock: ninety images", ModelTarget{Provider: "amazon-bedrock", ID: "x"}, 45},
		{"openai: two hundred images, capped at the default", ModelTarget{Provider: "openai", ID: "x"}, MaxFramesDefault},
		{"anthropic 200k: one hundred images", ModelTarget{Provider: "anthropic", ID: "x", ContextWindow: 200_000}, 50},
		{"unknown: the floor of five", ModelTarget{Provider: "nobody", ID: "x"}, 2},
	}
	for _, tc := range cases {
		if got := ProviderFrameBudget(tc.target); got != tc.want {
			t.Errorf("%s: ProviderFrameBudget = %d, want %d", tc.name, got, tc.want)
		}
	}
	// The archive cap follows it.
	shape := ResolveShape(ModelTarget{Provider: "groq", ID: "x"}, "auto")
	if got := ComputeMaxFrames(ModelTarget{Provider: "groq", ID: "x"}, shape, 0, 0); got != 2 {
		t.Errorf("ComputeMaxFrames without a context window = %d, want 2", got)
	}
}

// upstream: packages/catalog/src/compat/rules/providers/stencil.kdl
func TestStencilBudgetsApplyOnItsOwnHostOnly(t *testing.T) {
	own := ModelTarget{Provider: "stencil", ID: "anthropic/claude-sonnet-5-6", BaseURL: "https://cloud.stencil.so"}
	if got := ProviderImageBudget(own); got != 90 {
		t.Errorf("image budget = %d, want 90", got)
	}
	if got := FrameDataBytesBudget(own); got != 58720256/2 {
		t.Errorf("frame byte budget = %d", got)
	}
	for _, base := range []string{"https://proxy.example.com/v1", "http://cloud.stencil.so", "https://cloud.stencil.so.evil.example"} {
		other := ModelTarget{Provider: "stencil", ID: "x", BaseURL: base}
		if ProviderImageBudget(other) != DefaultProviderImageBudget || FrameDataBytesBudget(other) != DefaultFrameDataBytesBudget {
			t.Errorf("%s got Stencil's budgets", base)
		}
	}
}

// omp's default order gained `spotlight` and `smolscan`; neither runs here, and neither may stop the walk
// before `snapcompact` or stand in for a summary.
func TestMethodOrderPassesOverMethodsThePortDoesNotRun(t *testing.T) {
	if want, _ := wantsSnapcompactForMethodOrder(DefaultMethodOrder, "", ""); !want {
		t.Errorf("default order %v does not reach snapcompact", DefaultMethodOrder)
	}
	if want, _ := wantsSnapcompactForMethodOrder([]string{"spotlight", "smolscan", "shake", "snapcompact", "soft"}, "", ""); !want {
		t.Error("spotlight, smolscan or shake stopped the walk before snapcompact")
	}
	if want, _ := wantsSnapcompactForMethodOrder([]string{"spotlight", "smolscan", "soft", "snapcompact"}, "", ""); want {
		t.Error("soft before snapcompact must leave the summary to the host")
	}
	if want, _ := wantsSnapcompactForMethodOrder([]string{"spotlight", "smolscan"}, "", ""); want {
		t.Error("an order without snapcompact must not run it")
	}
}
