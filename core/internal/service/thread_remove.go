package service

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/removal"
	p "github.com/bivlabs/biv/core/protocol"
)

type ThreadRemoval struct {
	Threads      *Threads
	Registry     *removal.Registry
	Marks        *removal.Marks
	Index        interface{ Sync(context.Context) error }
	Now          func() time.Time
	Publish      func(p.ThreadRemoved, *p.Thread) error
	PublishLeave func(p.ThreadID, bool) error
	mu           sync.Mutex
	offered      map[core.RunID]map[p.ThreadID]string
	started      bool
	stop         func() bool
	base         context.Context
	due          map[p.ThreadID]time.Time
	leaveMu      sync.Mutex
	waiting      map[p.ThreadID]bool
	after        func(time.Duration, func()) func() bool
	leaveTried   func(p.ThreadID)
}

var errRemovalNotReady = errors.New("conversation removal is not ready yet")

type removalTarget struct {
	candidate runtools.ConversationCandidate
	record    removal.Record
	runs      []core.Run
}

func (t removalTarget) live() bool { return t.record.ID == "" }

func (s *ThreadRemoval) OfferedTitle(run core.Run, conversation string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.offered[run.ID][p.ThreadID(conversation)]
}

func (s *ThreadRemoval) RemoveConversation(ctx context.Context, run core.Run, _ string, args runtools.RemoveConversationArgs) (runtools.RemoveConversationResult, error) {
	out := runtools.RemoveConversationResult{Action: args.Action}
	if s.Threads == nil || s.Registry == nil {
		return out, errRemovalNotReady
	}
	if args.Action == runtools.RemoveOnLeave || args.Action == runtools.KeepOnLeave {
		return s.markOnLeave(ctx, run, args.Action == runtools.RemoveOnLeave)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now().UTC()
	targets, err := s.targets(ctx, run, args, now)
	if err != nil {
		return out, err
	}
	if args.Conversation != "" && len(targets) == 0 {
		out.Refused = runtools.RemoveNotOffered
		if _, offered := s.offered[run.ID][p.ThreadID(args.Conversation)]; offered {
			out.Refused = runtools.RemoveNotFound
		}
		return out, nil
	}
	if args.Action == runtools.RemoveFind || len(targets) != 1 || args.Action == runtools.RemoveDeleteNow && args.Conversation == "" {
		s.offer(run.ID, targets)
		for _, t := range targets {
			out.Candidates = append(out.Candidates, t.candidate)
		}
		if len(targets) == 0 {
			out.Refused = runtools.RemoveNotFound
		}
		return out, nil
	}
	t := targets[0]
	s.offer(run.ID, targets)
	out.Conversation = &t.candidate
	switch {
	case args.Action == runtools.RemoveRestore:
		return s.restore(ctx, out, t, now)
	case !t.live():
		if out.Refused = s.removedReaders(t.record); out.Refused != "" {
			return out, nil
		}
		t.record.State, t.record.At = removal.Deleted, now
		if err := s.Registry.Append(t.record); err != nil {
			return out, err
		}
		out.NotesDeleted, err = s.finishDelete(ctx, t.record)
		out.Done = err == nil
		return out, err
	}
	if out.Refused = s.liveRefusal(run, t); out.Refused != "" {
		return out, nil
	}
	return s.removeLive(ctx, out, t, now, args.Action == runtools.RemoveDeleteNow)
}

func (s *ThreadRemoval) removeLive(ctx context.Context, out runtools.RemoveConversationResult, t removalTarget, now time.Time, deleteNow bool) (runtools.RemoveConversationResult, error) {
	record, aside, refused, err := s.detach(ctx, t, now)
	if refused != "" || err != nil {
		out.Refused = refused
		return out, err
	}
	if deleteNow {
		record.State = removal.Deleted
	}
	if err := s.Registry.Append(record); err != nil {
		return out, errors.Join(err, s.undoDetach(record))
	}
	if err := s.Registry.MoveOut(record); err != nil {
		return out, err
	}
	if record.State == removal.Deleted {
		out.NotesDeleted, err = s.finishDelete(ctx, record)
		out.Done = err == nil
		return out, err
	}
	out.NotesAside, out.Until, out.Done = aside, &record.Until, true
	return out, errors.Join(s.sync(ctx), s.publish(p.ThreadRemoved{Thread: p.ThreadID(record.Thread), State: p.ThreadRemovedRemoved,
		Title: record.Title, Until: &record.Until}, nil), s.armLocked())
}

func (s *ThreadRemoval) detach(ctx context.Context, t removalTarget, now time.Time) (removal.Record, int, string, error) {
	e := s.Threads.Engine
	detached, aside, err := core.DetachConversation(e, core.SessionID(t.candidate.ID))
	switch {
	case errors.Is(err, core.ErrConversationBusy):
		return removal.Record{}, 0, runtools.RemoveRunning, nil
	case errors.Is(err, core.ErrNotFound):
		return removal.Record{}, 0, runtools.RemoveNotFound, nil
	}
	record := removal.Record{Version: 1, ID: rand.Text(), State: removal.Removed, Thread: t.candidate.ID,
		Workspace: t.runs[0].Request.Workspace, Title: t.candidate.Title, Created: t.candidate.Created, Turns: t.candidate.Turns,
		Until: now.Add(removal.Keep), At: now}
	if fork := t.runs[0].Request.Fork; fork != nil {
		record.Reads = []string{string(fork.RunID)}
	}
	for _, run := range detached {
		file := removal.RunFile{ID: string(run.ID), RequestID: run.RequestID}
		var digestErr error
		file.Bytes, file.SHA256, digestErr = removal.Digest(s.Registry.Journal(file))
		err = errors.Join(err, digestErr)
		record.Runs = append(record.Runs, file)
	}
	if err != nil {
		return record, 0, "", errors.Join(err, s.undoDetach(record))
	}
	if store := s.Threads.Reminders; store != nil {
		entries, err := store.Conversation(record.Workspace, record.Thread)
		for _, entry := range entries {
			if entry.State == reminders.Active {
				if _, pauseErr := store.Pause(record.Workspace, entry.ID, now); pauseErr == nil {
					record.Reminders = append(record.Reminders, entry.ID)
				}
			}
		}
		if err != nil {
			return record, 0, "", errors.Join(err, s.undoDetach(record))
		}
	}
	return record, aside, "", nil
}

func (s *ThreadRemoval) undoDetach(record removal.Record) error {
	paths := make([]string, 0, len(record.Runs))
	for _, run := range record.Runs {
		paths = append(paths, s.Registry.Journal(run))
	}
	_, err := core.AttachConversation(s.Threads.Engine, paths)
	return errors.Join(err, s.resume(record))
}

func (s *ThreadRemoval) restore(ctx context.Context, out runtools.RemoveConversationResult, t removalTarget, now time.Time) (runtools.RemoveConversationResult, error) {
	record := t.record
	if !now.Before(record.Until) {
		out.Refused = runtools.RemoveExpired
		return out, nil
	}
	record.State, record.At = removal.Restored, now
	if err := s.Registry.Append(record); err != nil {
		return out, err
	}
	if err := s.Registry.MoveBack(record); err != nil {
		return out, err
	}
	paths := make([]string, 0, len(record.Runs))
	for _, run := range record.Runs {
		paths = append(paths, s.Registry.Journal(run))
	}
	back, err := core.AttachConversation(s.Threads.Engine, paths)
	if err != nil {
		t.record.At = now
		return out, errors.Join(err, s.Registry.Append(t.record), s.Registry.MoveOut(t.record))
	}
	out.NotesBack, out.Done = back, true
	thread, err := s.thread(ctx, p.ThreadID(record.Thread))
	return out, errors.Join(err, leaveRestored(ctx, s, record), s.resume(record), s.sync(ctx),
		s.publish(p.ThreadRemoved{Thread: p.ThreadID(record.Thread), State: p.ThreadRemovedRestored, Title: record.Title}, thread), s.armLocked())
}

func (s *ThreadRemoval) finishDelete(ctx context.Context, record removal.Record) (int, error) {
	ids := make([]core.RunID, 0, len(record.Runs))
	for _, run := range record.Runs {
		ids = append(ids, core.RunID(run.ID))
	}
	deleted, err := core.DeleteConversationNotes(ctx, s.Threads.Engine, ids, "removal-"+record.ID)
	if err != nil {
		return deleted, err
	}
	if store := s.Threads.Reminders; store != nil {
		for _, id := range record.Reminders {
			if _, err := store.Cancel(record.Workspace, id, s.Now()); err != nil && !errors.Is(err, reminders.ErrNotFound) {
				return deleted, err
			}
		}
	}
	if err := s.clearDraft(ctx, record); err != nil {
		return deleted, err
	}
	if err := s.Registry.Purge(record); err != nil {
		return deleted, err
	}
	return deleted, errors.Join(s.sync(ctx), s.publish(p.ThreadRemoved{Thread: p.ThreadID(record.Thread), State: p.ThreadRemovedDeleted, Title: record.Title}, nil))
}

func (s *ThreadRemoval) clearDraft(ctx context.Context, record removal.Record) error {
	e := s.Threads.Engine
	key := drafts.Key{Workspace: record.Workspace, SessionID: record.Thread}
	current, err := e.Drafts.Get(ctx, key)
	if err != nil || current.Revision == 0 {
		return err
	}
	_, err = e.Drafts.Put(ctx, drafts.Change{Key: key, RequestID: "removal-" + record.ID, ExpectedRevision: current.Revision,
		Images: &[]images.Ref{}, ClearIntent: current.Intent != nil})
	return err
}

func (s *ThreadRemoval) resume(record removal.Record) error {
	store := s.Threads.Reminders
	if store == nil {
		return nil
	}
	var err error
	for _, id := range record.Reminders {
		if _, resumeErr := store.Resume(record.Workspace, id, s.Now()); resumeErr != nil && !errors.Is(resumeErr, reminders.ErrState) &&
			!errors.Is(resumeErr, reminders.ErrNotFound) {
			err = errors.Join(err, resumeErr)
		}
	}
	return err
}

func (s *ThreadRemoval) offer(run core.RunID, targets []removalTarget) {
	if s.offered == nil || len(s.offered) > 64 {
		s.offered = map[core.RunID]map[p.ThreadID]string{}
	}
	if s.offered[run] == nil {
		s.offered[run] = map[p.ThreadID]string{}
	}
	for _, t := range targets {
		s.offered[run][p.ThreadID(t.candidate.ID)] = t.candidate.Title
	}
}

func (s *ThreadRemoval) sync(ctx context.Context) error {
	if s.Index == nil {
		return nil
	}
	return s.Index.Sync(ctx)
}

func (s *ThreadRemoval) publish(n p.ThreadRemoved, thread *p.Thread) error {
	if s.Publish == nil {
		return nil
	}
	return s.Publish(n, thread)
}

func (s *ThreadRemoval) thread(ctx context.Context, id p.ThreadID) (*p.Thread, error) {
	cat := s.Threads.catalog()
	runs := cat.groups[id]
	t, err := s.Threads.summary(id, runs, cat, threadLabels{})
	if err != nil {
		return nil, err
	}
	t.LastState, err = s.Threads.lastState(ctx, id, runs)
	return &t, err
}

func (s *ThreadRemoval) Removals() []p.ThreadRemoved {
	var out []p.ThreadRemoved
	for _, record := range s.Registry.Records() {
		switch record.State {
		case removal.Removed:
			until := record.Until
			out = append(out, p.ThreadRemoved{Thread: p.ThreadID(record.Thread), State: p.ThreadRemovedRemoved, Title: record.Title, Until: &until})
		case removal.Deleted:
			out = append(out, p.ThreadRemoved{Thread: p.ThreadID(record.Thread), State: p.ThreadRemovedDeleted})
		}
	}
	return out
}

func (s *ThreadRemoval) Start(ctx context.Context) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started, s.base = true, ctx
	for _, thread := range s.Leaving() {
		s.dueLocked(thread, s.Now().UTC().Add(LeaveGrace))
	}
	if err := s.armLocked(); err != nil {
		return func() {}
	}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.stop != nil {
			s.stop()
		}
		s.started, s.stop = false, nil
	}
}

