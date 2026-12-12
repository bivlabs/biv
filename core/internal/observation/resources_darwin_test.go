package observation

import (
	"testing"
)

const vmSample = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free: 0.
Pages active: 2.
Pages inactive: 3.
Pages speculative: 4.
Pages wired down: 5.
Pages occupied by compressor: 6.
Unknown future field: 10.
`

func TestResourceParsersKeepUnitsAndRejectPartialMeasurements(t *testing.T) {
	var report Resources
	if err := parseSysctl("51539607552\n{ 2.1 3.2 4.3 }\n", &report); err != nil ||
		report.MemoryBytes == nil || *report.MemoryBytes != 51539607552 ||
		report.LoadAverage == nil || report.LoadAverage[2] != 4.3 {
		t.Fatalf("sysctl: %+v %v", report, err)
	}
	if err := parseVMStat(vmSample, &report); err != nil || report.PageBytes == nil ||
		*report.PageBytes != 16384 || len(report.MemoryPages) != 6 || report.MemoryPages["free"] != 0 {
		t.Fatalf("vm_stat: %+v %v", report, err)
	}
	for _, input := range []string{"", "0\n{ 0 0 0 }", "12\n{ NaN 0 0 }", "12\n{ -1 0 0 }"} {
		if err := parseSysctl(input, &Resources{}); err == nil {
			t.Fatalf("accepted invalid measurement %q", input)
		}
	}
	if err := parseVMStat("Mach Virtual Memory Statistics: (page size of 4096 bytes)\nPages free: 0.", &Resources{}); err == nil {
		t.Fatal("incomplete VM measurements accepted")
	}
}

func TestResourcesReadActualMachineWithoutEstimatingUsage(t *testing.T) {
	path := t.TempDir()
	report := Collect(t.Context(), path)
	if len(report.Errors) != 0 || report.LogicalCPUs < 1 || report.CorePID < 1 ||
		report.MemoryBytes == nil || *report.MemoryBytes == 0 || report.LoadAverage == nil ||
		report.Disk == nil || report.Disk.Path != path || report.Disk.TotalBytes == 0 ||
		report.CompletedAt.Before(report.ObservedAt) || report.HeapBytes == 0 {
		t.Fatalf("actual local observation: %+v", report)
	}
	missing := Collect(t.Context(), path+"/missing")
	if missing.Disk != nil || missing.Errors["disk"] == "" || missing.MemoryBytes == nil {
		t.Fatalf("missing disk path concealed or erased other metrics: %+v", missing)
	}
}
