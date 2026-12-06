package app

import (
	"errors"
	"runtime"
	"testing"
)

// The unit's memory is read from the unified hierarchy's cgroup, and only a
// number of bytes counts.
func TestTheUnitsMemoryIsReadFromItsCgroup(t *testing.T) {
	files := map[string]string{
		"/sys/fs/cgroup/system.slice/celikdbmanager-panel.service/memory.max": "268435456\n",
		"/sys/fs/cgroup/user.slice/memory.max":                                "max\n",
	}
	read := func(p string) ([]byte, error) {
		if v, ok := files[p]; ok {
			return []byte(v), nil
		}
		return nil, errors.New("no such file")
	}
	for _, c := range []struct {
		cgroup string
		want   int64
		ok     bool
	}{
		{"0::/system.slice/celikdbmanager-panel.service\n", 256 << 20, true},
		{"12:memory:/x\n0::/system.slice/celikdbmanager-panel.service\n", 256 << 20, true},
		{"0::/user.slice\n", 0, false},
		{"0::/elsewhere\n", 0, false},
		{"0::/../etc\n", 0, false},
		{"1:name=systemd:/x\n", 0, false},
	} {
		got, ok := memoryOf(c.cgroup, read)
		if got != c.want || ok != c.ok {
			t.Fatalf("%q: %d %v", c.cgroup, got, ok)
		}
	}
}

// The panel way bounds the threads that run Go code unless the environment
// says otherwise.
func TestThePanelWayBoundsItsThreads(t *testing.T) {
	saved := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(saved) })
	runtime.GOMAXPROCS(panelMaxProcs + 3)
	if procs, _ := panelRuntime(func(k string) string {
		if k == "GOMEMLIMIT" {
			return "1GiB"
		}
		return ""
	}); procs != panelMaxProcs {
		t.Fatalf("%d threads", procs)
	}
	runtime.GOMAXPROCS(panelMaxProcs + 3)
	if procs, _ := panelRuntime(func(k string) string {
		if k == "GOMAXPROCS" || k == "GOMEMLIMIT" {
			return "7"
		}
		return ""
	}); procs != panelMaxProcs+3 {
		t.Fatalf("the environment's GOMAXPROCS was overridden: %d", procs)
	}
}
