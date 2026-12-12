package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

type Prefix struct {
	Through uint64
	ByteEnd int64
	SHA256  [32]byte
}

var ErrPrefixChanged = errors.New("committed journal prefix changed")

func CommittedPrefix(e *Engine, id RunID, through uint64) (Prefix, error) {
	e.mu.Lock()
	active := e.runs[id]
	hidden := e.quarantinedRunLocked(id)
	e.mu.Unlock()
	if active == nil || hidden {
		return Prefix{}, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	file := j.file
	reader, err := j.log.Prefix(through)
	j.mu.Unlock()
	if err != nil {
		return Prefix{}, err
	}
	hash := sha256.New()
	_, err = io.CopyN(hash, reader, reader.Size())
	prefix := Prefix{Through: through, ByteEnd: reader.Size()}
	hash.Sum(prefix.SHA256[:0])
	j.mu.Lock()
	changed := file != j.file
	j.mu.Unlock()
	if changed {
		return Prefix{}, ErrPrefixChanged
	}
	if err != nil {
		return Prefix{}, fmt.Errorf("read committed journal prefix: %w", err)
	}
	return prefix, nil
}

type CommitMark struct {
	Through     uint64
	Invalidated bool
}

type CommitFeed struct {
	mu      sync.Mutex
	invalid atomic.Bool
	pending map[RunID]CommitMark
	wake    chan struct{}
}

func (f *CommitFeed) Invalidated() bool { return f != nil && f.invalid.Load() }

func (f *CommitFeed) Drain() (map[RunID]CommitMark, <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pending := f.pending
	f.pending = nil
	f.invalid.Store(false)
	if f.wake == nil {
		f.wake = make(chan struct{})
	}
	return pending, f.wake
}

func (f *CommitFeed) mark(id RunID, through uint64, invalidated bool) {
	if f == nil || through == 0 {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending == nil {
		f.pending = make(map[RunID]CommitMark)
	}
	previous := f.pending[id]
	if invalidated {
		f.invalid.Store(true)
	}
	f.pending[id] = CommitMark{Through: through, Invalidated: previous.Invalidated || invalidated}
	if f.wake != nil {
		close(f.wake)
		f.wake = nil
	}
}

type journal struct {
	approvalLife         approvalLifetime
	lastPlan             *PlanReading
	loadHooks            func() ([]hooks.Hook, error)
	hooks                *extport.RunHooks
	saveClosing          bool
	mu                   sync.Mutex
	run                  Run
	changed              chan struct{}
	commits              *CommitFeed
	otherCommits         []*CommitFeed
	path                 string
	file                 *os.File
	log                  *recordlog.Log
	deltas               *deltaBatch
	writing              *deltaBatch
	cancelOnDeltaFailure func()
	index                journalIndex
	evidenceBytes        int
	recovering           *RecoveredFrom
	replaced             map[string]map[string]int
	picturesKept         map[string]bool
	picturesHeld         bool
}

const (
	deltaWindow = 8 * time.Millisecond
	deltaBytes  = 32 << 10
)

type deltaBatch struct {
	records [][]byte
	bytes   int
	last    time.Time
	timer   *time.Timer
	written chan struct{}
	publish func() error
}

func (j *journal) stageDelta(kind, text string) error {
	if kind != "text_delta" && kind != "thinking_delta" {
		return fmt.Errorf("%w: not a display delta: %s", ErrInvalid, kind)
	}
	arrived := time.Now()
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.log.Err(); err != nil {
		return err
	}
	seq := j.log.Count() + 1
	if b := j.writing; b != nil {
		seq += uint64(len(b.records))
		select {
		case <-b.written:
			if err := j.finishGroupLocked(); err != nil {
				return err
			}
		default:
		}
	}
	if j.deltas != nil {
		seq += uint64(len(j.deltas.records))
	}
	now := time.Now().UTC()
	raw, err := json.Marshal(Event{Sequence: seq, RunID: j.run.ID, Time: now, Kind: kind, Text: text})
	if err != nil {
		return fmt.Errorf("encode run event: %w", err)
	}
	size := len(raw) + 1
	if j.deltas != nil && j.deltas.bytes+size > deltaBytes {
		if err := j.flushLocked(); err != nil {
			return err
		}
	}
	if j.deltas == nil {
		b := new(deltaBatch)
		j.deltas = b
		b.timer = time.AfterFunc(deltaWindow-time.Since(arrived), func() {
			j.mu.Lock()
			defer j.mu.Unlock()
			if j.deltas == b {
				j.startGroupLocked()
			}
		})
	}
	b := j.deltas
	b.records = append(b.records, raw)
	b.bytes += size
	b.last = now
	if b.bytes >= deltaBytes {
		return j.flushLocked()
	}
	return nil
}

func (j *journal) flush() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.flushLocked()
}

func (j *journal) flushLocked() error {
	if err := j.startGroupLocked(); err != nil {
		return err
	}
	return j.finishGroupLocked()
}

func (j *journal) startGroupLocked() error {
	if err := j.finishGroupLocked(); err != nil {
		return err
	}
	b := j.deltas
	if b == nil {
		return nil
	}
	b.timer.Stop()
	j.deltas, j.writing = nil, b
	b.written = make(chan struct{})
	log := j.log
	go func() {
		b.publish = log.WriteGroup(b.records)
		close(b.written)
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.writing == b {
			j.finishGroupLocked()
		}
	}()
	return nil
}

func (j *journal) finishGroupLocked() error {
	b := j.writing
	if b == nil {
		return j.log.Err()
	}
	<-b.written
	j.writing = nil
	if err := b.publish(); err != nil {
		if j.deltas != nil {
			j.deltas.timer.Stop()
			j.deltas = nil
		}
		if j.cancelOnDeltaFailure != nil {
			j.cancelOnDeltaFailure()
		}
		return j.storageFailure(err)
	}
	j.run.Sequence = j.log.Count()
	if j.run.State == Running {
		j.run.UpdatedAt = b.last
	}
	j.publishLocked()
	return nil
}

func openJournal(path string) (_ *journal, err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open journal: %w", err)
	}
	return loadJournal(file, path)
}

