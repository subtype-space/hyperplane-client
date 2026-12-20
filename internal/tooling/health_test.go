package tooling

import (
	"runtime"
	"testing"
)

// Reads the real /proc and statfs, so it runs on Linux only.
func TestGetHealth(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("hpc reads /proc, which only Linux has")
	}
	h := GetHealth()
	if h.CPUUsage < 0 || h.CPUUsage > 100 || h.MemoryUsage <= 0 || h.MemoryUsage > 100 {
		t.Fatalf("cpu %v, mem %v", h.CPUUsage, h.MemoryUsage)
	}
	if h.Disk.TotalDisk == 0 || h.Disk.UsedDisk > h.Disk.TotalDisk {
		t.Fatalf("disk %+v", h.Disk)
	}
}
