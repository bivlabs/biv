package observation

import (
	"context"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func collectOS(ctx context.Context, path string, report *Resources) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "/usr/sbin/sysctl", "-n", "hw.memsize", "vm.loadavg").Output()
	if err == nil {
		err = parseSysctl(string(data), report)
	}
	if err != nil {
		report.Errors["sysctl"] = err.Error()
	}
	data, err = exec.CommandContext(ctx, "/usr/bin/vm_stat").Output()
	if err == nil {
		err = parseVMStat(string(data), report)
	}
	if err != nil {
		report.Errors["vm_stat"] = err.Error()
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		report.Errors["disk"] = err.Error()
	} else if stat.Bsize == 0 || stat.Blocks > math.MaxUint64/uint64(stat.Bsize) ||
		stat.Bavail > stat.Blocks {
		report.Errors["disk"] = "invalid filesystem capacity"
	} else {
		report.Disk = &Disk{Path: path, TotalBytes: stat.Blocks * uint64(stat.Bsize),
			AvailableBytes: stat.Bavail * uint64(stat.Bsize)}
	}
}

func parseSysctl(data string, report *Resources) error {
	lines := strings.Split(strings.TrimSpace(data), "\n")
	if len(lines) != 2 {
		return fmt.Errorf("unexpected sysctl fields")
	}
	memory, err := strconv.ParseUint(strings.TrimSpace(lines[0]), 10, 64)
	if err != nil || memory == 0 {
		return fmt.Errorf("invalid physical memory measurement")
	}
	report.MemoryBytes = &memory
	fields := strings.Fields(lines[1])
	if len(fields) != 5 || fields[0] != "{" || fields[4] != "}" {
		return fmt.Errorf("invalid load average measurement")
	}
	var load [3]float64
	for i := range load {
		load[i], err = strconv.ParseFloat(fields[i+1], 64)
		if err != nil || load[i] < 0 || math.IsNaN(load[i]) || math.IsInf(load[i], 0) {
			return fmt.Errorf("invalid load average value")
		}
	}
	report.LoadAverage = &load
	return nil
}

func parseVMStat(data string, report *Resources) error {
	lines := strings.Split(strings.TrimSpace(data), "\n")
	var size uint64
	if _, err := fmt.Sscanf(lines[0], "Mach Virtual Memory Statistics: (page size of %d bytes)", &size); err != nil || size == 0 {
		return fmt.Errorf("invalid VM page size")
	}
	names := map[string]string{"Pages free": "free", "Pages active": "active",
		"Pages inactive": "inactive", "Pages speculative": "speculative",
		"Pages wired down": "wired", "Pages occupied by compressor": "compressor"}
	pages := make(map[string]uint64)
	for _, line := range lines[1:] {
		label, value, ok := strings.Cut(line, ":")
		key, wanted := names[label]
		if !ok || !wanted {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(value), "."), 10, 64)
		if err != nil || n > math.MaxUint64/size {
			return fmt.Errorf("invalid VM page counter %s", label)
		}
		pages[key] = n
	}
	if len(pages) != len(names) {
		return fmt.Errorf("incomplete VM page measurements")
	}
	report.PageBytes, report.MemoryPages = &size, pages
	return nil
}
