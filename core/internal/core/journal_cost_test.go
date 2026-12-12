package core

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func journalCostFixture(tb testing.TB, entries int) (string, Request) {
	tb.Helper()
	directory := tb.TempDir()
	path := filepath.Join(directory, "cost-run.jsonl")
	file, err := os.Create(path)
	if err != nil {
		tb.Fatal(err)
	}
	writer := bufio.NewWriterSize(file, 128<<10)
	encoder := json.NewEncoder(writer)
	request := Request{RequestID: "cost-request", Workspace: directory}
	run := Run{ID: "cost-run", Request: request, State: Completed}
	stamp := time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC)
	if err := encoder.Encode(Event{Sequence: 1, RunID: run.ID, Kind: "state", Time: stamp, Run: &run}); err != nil {
		tb.Fatal(err)
	}
	payload := strings.Repeat("x", 1024)
	for sequence := 2; sequence <= entries+1; sequence++ {
		if err := encoder.Encode(Event{Sequence: uint64(sequence), RunID: run.ID,
			Kind: "model_delta", Time: stamp, Text: payload}); err != nil {
			tb.Fatal(err)
		}
	}
	if err := writer.Flush(); err != nil {
		tb.Fatal(err)
	}
	if err := file.Sync(); err != nil {
		tb.Fatal(err)
	}
	if err := file.Close(); err != nil {
		tb.Fatal(err)
	}
	return path, request
}

func BenchmarkJournalCost(b *testing.B) {
	for _, entries := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("events-%d", entries), func(b *testing.B) {
			path, request := journalCostFixture(b, entries)
			b.Run("open", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					j, err := openJournal(path)
					if err != nil {
						b.Fatal(err)
					}
					if err := j.close(); err != nil {
						b.Fatal(err)
					}
				}
			})
			j, err := openJournal(path)
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() {
				if err := j.close(); err != nil {
					b.Error(err)
				}
			})
			engine := &Engine{runs: map[RunID]*activeRun{"cost-run": {journal: j}},
				requests: map[string]RunID{request.RequestID: "cost-run"}}
			b.Run("status-list", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if len(engine.List()) != 1 {
						b.Fatal("run missing")
					}
				}
			})
			b.Run("duplicate-submit", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := engine.Submit(context.Background(), request); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("tail-eight", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					_, events, _, err := engine.Snapshot("cost-run", uint64(entries-7))
					if err != nil || len(events) != 8 {
						b.Fatalf("tail changed: %d, %v", len(events), err)
					}
				}
			})
			b.Run("full-replay", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					_, events, _, err := engine.Snapshot("cost-run", 0)
					if err != nil || len(events) != entries+1 {
						b.Fatalf("replay changed: %d, %v", len(events), err)
					}
				}
			})
		})
	}
	b.Run("durable-append", func(b *testing.B) {
		path, _ := journalCostFixture(b, 1)
		j, err := openJournal(path)
		if err != nil {
			b.Fatal(err)
		}
		defer j.close()
		event := Event{Kind: "model_delta", Text: strings.Repeat("x", 1024)}
		b.ReportAllocs()
		for b.Loop() {
			if err := j.append(event); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestJournalRetainedHeapMeasurement(t *testing.T) {
	for _, entries := range []int{100, 1000, 10000} {
		t.Run(fmt.Sprint(entries), func(t *testing.T) {
			path, _ := journalCostFixture(t, entries)
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			j, err := openJournal(path)
			if err != nil {
				t.Fatal(err)
			}
			runtime.GC()
			runtime.ReadMemStats(&after)
			runtime.KeepAlive(j)
			t.Logf("events=%d retained_heap_bytes=%d", entries+1, int64(after.HeapAlloc)-int64(before.HeapAlloc))
			if err := j.close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
