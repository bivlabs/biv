package core

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

type deltaFile struct {
	*os.File
	writes []string
	syncs  int
	write  func([]byte) (int, error)
	sync   func() error
}

func (f *deltaFile) Write(p []byte) (int, error) {
	f.writes = append(f.writes, string(p))
	if f.write != nil {
		return f.write(p)
	}
	return f.File.Write(p)
}

func (f *deltaFile) Sync() error {
	f.syncs++
	if f.sync != nil {
		return f.sync()
	}
	return f.File.Sync()
}

func deltaJournal(t *testing.T) (*journal, *deltaFile) {
	t.Helper()
	j, err := openJournal(filepath.Join(t.TempDir(), "delta.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	if err := j.append(Event{Kind: "state", Run: &Run{ID: "delta", State: Running}}); err != nil {
		t.Fatal(err)
	}
	f := &deltaFile{File: j.file}
	j.log, err = recordlog.Open(f, nil)
	if err != nil {
		t.Fatal(err)
	}
	j.commits = new(CommitFeed)
	return j, f
}

func TestDeltaBarrierCommitsPreviewsBeforeReferencedResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		j, f := deltaJournal(t)
		for _, kind := range []string{"thinking_delta", "text_delta"} {
			if err := j.stageDelta(kind, "line\nbreak"); err != nil {
				t.Fatal(err)
			}
		}
		result := provider.Message{Role: provider.ToolRole, Content: `{"text":"result"}`}
		if err := j.appendToolResult(provider.ToolCall{Name: "read_file", Arguments: []byte(`{"limit_bytes":2}`)}, &result); err != nil {
			t.Fatal(err)
		}
		if len(f.writes) != 2 || f.syncs != 2 || strings.Count(f.writes[0], "\n") != 2 || strings.Count(f.writes[1], "\n") != 1 {
			t.Fatalf("wanted a two-line group then an individual receipt: writes=%q syncs=%d", f.writes, f.syncs)
		}
		_, events, _, err := j.snapshot(1)
		if err != nil || len(events) != 3 {
			t.Fatalf("read committed group and barrier: %v, %v", events, err)
		}
		for i, kind := range []string{"thinking_delta", "text_delta", "message"} {
			if events[i].Kind != kind || events[i].Sequence != uint64(i+2) {
				t.Fatalf("record %d: %+v", i, events[i])
			}
		}
		var ref struct {
			Sequence uint64 `json:"result_sequence"`
		}
		if err := json.Unmarshal([]byte(events[2].Message.Content), &ref); err != nil || ref.Sequence != events[2].Sequence {
			t.Fatalf("ranged read refers to %d, stored at %d: %v", ref.Sequence, events[2].Sequence, err)
		}
	})
}

func TestDeltaSilentTimerPublishesOnlyAfterSync(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		j, f := deltaJournal(t)
		started, release := make(chan struct{}), make(chan struct{})
		f.sync = func() error { close(started); <-release; return f.File.Sync() }
		_, wake := j.commits.Drain()
		start := time.Now()
		if err := j.stageDelta("text_delta", "alone"); err != nil {
			t.Fatal(err)
		}
		run, events, changed, err := j.batch(1)
		if err != nil || len(events) != 0 || run.Sequence != 1 {
			t.Fatalf("staged delta visible: head=%d events=%v err=%v", run.Sequence, events, err)
		}
		<-started
		elapsed := time.Since(start)
		run, events, _, err = j.batch(1)
		if err != nil || run.Sequence != 1 || len(events) != 0 {
			t.Errorf("written but unsynced delta visible: %d %v %v", run.Sequence, events, err)
		}
		marks, _ := j.commits.Drain()
		select {
		case <-changed:
			t.Error("HTTP reader woken during Sync")
		case <-wake:
			t.Error("commit reader woken during Sync")
		default:
		}
		close(release)
		<-wake
		if elapsed != 8*time.Millisecond || len(marks) != 0 {
			t.Fatalf("timer fired after %v, marks during Sync %v", elapsed, marks)
		}
		marks, _ = j.commits.Drain()
		run, events, _, err = j.batch(1)
		if err != nil || run.Sequence != 2 || len(events) != 1 || events[0].Text != "alone" || marks["delta"].Through != 2 {
			t.Fatalf("missing synced delta: %v %v %v %v", run.Sequence, events, marks, err)
		}
	})
}

func TestDeltaGroupByteBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		j, f := deltaJournal(t)
		stage := func(n int) {
			t.Helper()
			if err := j.stageDelta("text_delta", strings.Repeat("x", n)); err != nil {
				t.Fatal(err)
			}
		}
		stage(1)
		lineOverhead := j.deltas.bytes - 1
		stage(32<<10 - j.deltas.bytes - lineOverhead)
		if len(f.writes) != 1 || len(f.writes[0]) != 32<<10 {
			t.Fatal("exact encoded limit did not flush")
		}
		stage(20 << 10)
		stage(20 << 10)
		stage(32 << 10)
		var lines []int
		for _, w := range f.writes {
			lines = append(lines, strings.Count(w, "\n"))
		}
		if !slices.Equal(lines, []int{2, 1, 1, 1}) || len(f.writes[3]) <= 32<<10 || f.syncs != 4 {
			t.Fatalf("overflow or oversized record grouped incorrectly: lines=%v syncs=%d", lines, f.syncs)
		}
	})
}

func TestDeltaBarrierDrainsInFlightAndStaged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		j, f := deltaJournal(t)
		started, release := make(chan struct{}), make(chan struct{})
		f.sync = func() error {
			if f.syncs == 1 {
				close(started)
				<-release
			}
			return f.File.Sync()
		}
		if err := j.stageDelta("text_delta", "first"); err != nil {
			t.Fatal(err)
		}
		<-started
		if err := j.stageDelta("text_delta", "second"); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- j.append(Event{Kind: "tool_started"}) }()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("receipt passed unsynced group: %v", err)
		default:
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		_, events, _, err := j.snapshot(1)
		if err != nil || len(events) != 3 || events[0].Text != "first" || events[1].Text != "second" ||
			events[2].Kind != "tool_started" || f.syncs != 3 {
			t.Fatalf("barrier did not persist groups and receipt in order: %v, syncs=%d, err=%v", events, f.syncs, err)
		}
	})
}

func TestDeltaClosePersistsLonePreview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "delta.jsonl")
		j, err := openJournal(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.append(Event{Kind: "state", Run: &Run{ID: "delta", State: Running}}); err != nil {
			t.Fatal(err)
		}
		if err := j.stageDelta("text_delta", "last"); err != nil {
			t.Fatal(err)
		}
		if err := j.close(); err != nil {
			t.Fatal(err)
		}
		reopened, err := openJournal(path)
		if err != nil {
			t.Fatal(err)
		}
		defer reopened.close()
		_, events, _, err := reopened.snapshot(1)
		if err != nil || len(events) != 1 || events[0].Text != "last" || events[0].Sequence != 2 {
			t.Fatalf("close lost the final preview: %v %v", events, err)
		}
	})
}

func TestDeltaFailedGroupRecovery(t *testing.T) {
	for _, fault := range []string{"partial write", "sync"} {
		t.Run(fault, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				j, f := deltaJournal(t)
				started, release, cancelled := make(chan struct{}), make(chan struct{}), make(chan struct{})
				j.cancelOnDeltaFailure = func() { close(cancelled) }
				wantCount := uint64(3)
				if fault == "partial write" {
					f.write = func(p []byte) (int, error) {
						close(started)
						<-release
						return f.File.Write(p[:bytes.IndexByte(p, '\n')+4])
					}
					wantCount = 2
				} else {
					f.sync = func() error { close(started); <-release; return io.ErrClosedPipe }
				}
				for _, text := range []string{"first", "second"} {
					if err := j.stageDelta("text_delta", text); err != nil {
						t.Fatal(err)
					}
				}
				_, change := j.state()
				<-started
				if err := j.stageDelta("text_delta", "queued behind failed write"); err != nil {
					t.Fatal(err)
				}
				close(release)
				<-change
				select {
				case <-cancelled:
				default:
					t.Fatal("silent provider not cancelled after storage failure")
				}
				run, events, _, err := j.snapshot(1)
				marks, _ := j.commits.Drain()
				if err != nil || run.State != Failed || run.Sequence != 1 || len(events) != 0 || len(marks) != 0 {
					t.Fatalf("failed group published: %+v %v %v %v", run, events, marks, err)
				}
				if j.stageDelta("text_delta", "late") == nil || j.append(Event{Kind: "state", Run: &run}) == nil || len(f.writes) != 1 {
					t.Fatal("poisoned journal accepted another append")
				}
				reopened, err := openJournal(j.path)
				if err != nil {
					t.Fatal(err)
				}
				defer reopened.close()
				restored, records, _, err := reopened.snapshot(1)
				if err != nil || restored.Sequence != wantCount || len(records) != int(wantCount-1) || records[0].Text != "first" {
					t.Fatalf("recovered prefix: %d %v %v", restored.Sequence, records, err)
				}
				if err := reopened.append(Event{Kind: "state", Run: &run}); err != nil || reopened.log.Count() != wantCount+1 {
					t.Fatalf("resume after partial group: %v", err)
				}
			})
		})
	}
}
