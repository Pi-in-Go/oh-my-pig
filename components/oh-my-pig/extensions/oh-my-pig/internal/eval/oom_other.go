//go:build !linux

package eval

// raiseChildOOMScore is a no-op off Linux: only Linux has `oom_score_adj`
// (crates/builtins/src/oom.rs).
func raiseChildOOMScore(_ int) {}
