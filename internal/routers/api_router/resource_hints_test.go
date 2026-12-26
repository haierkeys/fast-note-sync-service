package api_router

import (
	"runtime"
	"testing"
)

func TestResourceHints(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux cgroups")
	}
	for _, tc := range []struct {
		cores int
		files map[string]string
		want  resourceHints
	}{
		{4, nil, resourceHints{}},
		{1, map[string]string{"/proc/meminfo": "MemTotal: 510000 kB"}, resourceHints{true, true}},
		{4, map[string]string{"cpu.max": "50000 100000", "memory.max": "536870912"}, resourceHints{true, true}},
		{4, map[string]string{"cpu.max": "max 100000", "memory.max": "max"}, resourceHints{}},
		{4, map[string]string{"cpu.max": "50001 100000", "memory.max": "536870913"}, resourceHints{}},
		{4, map[string]string{"cpu/cpu.cfs_quota_us": "25000", "cpu/cpu.cfs_period_us": "100000", "memory/memory.limit_in_bytes": "469762048"}, resourceHints{true, true}},
	} {
		got := detectLimits(tc.cores, func(path string) string {
			if path == "/proc/meminfo" {
				return tc.files[path]
			}
			return tc.files[path[len("/sys/fs/cgroup/"):]]
		})
		if got != tc.want {
			t.Errorf("%v got %+v want %+v", tc.files, got, tc.want)
		}
	}
}
