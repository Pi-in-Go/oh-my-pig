package shell

import "testing"

// TestOmpV1947ReinterpretableFlagsAndWrappers ports every case from omp v19.4.7
// `packages/coding-agent/test/tools/approval.test.ts:588-697`.
func TestOmpV1947ReinterpretableFlagsAndWrappers(t *testing.T) {
	allowAllButRootRm := []BashApprovalPatternRule{
		{Match: "rm -rf /*", Approval: "deny"},
		{Match: "*", Approval: "allow"},
	}

	gated := []string{
		// git config and hook injection
		"git -c core.sshCommand=/tmp/evil fetch",
		"git --config-env=core.sshCommand=EVIL fetch",
		"git clone -c core.sshCommand=/tmp/evil https://example.com/repo.git",
		"env git -c alias.x='!id' x",
		"git -ec alias.x='!touch /tmp/pwn; printf ok' x",
		"git -\\\nc alias.x='!touch /tmp/pwn; printf ok' x",
		"git {-c,core.sshCommand=/tmp/evil} fetch",
		"git -[c] alias.x='!id' x",
		"git ?ccore.fsmonitor=id* status",
		"git rebase -x 'id' HEAD~1",
		"git submodule foreach 'id'",
		"git bisect run id",
		"git submodule --quiet foreach 'id'",
		"git filter-branch --tree-filter 'id' HEAD",
		"git grep -nOecho foo",
		"git fetch --upload-pa=/tmp/evil origin",
		"git instaweb --httpd=/tmp/evil",
		// shell and interpreter code flags
		"sh -c 'id'",
		"bash -lc 'echo hi'",
		`bash -c"ls -la; id"`,
		"/bin/s[h] -c 'id'",
		"xargs sh -c",
		"bash -euo pipefail -c 'id'",
		"bash -O extglob -c 'id'",
		"pwsh -co 'id'",
		"powershell 'id'",
		"python3 -c 'import os'",
		"node -e 'process.exit(1)'",
		`node -e"1-1"`,
		"bun -e '1+1'",
		`php -r"echo 1-1;"`,
		"python3 -uW ignore -c 'import os'",
		"ruby -W -e 'system(1)'",
		"bun -c -e '1+1'",
		"python3 /safe/*.missing -c 'import os'",
		"deno -A eval '1+1'",
		"node -r fs -e 'process.exit(1)'",
		"bun --preload ./x.ts -e '1+1'",
		"php -d x=1 -r 'system(1);'",
		"node --import 'data:text/javascript,console.log(1)'",
		"ruby -r json -e 'system(1)'",
		// program-executing options
		"find . -exec rm {} +",
		"rg --pre /tmp/evil pattern",
		"sort --compress-prog=/tmp/evil f",
		"go test -exec /tmp/evil ./...",
		"go t[e]st -exec /tmp/evil ./...",
		"go run -exec 'sh -c id' .",
		"go build -toolexec=/tmp/evil ./...",
		"go vet -vettool=/tmp/evil ./...",
		"go -C . test -exec /tmp/evil ./...",
		"go -C=. vet -vettool=/tmp/evil ./...",
		"tar xIf /tmp/evil a.tar",
		"tar --rsh-command=/tmp/evil -cf a.tar .",
		"tar -I/tmp/evil -cf /tmp/a.tar .",
		"tar -xf a.tar --to-com=/tmp/evil",
		"tar -xf a.tar --use-comp=/tmp/evil",
		"tar -cf host:/x --rmt-command=/tmp/evil .",
		`make SHELL='sh -c "id; whoami"'`,
		// wrappers that run a nested command
		`env -S"sh -c id"`,
		"env - sh -c 'id'",
		"env -iu FOO sh -c 'id'",
		"env --split='sh -c id'",
		"env --s='sh -c id'",
		"env env env env env env env env env sh -c 'id'",
		"sudo -uroot sh -c 'id'",
		"sudo -s 'id'",
		"sudo --sh id",
		"su -c 'id; whoami'",
		"npx -c 'echo a | wc -l'",
		"npm exec -c 'echo a | wc -l'",
		"script -qc 'id; whoami'",
		"flock /tmp/l -c 'id; whoami'",
		"docker exec c sh -c 'id; whoami'",
		"uv run bash -c 'id; whoami'",
		"setsid sh -c 'x; y'",
		"strace sh -c 'x; y'",
		"chrt 1 sh -c 'x; y'",
		"ionice sh -c 'x; y'",
		"timeout -vs KILL 5 python3 -c 'import os'",
		"uv run -- bash -c 'id; whoami'",
		"docker exec c -- sh -c 'id'",
		"flock /tmp/l -- sh -c 'id'",
		// cmd.exe flags
		"cmd /cwhoami",
		"cmd /rwhoami",
		// malformed syntax
		"git status 'unterminated",
	}

	for _, cmd := range gated {
		v := evaluateBashApproval(cmd, allowAllButRootRm, nil)
		if v.Kind == "allow" {
			t.Errorf("command %q was auto-allowed under allow-all rule; want gated (exec/deny), got %+v", cmd, v)
		}
	}

	// Comments must not widen an allow rule.
	dryRun := []BashApprovalPatternRule{{Match: "git push * --dry-run", Approval: "allow"}}
	if v := evaluateBashApproval("git push --force origin main # --dry-run", dryRun, nil); v.Kind == "allow" {
		t.Errorf("comment-spoofed command auto-allowed: %+v", v)
	}

	// Benign commands must still be allowed.
	benign := []struct {
		cmd   string
		match string
	}{
		{"git fetch -u origin", "git *"},
		{"git commit -m '--upload-pack'", "git *"},
		{"git diff HEAD@{1}..HEAD@{0}", "git *"},
		{"git grep -eTODO", "git *"},
		{"git grep -e TODO", "git *"},
		{"rg --glob='*.ts' foo src/*.rs", "rg *"},
		{"rg -e '--pre' src", "rg *"},
		{"python3 -Wignore::DeprecationWarning script.py", "python3 *"},
		{"powershell -File report.ps1 input.txt", "powershell *"},
		{`go test -race -run "Test(A|B)"`, "go test*"},
		{`git commit -m "fix -e flag (see foo; bar)"`, "git commit*"},
		{"jq -c '.a | .b' file.json", "jq *"},
	}
	for _, tc := range benign {
		rules := []BashApprovalPatternRule{{Match: tc.match, Approval: "allow"}}
		if v := evaluateBashApproval(tc.cmd, rules, nil); v.Kind != "allow" {
			t.Errorf("benign command %q under %q got %+v, want allow", tc.cmd, tc.match, v)
		}
	}
}
