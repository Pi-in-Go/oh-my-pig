//go:build linux

package shell

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// A started child's score is raised and inherited by what it runs; this
// process keeps its own (crates/builtins/src/oom.rs
// children_are_raised_and_the_parent_is_not).
func TestRaiseChildOOMScoreRaisesTheChildOnly(t *testing.T) {
	before, err := os.ReadFile("/proc/self/oom_score_adj")
	if err != nil {
		t.Skip("no /proc/self/oom_score_adj")
	}
	cmd := exec.Command("/bin/sh", "-c", "read _; /bin/cat /proc/self/oom_score_adj")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	RaiseChildOOMScore(cmd.Process.Pid)
	_, _ = stdin.Write([]byte("\n"))
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "1000" {
		t.Fatalf("child's child has oom_score_adj %q, want 1000", got)
	}
	after, _ := os.ReadFile("/proc/self/oom_score_adj")
	if string(after) != string(before) {
		t.Fatalf("the parent's score changed: %q -> %q", before, after)
	}
}
