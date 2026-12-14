//go:build linux

package agent

import (
	"os"
	"syscall"
)

type procReader struct{}

func (procReader) ReadFile(name string) (string, error) {
	b, err := os.ReadFile(name)
	return string(b), err
}

// DiskUsedPercent matches df's Use%: used / (used + available to users).
func (procReader) DiskUsedPercent(mount string) (float64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(mount, &st); err != nil {
		return 0, err
	}
	bs := uint64(st.Frsize)
	if bs == 0 {
		bs = uint64(st.Bsize)
	}
	used := (uint64(st.Blocks) - uint64(st.Bfree)) * bs
	avail := uint64(st.Bavail) * bs
	if used+avail == 0 {
		return 0, nil
	}
	return clampPct(100 * float64(used) / float64(used+avail)), nil
}

const metricsSupported = true