func loadJournal(file *os.File, path string) (_ *journal, err error) {
	owned := true
	defer func() {
		if owned {
			if closeErr := file.Close(); closeErr != nil {
				err = errors.Join(err, closeErr)
			}
		}
	}()
	j := &journal{path: path, file: file, changed: make(chan struct{})}
	problem := runJournalProblem(path)
	j.log, err = recordlog.Open(file, func(sequence uint64, raw []byte) error {
		var event Event
		if err := json.Unmarshal(raw, &event); err != nil {
			return corruptRun(problem, sequence, "invalid_json", err)
		}
		if event.Sequence != sequence {
			return corruptRun(problem, sequence, "sequence_gap", ErrInvalid)
		}
		if sequence == 1 {
			problem = runAdmissionProblem(path, event)
		} else if problem.Attributed && event.RunID != "" && string(event.RunID) != problem.ID {
			return corruptRun(runJournalProblem(path), sequence, "identity_mismatch", ErrInvalid)
		} else if problem.Attributed && event.Run != nil &&
			(string(event.Run.ID) != problem.ID || event.Run.Request.RequestID != problem.RequestID ||
				event.Run.Request.Workspace != problem.Workspace || string(event.Run.SessionID) != problem.SessionID) {
			return corruptRun(runJournalProblem(path), sequence, "identity_mismatch", ErrInvalid)
		}
		if evidenceEvent(event.Kind) {
			j.evidenceBytes += len(raw) + 1
		}
		if event.Run != nil {
			j.run = *event.Run
		}
		j.run.Sequence = sequence
		j.indexEvent(event)
		return nil
	})
	if err != nil {
		var corruption *recordlog.Corruption
		if errors.As(err, &corruption) {
			err = corruption
		}
		return nil, err
	}
	owned = false
	return j, nil
}

func adoptRewritten(j, fresh *journal) *os.File {
	old, run := j.file, fresh.run
	run.DisplayLanguage = j.run.DisplayLanguage
	if run.State != j.run.State {
		run.State, run.Error = j.run.State, j.run.Error
	}
	j.file, j.log, j.index, j.evidenceBytes, j.run = fresh.file, fresh.log, fresh.index, fresh.evidenceBytes, run
	return old
}

func holdsLiveWords(active *activeRun, run Run) bool {
	held := run.State == NeedsAnswer || run.State == AnswerReady
	return run.State == Running || held && active.ctx != nil && active.ctx.Err() == nil
}

func (j *journal) append(event Event) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	_, err := j.appendLocked(event)
	return err
}

func (j *journal) appendLocked(event Event) (Event, error) {
	if d := event.ApprovalDecision; d != nil && IsProtectedApproval(d.ApprovalID) {
		return commitProtectedDecisionLocked(j, event)
	}
	if event.Kind == "stop_requested" || event.Run != nil && event.Run.State != Running {
		stopped := event.Kind == "stop_requested" || event.Run.State == Cancelled
		if err := settleProtectedLocked(j, true, stopped); err != nil {
			return Event{}, err
		}
	}
	if event.Hold == nil && j.index.heldCall != "" && event.Message != nil && event.Message.ToolCallID == j.index.heldCall {
		if seq := j.index.resumedAnswer; seq != 0 && !event.Message.IsError {
			answer, err := j.eventLocked(seq)
			if err != nil || answer.Message != nil && answer.Message.Content == event.Message.Content {
				return answer, err
			}
		}
		return Event{}, ErrConflict
	}
	end := j.lastPlan != nil && (event.CompletionVerdict != nil && !event.CompletionVerdict.Repair ||
		event.Kind == "state" && event.Run != nil && event.Run.State != Running)
	if end {
		event.PlanReading = j.lastPlan
	}
	written, err := j.appendReservedLocked(event, 0)
	if end && err == nil {
		j.lastPlan = nil
	}
	return written, err
}

