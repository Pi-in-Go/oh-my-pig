package prompt

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func cgroupRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func limitValues(l cgroupLimits) (mem, cpu float64) {
	mem, cpu = -1, -1
	if l.memoryBytes != nil {
		mem = *l.memoryBytes
	}
	if l.cpuCores != nil {
		cpu = *l.cpuCores
	}
	return mem, cpu
}

// upstream: packages/utils/test/cgroup.test.ts
func TestReadCgroupLimits(t *testing.T) {
	const gib = float64(1 << 30)
	cases := []struct {
		name     string
		files    map[string]string
		mem, cpu float64
	}{
		{
			name: "v2 limits of the process cgroup",
			files: map[string]string{
				"proc/self/cgroup":           "0::/\n",
				"sys/fs/cgroup/memory.max":   "2147483648\n",
				"sys/fs/cgroup/cpu.max":      "150000 100000\n",
				"sys/fs/cgroup/cgroup.procs": "1\n",
			},
			mem: 2 * gib, cpu: 1.5,
		},
		{
			name: "v2 unlimited",
			files: map[string]string{
				"proc/self/cgroup":         "0::/\n",
				"sys/fs/cgroup/memory.max": "max\n",
				"sys/fs/cgroup/cpu.max":    "max 100000\n",
			},
			mem: -1, cpu: -1,
		},
		{
			name: "v2 tightest ancestor wins",
			files: map[string]string{
				"proc/self/cgroup":                   "0::/pod/app\n",
				"sys/fs/cgroup/pod/app/memory.max":   "max\n",
				"sys/fs/cgroup/pod/app/cpu.max":      "400000 100000\n",
				"sys/fs/cgroup/pod/memory.max":       "1073741824\n",
				"sys/fs/cgroup/pod/cpu.max":          "200000 100000\n",
				"sys/fs/cgroup/memory.max":           "8589934592\n",
				"sys/fs/cgroup/pod/app/cgroup.procs": "1\n",
			},
			mem: 1 * gib, cpu: 2,
		},
		{
			name: "v1 joint cpu mount, unlimited memory and quota",
			files: map[string]string{
				"proc/self/cgroup": "5:cpu,cpuacct:/docker/abc\n4:memory:/docker/abc\n",
				"sys/fs/cgroup/cpu,cpuacct/docker/abc/cpu.cfs_quota_us":  "-1\n",
				"sys/fs/cgroup/cpu,cpuacct/docker/abc/cpu.cfs_period_us": "100000\n",
				"sys/fs/cgroup/memory/docker/abc/memory.limit_in_bytes":  "9223372036854771712\n",
			},
			mem: -1, cpu: -1,
		},
		{
			name: "v1 limits",
			files: map[string]string{
				"proc/self/cgroup":                               "5:cpu,cpuacct:/c\n4:memory:/c\n",
				"sys/fs/cgroup/cpu/c/cpu.cfs_quota_us":           "50000\n",
				"sys/fs/cgroup/cpu/c/cpu.cfs_period_us":          "100000\n",
				"sys/fs/cgroup/memory/c/memory.limit_in_bytes":   "536870912\n",
				"sys/fs/cgroup/memory/memory.limit_in_bytes":     "9223372036854771712\n",
				"sys/fs/cgroup/memory/c/memory.usage_in_bytes":   "1\n",
				"sys/fs/cgroup/cpu/c/cpu.shares":                 "1024\n",
				"sys/fs/cgroup/memory/c/memory.soft_limit_bytes": "1\n",
			},
			mem: 0.5 * gib, cpu: 0.5,
		},
		{name: "no cgroup file", files: map[string]string{"etc/hostname": "x\n"}, mem: -1, cpu: -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mem, cpu := limitValues(readCgroupLimits(cgroupRoot(t, tc.files)))
			if mem != tc.mem || cpu != tc.cpu {
				t.Fatalf("limits = (mem %v, cpu %v), want (mem %v, cpu %v)", mem, cpu, tc.mem, tc.cpu)
			}
		})
	}
}

// upstream: packages/coding-agent/test/system-prompt-model.test.ts
func TestDescribeResourceLimits(t *testing.T) {
	const gib = float64(1 << 30)
	f := func(v float64) *float64 { return &v }
	got := describeResourceLimits(cgroupLimits{memoryBytes: f(2 * gib), cpuCores: f(1.5)}, 62*gib, 16)
	want := []EnvEntry{
		{Label: "Memory limit", Value: "2.0GB (cgroup; free/meminfo show the host's 62.0GB)"},
		{Label: "CPU limit", Value: "1.5 cores (cgroup quota; nproc shows 16)"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	got = describeResourceLimits(cgroupLimits{cpuCores: f(1)}, 62*gib, 16)
	want = []EnvEntry{{Label: "CPU limit", Value: "1 core (cgroup quota; nproc shows 16)"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	// Limits that do not constrain the host stay out of the prompt.
	if got := describeResourceLimits(cgroupLimits{}, 62*gib, 16); got != nil {
		t.Fatalf("no limits: got %+v", got)
	}
	if got := describeResourceLimits(cgroupLimits{memoryBytes: f(128 * gib), cpuCores: f(16)}, 62*gib, 16); got != nil {
		t.Fatalf("limits at or above the host: got %+v", got)
	}
	// 1 MiB - 1 byte prints in the next unit, never as 1024.0KB.
	if got := formatPromptBytes(1<<20 - 1); got != "1.0MB" {
		t.Fatalf("formatPromptBytes(1MiB-1) = %q", got)
	}
	if got := formatPromptBytes(512); got != "512B" {
		t.Fatalf("formatPromptBytes(512) = %q", got)
	}
}
