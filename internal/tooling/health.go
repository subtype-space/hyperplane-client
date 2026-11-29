package tooling

// health returns CPU/MEM/DISK usage of the current machine/VM

import (
	"log/slog"
	"time"

	"github.com/shirou/gopsutil/cpu"
	"github.com/shirou/gopsutil/disk"
	"github.com/shirou/gopsutil/mem"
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

func getCPUUsage() float64 {
	p, err := cpu.Percent(500*time.Millisecond, false)
	if err != nil || len(p) == 0 {
		slog.Error("failed to get CPU usage", "error", err)
		return 0
	}
	return p[0]
}

func getMemoryUsage() float64 {
	v, err := mem.VirtualMemory()
	if err != nil {
		slog.Error("failed to get memory usage", "error", err)
		return 0
	}
	return v.UsedPercent
}

func getDiskUsage() DiskStats {
	d, err := disk.Usage("/")
	if err != nil {
		slog.Error("failed to get disk usage", "error", err)
		return DiskStats{}
	}
	return DiskStats{TotalDisk: d.Total, UsedDisk: d.Used}
}
