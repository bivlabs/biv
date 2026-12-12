package processes

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func processHistoryFixture(b *testing.B) string {
	b.Helper()
	path := filepath.Join(b.TempDir(), "history.jsonl")
	file, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	writer := bufio.NewWriter(file)
	encoder := json.NewEncoder(writer)
	record := Record{ID: "history", State: Completed, Owner: Owner{RunID: "run", Workspace: b.TempDir()},
		Request: Start{RequestID: "start", Argv: []string{"/bin/cat"}, Timeout: 10}}
	if err := encoder.Encode(Event{Sequence: 1, Kind: "state", Process: &record}); err != nil {
		b.Fatal(err)
	}
	for sequence := uint64(2); sequence <= 10001; sequence++ {
		if err := encoder.Encode(Event{Sequence: sequence, Kind: "output", Stream: "pty", Data: bytes.Repeat([]byte("x"), 1024)}); err != nil {
			b.Fatal(err)
		}
	}
	if err := writer.Flush(); err != nil {
		b.Fatal(err)
	}
	if err := file.Close(); err != nil {
		b.Fatal(err)
	}
	return path
}

func BenchmarkProcessJournalRetention(b *testing.B) {
	path := processHistoryFixture(b)
	b.ResetTimer()
	for b.Loop() {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		p, err := openSession(path)
		if err != nil {
			b.Fatal(err)
		}
		runtime.GC()
		runtime.ReadMemStats(&after)
		b.ReportMetric(float64(int64(after.HeapAlloc)-int64(before.HeapAlloc)), "retained_B")
		runtime.KeepAlive(p)
		if err := p.file.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkProcessStatus(b *testing.B) {
	path := processHistoryFixture(b)
	m, err := New(b.Context(), filepath.Dir(path))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := m.Close(); err != nil {
			b.Error(err)
		}
	})
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, _, err := m.Status("history"); err != nil {
			b.Fatal(err)
		}
	}
}
