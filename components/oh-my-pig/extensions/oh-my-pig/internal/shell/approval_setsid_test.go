package shell

import "testing"

// A command started through `setsid` is judged as the command itself, as with
// `nohup`: the launcher must not hide a flag that runs other code.
// upstream: packages/coding-agent/src/tools/bash-approval-policy.ts (v19.4.10, EXEC_LAUNCHERS)
func TestSetsidGetsTheDecisionOfTheCommandItRuns(t *testing.T) {
	ruleSets := [][]BashApprovalPatternRule{
		{{Match: "rm -rf /*", Approval: "deny"}, {Match: "*", Approval: "allow"}},
		{{Match: "git *", Approval: "allow"}},
		{{Match: "*", Approval: "allow"}},
		nil,
	}
	inner := []string{
		"git -c core.sshCommand=/tmp/evil fetch",
		"git status",
		"git rebase -x 'id' HEAD~1",
		"python3 -c 'import os'",
		"python3 script.py",
		"node -e 'process.exit(1)'",
		"find . -exec rm {} +",
		"find . -name x",
		"rg --pre /tmp/evil pattern",
		"rg pattern src",
		"sort --compress-prog=/tmp/evil f",
		"env git -c alias.x='!id' x",
		"ls -la",
		"rm -rf /",
	}
	differs := false
	for _, rules := range ruleSets {
		for _, cmd := range inner {
			want := evaluateBashApproval(cmd, rules, nil)
			for _, launcher := range []string{"setsid ", "nohup "} {
				got := evaluateBashApproval(launcher+cmd, rules, nil)
				// A rule written for the bare command need not match the
				// launcher form, so that form may be stricter, never looser.
				if got.Kind == "allow" && want.Kind != "allow" {
					t.Errorf("%q is allowed but %q is %q", launcher+cmd, cmd, want.Kind)
				}
			}
			if want.Kind != "allow" {
				differs = true
			}
		}
	}
	if !differs {
		t.Fatal("no case is gated: the test compares nothing")
	}
}
