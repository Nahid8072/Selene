package benchmark

import (
	"os"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func readHost(path string) hostInfo {
	var info hostInfo
	if n := runtime.NumCPU(); n > 0 {
		info.CPUs = &n
	}
	info.Memory = memTotal()
	info.FreeDisk = freeDisk(path)
	return info
}

func memTotal() *int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return nil
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return nil
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || kb <= 0 {
			return nil
		}
		n := kb * 1024
		return &n
	}
	return nil
}

func freeDisk(path string) *int64 {
	if path == "" {
		return nil
	}
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil || st.Bsize <= 0 {
		return nil
	}
	n := int64(st.Bavail) * int64(st.Bsize)
	if n < 0 {
		return nil
	}
	return &n
}
