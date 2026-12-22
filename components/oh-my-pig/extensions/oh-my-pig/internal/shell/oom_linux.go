//go:build linux

package shell

import (
	"os"
	"strconv"
)

// childOOMScoreAdj is the `oom_score_adj` of the processes spawned for the
// model (crates/builtins/src/oom.rs CHILD_SCORE_ADJ): under memory pressure the
// kernel kills a runaway command before the agent that started it.
const childOOMScoreAdj = "1000"

// RaiseChildOOMScore raises the `oom_score_adj` of a just-started child, which
// its descendants inherit. Raising a score needs no privilege; failures are
// ignored.
//
// omp writes the score in the forked child before `exec`. Go has no pre-exec
// hook, so this runs right after Start returns, which is after the child's
// `exec` and before the shell or interpreter has read its script: a child the
// command forks later inherits the raised score.
func RaiseChildOOMScore(pid int) {
	if pid <= 0 {
		return
	}
	f, err := os.OpenFile("/proc/"+strconv.Itoa(pid)+"/oom_score_adj", os.O_WRONLY, 0)
	if err != nil {
		return
	}
	_, _ = f.WriteString(childOOMScoreAdj)
	_ = f.Close()
}
