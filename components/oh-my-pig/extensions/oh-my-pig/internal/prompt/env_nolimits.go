//go:build !linux

package prompt

// resourceLimitEntries is empty off Linux: cgroups are a Linux feature.
func resourceLimitEntries() []EnvEntry { return nil }
