package app

import "os"

// unitMemory reads the memory the service manager gives the process's unit:
// memory.max of its cgroup ("Control Group v2", the kernel's documentation:
// /proc/self/cgroup names the cgroup as "0::<path>" under the unified
// hierarchy, mounted at /sys/fs/cgroup; memory.max holds a number of bytes, or
// "max" for none). It answers false where there is no limit or it cannot be
// read.
func unitMemory() (int64, bool) {
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return 0, false
	}
	return memoryOf(string(raw), func(path string) ([]byte, error) { return os.ReadFile(path) })
}
