package ssh

import (
	"os"
	"testing"
)

// TestMain clears the agent-directory overrides: the user ssh.json path follows them, so a test run inside a
// PiG session (which exports them) would otherwise read and write that session's directory.
func TestMain(m *testing.M) {
	for _, k := range []string{"PIG_CODING_AGENT_DIR", "PI_CODING_AGENT_DIR", "PIG_HOME", "OMP_AGENT_DIR"} {
		os.Unsetenv(k)
	}
	os.Exit(m.Run())
}
