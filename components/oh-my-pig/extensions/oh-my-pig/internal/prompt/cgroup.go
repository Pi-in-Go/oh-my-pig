package prompt

// Memory and CPU limits of the cgroup this process runs in (Linux).
//
// Inside a container `free`, `/proc/meminfo` and `nproc` report the host's memory
// and CPUs, while the kernel enforces the container's cgroup. A limit set on any
// ancestor cgroup applies too, so the tightest one along the path wins.
//
// upstream: packages/utils/src/cgroup.ts
// upstream: packages/coding-agent/src/system-prompt.ts (describeResourceLimits)

import (
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// cgroupLimits are the limits the kernel enforces on this process's cgroup; a nil
// field is unlimited or unknown.
type cgroupLimits struct {
	memoryBytes *float64
	// cpuCores is the CPU time quota in cores: quota over period.
	cpuCores *float64
}

// cgroup v1 reports "unlimited" as the page-counter maximum (about 2^63, page-aligned).
const cgroupV1Unlimited = float64(1 << 60)

// readCgroupLimits reads the cgroup limits of the calling process. root is the
// filesystem root holding proc/self/cgroup and sys/fs/cgroup ("/" outside tests).
// It returns no fields without cgroups or when nothing is limited.
func readCgroupLimits(root string) cgroupLimits {
	membership, ok := readCgroupText(filepath.Join(root, "proc/self/cgroup"))
	if !ok {
		return cgroupLimits{}
	}
	mount := filepath.Join(root, "sys/fs/cgroup")
	var limits cgroupLimits
	// `hierarchy-ID:controller-list:cgroup-path`; v2's single hierarchy lists no controllers.
	for _, line := range strings.Split(membership, "\n") {
		first := strings.IndexByte(line, ':')
		if first < 0 {
			continue
		}
		second := strings.IndexByte(line[first+1:], ':')
		if second < 0 {
			continue
		}
		second += first + 1
		controllers := line[first+1 : second]
		cgroup := line[second+1:]
		if controllers == "" {
			for _, dir := range cgroupAncestry(mount, cgroup) {
				limits.memoryBytes = tighterLimit(limits.memoryBytes, parseCgroupCount(filepath.Join(dir, "memory.max")))
				limits.cpuCores = tighterLimit(limits.cpuCores, parseCgroupCPUMax(filepath.Join(dir, "cpu.max")))
			}
			continue
		}
		names := strings.Split(controllers, ",")
		if slices.Contains(names, "memory") {
			for _, dir := range cgroupAncestry(cgroupV1Mount(mount, controllers, "memory"), cgroup) {
				if limit := parseCgroupCount(filepath.Join(dir, "memory.limit_in_bytes")); limit != nil && *limit < cgroupV1Unlimited {
					limits.memoryBytes = tighterLimit(limits.memoryBytes, limit)
				}
			}
		}
		if slices.Contains(names, "cpu") {
			for _, dir := range cgroupAncestry(cgroupV1Mount(mount, controllers, "cpu"), cgroup) {
				quota := parseCgroupCount(filepath.Join(dir, "cpu.cfs_quota_us"))
				period := parseCgroupCount(filepath.Join(dir, "cpu.cfs_period_us"))
				if quota != nil && period != nil && *period != 0 {
					cores := *quota / *period
					limits.cpuCores = tighterLimit(limits.cpuCores, &cores)
				}
			}
		}
	}
	return limits
}

// cgroupV1Mount is a v1 controller's hierarchy: mounted under its controller list
// (`cpu,cpuacct`) or its own name.
func cgroupV1Mount(mount, controllers, name string) string {
	joint := filepath.Join(mount, controllers)
	if _, err := os.Stat(joint); err == nil {
		return joint
	}
	return filepath.Join(mount, name)
}

// cgroupAncestry is the cgroup's directory and each ancestor's up to the mount.
// Directories absent from this mount namespace are skipped by the reads.
func cgroupAncestry(mount, cgroup string) []string {
	dir := path.Clean("/" + strings.TrimSuffix(cgroup, "\r"))
	var dirs []string
	for {
		dirs = append(dirs, filepath.Join(mount, filepath.FromSlash(dir)))
		if dir == "/" {
			return dirs
		}
		dir = path.Dir(dir)
	}
}

func readCgroupText(file string) (string, bool) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", false
	}
	return string(data), true
}

// parseCgroupCount reads a non-negative integer file; `max`, `-1` (v1's unlimited
// quota) and absence are no limit.
func parseCgroupCount(file string) *float64 {
	text, ok := readCgroupText(file)
	if !ok {
		return nil
	}
	return parseCgroupNumber(strings.TrimSpace(text))
}

func parseCgroupNumber(value string) *float64 {
	if value == "" {
		return nil
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return nil
		}
	}
	n, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return nil
	}
	return &n
}

// parseCgroupCPUMax reads v2 `cpu.max`: `$MAX $PERIOD`, `max` for no quota.
func parseCgroupCPUMax(file string) *float64 {
	text, ok := readCgroupText(file)
	if !ok {
		return nil
	}
	fields := strings.Fields(text)
	if len(fields) < 2 {
		return nil
	}
	quota, period := parseCgroupNumber(fields[0]), parseCgroupNumber(fields[1])
	if quota == nil || period == nil || *period == 0 {
		return nil
	}
	cores := *quota / *period
	return &cores
}

func tighterLimit(current, next *float64) *float64 {
	if next == nil {
		return current
	}
	if current == nil || *next < *current {
		return next
	}
	return current
}

// describeResourceLimits returns workstation entries for the cgroup limits below
// the host's memory and CPU count: inside a container `free` and `nproc` show the
// host's, so a model sizing a computation by them runs out of memory or crawls.
func describeResourceLimits(limits cgroupLimits, hostMemoryBytes float64, hostCPUs int) []EnvEntry {
	var entries []EnvEntry
	if limits.memoryBytes != nil && *limits.memoryBytes < hostMemoryBytes {
		entries = append(entries, EnvEntry{
			Label: "Memory limit",
			Value: formatPromptBytes(*limits.memoryBytes) + " (cgroup; free/meminfo show the host's " + formatPromptBytes(hostMemoryBytes) + ")",
		})
	}
	if limits.cpuCores != nil && *limits.cpuCores < float64(hostCPUs) {
		cores := math.Round(*limits.cpuCores*100) / 100
		unit := "cores"
		if cores == 1 {
			unit = "core"
		}
		entries = append(entries, EnvEntry{
			Label: "CPU limit",
			Value: strconv.FormatFloat(cores, 'f', -1, 64) + " " + unit + " (cgroup quota; nproc shows " + strconv.Itoa(hostCPUs) + ")",
		})
	}
	return entries
}

// formatPromptBytes mirrors omp's formatBytes: one decimal, binary steps, KB/MB/GB.
// upstream: packages/utils/src/format.ts (formatBytes)
func formatPromptBytes(bytes float64) string {
	if bytes < 1024 {
		return strconv.FormatFloat(bytes, 'f', -1, 64) + "B"
	}
	units := []string{"KB", "MB", "GB"}
	value := bytes / 1024
	unit := 0
	// Move up a unit when the one-decimal value would print as 1024.0.
	for unit < len(units)-1 && math.Round(value*10)/10 >= 1024 {
		value /= 1024
		unit++
	}
	return strconv.FormatFloat(value, 'f', 1, 64) + units[unit]
}
