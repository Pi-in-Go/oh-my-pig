package shell

import "testing"

// omp v19.8.8 treats a recursive or forced rm of the root, a system directory
// or a home root as critical wherever it stands in the command and however the
// command name is quoted. The port used to see only `rm -rf /...` written
// plainly, so these were offered "approve for this session".
// upstream: packages/coding-agent/src/tools/bash.ts (CRITICAL_RM_PATTERN, singleArgvLine)
func TestCriticalRmOfProtectedTargets(t *testing.T) {
	critical := []string{
		"rm -rf /",
		"rm -rf ~",
		"rm -rf ~/",
		"rm -rf ~/*",
		"rm -rf $HOME",
		"rm -rf ${HOME}/",
		`rm -rf "$HOME"`,
		"rm -rf '/etc'",
		"rm -fr /usr",
		"rm -r /Users/someone",
		"rm --recursive /home/someone/",
		"rm -rf /*",
		"rm -rf build ~",
		"rm -rf 'my dir' /var",
		"rm -rf /private/etc",
		`lsp "$(rm -rf ~)"`,
		"echo hi; rm -rf ~",
		"(rm -rf /etc)",
		"'rm' -rf /",
		`r\m -rf /`,
		`"rm" -rf ~`,
		`rm '-rf' ~`,
	}
	for _, command := range critical {
		if !isCriticalBashCommandOrArgv(command) {
			t.Errorf("%q is not critical", command)
		}
	}
	// The older, wider rule stays: omp v19.8.8 no longer flags these two.
	for _, command := range []string{"rm -rf /tmp/x", "npm test && rm -rf /tmp/x"} {
		if !isCriticalBashCommandOrArgv(command) {
			t.Errorf("%q is no longer critical: the port's wider rule was lost", command)
		}
	}
	plain := []string{
		"rm -rf build",
		"rm -rf ./dist",
		"rm -rf node_modules # ~",
		"rm file.txt",
		"rm -rf ~user-notes.txt.bak/x",
		"echo rm -rf",
		"git rm -r --cached vendor",
	}
	for _, command := range plain {
		if isCriticalBashCommandOrArgv(command) {
			t.Errorf("%q is critical", command)
		}
	}
}
