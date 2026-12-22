//go:build !linux

package shell

// RaiseChildOOMScore is a no-op off Linux: only Linux has `oom_score_adj`
// (crates/builtins/src/oom.rs).
func RaiseChildOOMScore(_ int) {}
