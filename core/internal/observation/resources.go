package observation

import (
	"context"
	"os"
	"runtime"
	"time"
)

type Resources struct {
	ObservedAt    time.Time         `json:"observed_at"`
	CompletedAt   time.Time         `json:"completed_at"`
	Hostname      string            `json:"hostname"`
	Workspace     string            `json:"workspace"`
	OS            string            `json:"os"`
	Arch          string            `json:"arch"`
	LogicalCPUs   int               `json:"logical_cpus"`
	CorePID       int               `json:"core_pid"`
	Goroutines    int               `json:"goroutines"`
	HeapBytes     uint64            `json:"heap_bytes"`
	GoSystemBytes uint64            `json:"go_system_bytes"`
	MemoryBytes   *uint64           `json:"memory_bytes"`
	LoadAverage   *[3]float64       `json:"load_average"`
	MemoryPages   map[string]uint64 `json:"memory_pages"`
	PageBytes     *uint64           `json:"page_bytes"`
	Disk          *Disk             `json:"disk"`
	Errors        map[string]string `json:"errors"`
}

type Disk struct {
	Path           string `json:"path"`
	TotalBytes     uint64 `json:"total_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

func Collect(ctx context.Context, path string) Resources {
	report := Resources{ObservedAt: time.Now().UTC(), Workspace: path, OS: runtime.GOOS, Arch: runtime.GOARCH,
		LogicalCPUs: runtime.NumCPU(), CorePID: os.Getpid(), Goroutines: runtime.NumGoroutine(),
		MemoryPages: map[string]uint64{}, Errors: map[string]string{}}
	host, err := os.Hostname()
	if err != nil {
		report.Errors["hostname"] = err.Error()
	}
	report.Hostname = host
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	report.HeapBytes, report.GoSystemBytes = memory.HeapAlloc, memory.Sys
	collectOS(ctx, path, &report)
	report.CompletedAt = time.Now().UTC()
	return report
}
