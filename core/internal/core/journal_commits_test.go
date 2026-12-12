package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

func TestJournalCommitMarksMatchCountAndExcludeFailedWrites(t *testing.T) {
	run := Run{ID: "journal", State: Running}
	j, err := openJournal(filepath.Join(t.TempDir(), "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	j.commits = new(CommitFeed)
	_, wake := j.commits.Drain()
	after := uint64(0)
	for _, count := range []int{1, 3, 2} {
		for range count {
			if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
				t.Fatal(err)
			}
		}
		select {
		case <-wake:
		default:
			t.Fatal("durable prefix did not wake its reader")
		}
		marks, next := j.commits.Drain()
		mark := marks[run.ID]
		if len(marks) != 1 || mark.Invalidated || mark.Through != after+uint64(count) || mark.Through != j.log.Count() {
			t.Fatalf("prefix after %d + %d: %v, journal count %d", after, count, marks, j.log.Count())
		}
		for after < mark.Through {
			after++
			event, err := j.eventLocked(after)
			if err != nil || event.Sequence != after || event.RunID != run.ID {
				t.Fatalf("unreadable position %d: %+v, %v", after, event, err)
			}
		}
		wake = next
	}
	if err := os.Mkdir(j.path+".erasing", 0700); err != nil {
		t.Fatal(err)
	}
	if err := j.rewriteLocked(map[uint64][]byte{1: nil}); err == nil {
		t.Fatal("unexpected rewrite success")
	}
	if err := j.close(); err != nil {
		t.Fatal(err)
	}
	if err := j.append(Event{Kind: "text_delta", Text: "not committed"}); err == nil {
		t.Fatal("unexpected write success")
	}
	select {
	case <-wake:
		t.Fatal("failed storage woke the commit reader")
	default:
	}
	if marks, _ := j.commits.Drain(); len(marks) != 0 || j.log.Count() != after {
		t.Fatalf("failed storage changed the committed prefix: %v, %d", marks, j.log.Count())
	}
}

func TestCommittedPrefixIncludesGroupedPreviewDelimiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		j, f := deltaJournal(t)
		e := &Engine{runs: map[RunID]*activeRun{"delta": {journal: j}}}
		for _, text := range []string{"line\nbreak", "두 번째", "last"} {
			if err := j.stageDelta("text_delta", text); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := CommittedPrefix(e, "delta", 2); !errors.Is(err, recordlog.ErrRange) {
			t.Fatalf("staged preview counted before publication: %v", err)
		}
		if err := j.flush(); err != nil {
			t.Fatal(err)
		}
		if f.syncs != 1 {
			t.Fatalf("preview syncs = %d, want one group", f.syncs)
		}
		raw, err := os.ReadFile(j.path)
		if err != nil {
			t.Fatal(err)
		}
		ends := []int{0}
		for i, b := range raw {
			if b == '\n' {
				ends = append(ends, i+1)
			}
		}
		if len(ends) != 5 || ends[4] != len(raw) {
			t.Fatalf("expected four complete records, ends = %v", ends)
		}
		for seq, end := range ends {
			want := Prefix{Through: uint64(seq), ByteEnd: int64(end), SHA256: sha256.Sum256(raw[:end])}
			if got, err := CommittedPrefix(e, "delta", uint64(seq)); err != nil || got != want {
				t.Fatalf("sequence %d: got %+v, %v; want %+v", seq, got, err, want)
			}
		}
	})
}

func TestCommittedPrefixUnavailableRuns(t *testing.T) {
	e := new(Engine)
	e.noteProblem(recordlog.Problem{Kind: "run", ID: "quarantined"})
	e.reserveReleased(recordlog.Problem{Kind: "run", ID: "released"})
	for _, id := range []RunID{"unknown", "quarantined", "released"} {
		if _, err := CommittedPrefix(e, id, 0); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s empty prefix: got %v, want ErrNotFound", id, err)
		}
	}
}

type prefixReadGate struct {
	*os.File
	entered atomic.Bool
	read    chan struct{}
	resume  chan struct{}
	ctx     context.Context
}

func (f *prefixReadGate) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	if f.entered.CompareAndSwap(false, true) {
		close(f.read)
		select {
		case <-f.resume:
		case <-f.ctx.Done():
			return 0, f.ctx.Err()
		}
	}
	return n, err
}

func TestCommittedPrefixChangedDuringErase(t *testing.T) {
	j, _ := deltaJournal(t)
	if err := j.append(Event{Kind: "text_delta", Text: "secret"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	f := &prefixReadGate{File: j.file, read: make(chan struct{}), resume: make(chan struct{}), ctx: ctx}
	log, err := recordlog.Open(f, nil)
	if err != nil {
		t.Fatal(err)
	}
	j.log = log
	e := &Engine{runs: map[RunID]*activeRun{"delta": {journal: j}}}
	done := make(chan error, 1)
	go func() {
		_, err := CommittedPrefix(e, "delta", 2)
		done <- err
	}()
	select {
	case <-f.read:
	case <-ctx.Done():
		t.Fatal("prefix read did not start")
	}
	e.mu.Lock()
	err = j.redact("erasure", []ErasedEvent{{Sequence: 2, Fields: []ErasedRange{{Path: "/text", End: 6}}}})
	e.mu.Unlock()
	close(f.resume)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrPrefixChanged) {
			t.Fatalf("overlapping replacement: got %v, want ErrPrefixChanged", err)
		}
	case <-ctx.Done():
		t.Fatal("prefix read did not finish")
	}
	raw, err := os.ReadFile(j.path)
	if err != nil || bytes.Contains(raw, []byte("secret")) {
		t.Fatalf("expected erased journal on disk: %v", err)
	}
	want := Prefix{Through: 2, ByteEnd: int64(len(raw)), SHA256: sha256.Sum256(raw)}
	if got, err := CommittedPrefix(e, "delta", 2); err != nil || got != want {
		t.Fatalf("retry: got %+v, %v; want %+v", got, err, want)
	}
}

func TestJournalInvalidationSurvivesLaterAppendBeforeDrain(t *testing.T) {
	j, err := openJournal(filepath.Join(t.TempDir(), "rewrite.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	j.commits = new(CommitFeed)
	if err := j.append(Event{Kind: "state", Run: &Run{ID: "rewrite", State: Completed}}); err != nil {
		t.Fatal(err)
	}
	if err := j.append(Event{Kind: "text_delta", Text: "secret"}); err != nil {
		t.Fatal(err)
	}
	if err := j.redact("erasure", []ErasedEvent{{Sequence: 2, Fields: []ErasedRange{{Path: "/text", End: 6}}}}); err != nil {
		t.Fatal(err)
	}
	if err := j.append(Event{Kind: "text_delta", Text: "later"}); err != nil {
		t.Fatal(err)
	}
	marks, _ := j.commits.Drain()
	if marks["rewrite"] != (CommitMark{Through: 3, Invalidated: true}) {
		t.Fatalf("append obscured a rewrite: %v", marks)
	}
	event, err := j.eventLocked(2)
	if err != nil || event.Text == "secret" || event.Redaction == nil {
		t.Fatalf("invalidation still exposed the old record: %+v, %v", event, err)
	}
}
