package tooling

// health returns CPU/MEM/DISK usage of the current machine/VM, read from
// /proc and statfs. hpc runs on Linux only.

import (
	"bufio"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"syscall"
	"time"
)

// HealthResponse holds only the fields hyperplane reads from a heartbeat.
type HealthResponse struct {
	CPUUsage    float64   `json:"cpu_usage"`
	MemoryUsage float64   `json:"memory_usage"`
	Disk        DiskStats `json:"disk"`
}

type DiskStats struct {
	TotalDisk uint64 `json:"total_disk"`
	UsedDisk  uint64 `json:"used_disk"`
}

func GetHealth() HealthResponse {
	return HealthResponse{CPUUsage: getCPUUsage(), MemoryUsage: getMemoryUsage(), Disk: getDiskUsage()}
}

// cpuTimes reads the busy and total jiffies from the "cpu" line of /proc/stat.
func cpuTimes() (busy, total uint64, err error) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, err
	}
	line, _, _ := strings.Cut(string(b), "\n")
	// user nice system idle iowait irq softirq steal. guest is already in user.
	var t [8]uint64
	if _, err := fmt.Sscan(strings.TrimPrefix(line, "cpu"), &t[0], &t[1], &t[2], &t[3], &t[4], &t[5], &t[6], &t[7]); err != nil {
		return 0, 0, fmt.Errorf("parsing /proc/stat: %w", err)
	}
	for _, v := range t {
		total += v
	}
	return total - t[3] - t[4], total, nil
}

func getCPUUsage() float64 {
	b1, t1, err := cpuTimes()
	if err == nil {
		time.Sleep(500 * time.Millisecond)
		var b2, t2 uint64
		if b2, t2, err = cpuTimes(); err == nil && t2 > t1 {
			return float64(b2-b1) / float64(t2-t1) * 100
		}
	}
	slog.Error("failed to get CPU usage", "error", err)
	return 0
}

// Used is total minus MemAvailable, so page cache does not count as used.
func getMemoryUsage() float64 {
	f, err := os.Open("/proc/meminfo")
	if err == nil {
		defer f.Close()
		var total, avail uint64
		for s := bufio.NewScanner(f); s.Scan(); {
			fmt.Sscanf(s.Text(), "MemTotal: %d kB", &total)
			fmt.Sscanf(s.Text(), "MemAvailable: %d kB", &avail)
		}
		if total > 0 {
			return float64(total-avail) / float64(total) * 100
		}
		err = fmt.Errorf("no MemTotal in /proc/meminfo")
	}
	slog.Error("failed to get memory usage", "error", err)
	return 0
}

func getDiskUsage() DiskStats {
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err != nil {
		slog.Error("failed to get disk usage", "error", err)
		return DiskStats{}
	}
	bs := uint64(st.Bsize)
	return DiskStats{TotalDisk: st.Blocks * bs, UsedDisk: (st.Blocks - st.Bfree) * bs}
}
