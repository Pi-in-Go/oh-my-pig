package urls

// omp v19.8.8 removed the `out://` reply channel and the `out.enabled`
// setting. The handler, its prompt and its write scope are gone; the two
// symbols below remain only because code outside this package still names
// them, and do nothing.
// upstream: packages/coding-agent/src/internal-urls/out-protocol.ts (deleted)

// OutPolicy is unused.
//
// Deprecated: out:// was removed in omp v19.8.8.
type OutPolicy struct {
	Enabled  bool
	Subagent bool
}

// SetOutPolicyProvider does nothing.
//
// Deprecated: out:// was removed in omp v19.8.8.
func SetOutPolicyProvider(func(c Context) OutPolicy) {}

// ResetOutPolicyForTests does nothing.
//
// Deprecated: out:// was removed in omp v19.8.8.
func ResetOutPolicyForTests() {}