func (j *journal) appendReservedLocked(event Event, reserve int) (Event, error) {
	if err := j.flushLocked(); err != nil {
		return Event{}, err
	}
	event.raw = nil
	event.Sequence = j.log.Count() + 1
	if v := event.CompletionVerdict; v != nil {
		for i := range v.Checks {
			if v.Checks[i].Sequence == 0 && v.Checks[i].Outcome != "unchecked" {
				v.Checks[i].Sequence = event.Sequence
			}
		}
	}
	event.RunID = j.run.ID
	event.Time = time.Now().UTC()
	if event.Run != nil {
		snapshot := snapshotRun(*event.Run)
		snapshot.Sequence = event.Sequence
		snapshot.UpdatedAt = event.Time
		event.Run = &snapshot
		event.RunID = snapshot.ID
	}
	data, err := json.Marshal(event)
	if err != nil {
		return Event{}, fmt.Errorf("encode run event: %w", err)
	}
	if evidenceEvent(event.Kind) && len(data)+1+reserve > (32<<20)-j.evidenceBytes {
		return Event{}, fmt.Errorf("%w: run evidence storage limit reached", ErrConflict)
	}
	if err := j.log.Append(data); err != nil {
		return Event{}, j.storageFailure(err)
	}
	event.raw = data
	if evidenceEvent(event.Kind) {
		j.evidenceBytes += len(data) + 1
	}
	if event.Run != nil {
		j.run = *event.Run
	}
	j.run.Sequence = event.Sequence
	if j.run.State == Running || event.Run != nil {
		j.run.UpdatedAt = event.Time
	}
	j.indexEvent(event)
	j.publishLocked()
	return event, nil
}

func (j *journal) setCommitFeeds(feeds []*CommitFeed) {
	if len(feeds) != 0 {
		j.commits, j.otherCommits = feeds[0], feeds[1:]
	}
}

func (j *journal) markCommits(id RunID, through uint64, invalidated bool) {
	j.commits.mark(id, through, invalidated)
	for _, feed := range j.otherCommits {
		feed.mark(id, through, invalidated)
	}
}

func (j *journal) publishLocked() {
	close(j.changed)
	j.changed = make(chan struct{})
	j.markCommits(j.run.ID, j.run.Sequence, false)
}

func (j *journal) storageFailure(err error) error {
	if j.run.State == Running {
		j.run.State = Failed
		j.run.Error = "run journal write failed"
	}
	close(j.changed)
	j.changed = make(chan struct{})
	return fmt.Errorf("persist run event: %w", err)
}

func (j *journal) state() (Run, <-chan struct{}) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return snapshotRun(j.run), j.changed
}

func (j *journal) eventLocked(sequence uint64) (Event, error) {
	raw, err := j.log.Read(sequence)
	if err != nil {
		if errors.Is(err, recordlog.ErrRange) {
			err = fmt.Errorf("%w: event sequence is outside the journal", ErrInvalid)
		}
		return Event{}, err
	}
	return decodeJournalEvent(sequence, raw)
}

func decodeJournalEvent(sequence uint64, raw []byte) (Event, error) {
	var event Event
	if err := json.Unmarshal(raw, &event); err != nil {
		return Event{}, fmt.Errorf("decode committed journal record: %w", err)
	}
	if event.Sequence != sequence {
		return Event{}, fmt.Errorf("%w: journal sequence gap", ErrInvalid)
	}
	return event, nil
}

func (j *journal) scanLocked(after, through uint64, visit func(Event) error) error {
	return j.log.Scan(after, through, func(sequence uint64, raw []byte) error {
		event, err := decodeJournalEvent(sequence, raw)
		if err != nil {
			return err
		}
		return visit(event)
	})
}

func (j *journal) snapshot(after uint64) (Run, []Event, <-chan struct{}, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	after = min(after, j.log.Count())
	var events []Event
	err := j.scanLocked(after, j.log.Count(), func(event Event) error {
		events = append(events, event)
		return nil
	})
	if err != nil {
		return snapshotRun(j.run), nil, j.changed, err
	}
	return snapshotRun(j.run), events, j.changed, nil
}

func (j *journal) batch(after uint64) (Run, []Event, <-chan struct{}, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	after = min(after, j.log.Count())
	records, err := j.log.Batch(after, j.log.Count(), 128, 1<<20)
	if err != nil {
		return snapshotRun(j.run), nil, j.changed, err
	}
	events := make([]Event, 0, len(records))
	for i, raw := range records {
		event, err := decodeJournalEvent(after+uint64(i)+1, raw)
		if err != nil {
			return snapshotRun(j.run), nil, j.changed, err
		}
		events = append(events, event)
	}
	return snapshotRun(j.run), events, j.changed, nil
}

func (j *journal) close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.writing == nil && j.deltas == nil {
		return j.file.Close()
	}
	return errors.Join(j.flushLocked(), j.file.Close())
}
