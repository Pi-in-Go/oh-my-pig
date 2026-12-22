//go:build linux

package prompt

import (
	"bytes"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// resourceLimitEntries reports the cgroup limits a container enforces below the
// host's memory and CPU count.
// upstream: packages/coding-agent/src/system-prompt.ts (getEnvironmentInfo)
func resourceLimitEntries() []EnvEntry {
	return describeResourceLimits(readCgroupLimits("/"), hostMemoryBytes(), runtime.NumCPU())
}

// hostMemoryBytes is MemTotal from /proc/meminfo (Node's os.totalmem()), or 0 when
// it cannot be read; a memory limit is then not reported.
func hostMemoryBytes() float64 {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		rest, ok := strings.CutPrefix(line, "MemTotal:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return 0
		}
		kb, err := strconv.ParseFloat(fields[0], 64)
		if err != nil {
			return 0
		}
		return kb * 1024
	}
	return 0
}

// osRelease returns the Linux kernel release string (uname -r), matching Node/Bun os.release().
// upstream: packages/coding-agent/src/system-prompt.ts:223
func osRelease() string {
	var uts syscall.Utsname
	if err := syscall.Uname(&uts); err != nil {
		return ""
	}
	buf := make([]byte, 0, len(uts.Release))
	for _, b := range uts.Release {
		if b == 0 {
			break
		}
		buf = append(buf, byte(b))
	}
	return string(bytes.TrimSpace(buf))
}