func (s *ThreadRemoval) armLocked() error {
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
	var next time.Time
	for _, record := range s.Registry.Records() {
		if record.State == removal.Removed && (next.IsZero() || record.Until.Before(next)) {
			next = record.Until
		}
	}
	for _, at := range s.due {
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	if !s.started || next.IsZero() || s.base.Err() != nil {
		return nil
	}
	ctx := s.base
	after := s.after
	if after == nil {
		after = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	s.stop = after(max(0, next.Sub(s.Now())), func() { _ = s.Sweep(ctx) })
	return nil
}

func (s *ThreadRemoval) Sweep(ctx context.Context) error {
	if s.Threads == nil || s.Registry == nil {
		return errRemovalNotReady
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now().UTC()
	var err error
	for _, record := range s.Registry.Records() {
		switch {
		case record.State == removal.Removed && !now.Before(record.Until):
			record.State, record.At = removal.Deleted, now
			if appendErr := s.Registry.Append(record); appendErr != nil {
				err = errors.Join(err, appendErr)
				continue
			}
		case record.State != removal.Deleted || !s.Registry.Held(record) && !slices.ContainsFunc(record.Runs, s.journalPresent):
			continue
		}
		_, deleteErr := s.finishDelete(ctx, record)
		err = errors.Join(err, deleteErr)
	}
	if s.Marks != nil {
		err = errors.Join(err, s.leaveDueLocked(ctx, now))
	}
	return errors.Join(err, s.armLocked())
}
