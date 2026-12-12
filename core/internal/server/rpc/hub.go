package rpc

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

type View struct {
	mu         sync.Mutex
	languages  languageChanges
	start      string
	now        func() time.Time
	head       uint64
	models     bool
	ring       historyRing
	window     deltaWindow
	index      snapshotIndex
	screens    map[*subscription]struct{}
	blobs      map[p.BlobRef]viewBlob
	refs       map[viewBlob]p.BlobRef
	nextBlob   uint64
	rebuilding chan struct{}
	err        error
	done       chan struct{}
	settled    func(p.ThreadID)
}

type viewSource interface {
	List() []core.Run
	SessionLabels(string) ([]core.SessionLabel, error)
	Event(core.RunID, uint64) (core.Run, core.Event, error)
	EventBatch(core.RunID, uint64) (core.Run, []core.Event, <-chan struct{}, error)
}

type consumer struct {
	presentations sync.WaitGroup
	preview       *service.Threads
	v             *View
	source        viewSource
	lang          present.Lang
	itemKind      func(string) p.ItemKind
	cursor        map[core.RunID]uint64
	active        map[core.RunID]*present.Run
}

func RegisterView(ctx context.Context, s *Server, engine *core.Engine, feed *core.CommitFeed, lang present.Lang, now func() time.Time, reserved ...p.Thread) (*View, error) {
	if s.incarnation == "" || feed == nil || engine == nil {
		return nil, errors.New("view needs an engine, a commit feed and a startup incarnation")
	}
	v := newView(s.incarnation, now)
	for _, t := range reserved {
		v.index.threads[t.ID] = &t
	}
	c := consumer{v: v, source: engine, lang: lang, preview: s.preview, itemKind: core.ToolItemKindLookup(engine),
		cursor: map[core.RunID]uint64{}, active: map[core.RunID]*present.Run{}}
	if err := c.bootstrap(ctx); err != nil {
		return nil, err
	}
	marks, wake := feed.Drain()
	if err := c.consume(ctx, marks, false); err != nil {
		return nil, err
	}
	if err := s.Register("session/attach", v.attach); err != nil {
		return nil, err
	}
	if err := s.Register("blob/read", v.readBlob); err != nil {
		delete(s.methods, "session/attach")
		return nil, err
	}
	if err := s.Register(p.ItemTimesMethod, itemTimes(engine, s.preview)); err != nil {
		delete(s.methods, "session/attach")
		delete(s.methods, "blob/read")
		return nil, err
	}
	go func() {
		var err error
		defer func() {
			v.mu.Lock()
			v.err = err
			v.disconnectLocked()
			v.blobs = nil
			v.refs = nil
			v.ring = historyRing{}
			v.window = deltaWindow{}
			v.index = snapshotIndex{}
			v.mu.Unlock()
			c.presentations.Wait()
			close(v.done)
		}()
		for {
			select {
			case <-ctx.Done():
				err = ctx.Err()
				return
			case <-wake:
				marks, wake = feed.Drain()
				if err = c.consume(ctx, marks, true); err != nil {
					return
				}
			}
		}
	}()
	return v, nil
}

func newView(start string, now func() time.Time) *View {
	if now == nil {
		now = time.Now
	}
	return &View{start: start, now: now, index: newIndex(), screens: map[*subscription]struct{}{}, blobs: map[p.BlobRef]viewBlob{}, refs: map[viewBlob]p.BlobRef{}, done: make(chan struct{})}
}

func (v *View) Done() <-chan struct{} { return v.done }
func (v *View) Err() error            { v.mu.Lock(); defer v.mu.Unlock(); return v.err }

func (c *consumer) bootstrap(ctx context.Context) error {
	workspaces := map[string]bool{}
	for _, r := range c.source.List() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if core.MemoryExtractionRun(r) {
			c.cursor[r.ID] = r.Sequence
			continue
		}
		c.v.index.header(r)
		workspaces[r.Request.Workspace] = true
		if r.State == core.Running {
			if err := c.read(ctx, r.ID, r.Sequence, false); err != nil {
				return err
			}
		} else {
			c.cursor[r.ID] = r.Sequence
			if r.SessionIndex == 1 && r.ParentRunID == "" && r.Depth == 0 && r.Request.Loop.Version == 1 {
				_, first, err := c.source.Event(r.ID, 1)
				if err != nil {
					return err
				}
				c.v.index.firstRequest(first)
			}
		}
	}
	for ws := range workspaces {
		labels, err := c.source.SessionLabels(ws)
		if err != nil {
			return err
		}
		for _, l := range labels {
			if l.Revision <= c.cursor[l.RootRunID] {
				var at time.Time
				if l.Record != nil {
					at = l.Record.Time
				}
				c.v.index.label(p.ThreadID(l.SessionID), l.Label, at)
			}
		}
	}
	return nil
}

func (c *consumer) consume(ctx context.Context, marks map[core.RunID]core.CommitMark, live bool) error {
	v := c.v
	var rebuilding bool
	v.mu.Lock()
	for id, m := range marks {
		if !m.Invalidated {
			continue
		}
		if !rebuilding {
			rebuilding = true
			v.rebuilding = make(chan struct{})
			v.disconnectLocked()
			v.ring = historyRing{}
			v.window = deltaWindow{}
		}
		delete(c.cursor, id)
		delete(c.active, id)
		v.index.invalidate(id)
		for ref, b := range v.blobs {
			if b.run == p.TurnID(id) {
				delete(v.blobs, ref)
				delete(v.refs, b)
			}
		}
	}
	v.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(marks)) {
		m := marks[id]
		if err := c.read(ctx, id, m.Through, live && !m.Invalidated); err != nil {
			return err
		}
	}
	if rebuilding {
		v.mu.Lock()
		if live {
			v.head++
		}
		v.ring = historyRing{}
		close(v.rebuilding)
		v.rebuilding = nil
		v.mu.Unlock()
	}
	return nil
}

func (c *consumer) read(ctx context.Context, id core.RunID, through uint64, live bool) error {
	for c.cursor[id] < through {
		if err := ctx.Err(); err != nil {
			return err
		}
		run, events, _, err := c.source.EventBatch(id, c.cursor[id])
		if err != nil {
			return err
		}
		if core.MemoryExtractionRun(run) {
			c.cursor[id] = through
			return nil
		}
		if len(events) == 0 {
			return fmt.Errorf("missing committed events for %s at %d", id, c.cursor[id]+1)
		}
		for _, e := range events {
			if e.Sequence != c.cursor[id]+1 || e.RunID != id {
				return fmt.Errorf("unexpected event for %s at %d", id, e.Sequence)
			}
			if e.Sequence > through {
				break
			}
			if e.Sequence == 1 {
				c.active[id] = present.NewRunIn(present.LiveLanguage(run, c.lang), c.itemKind, c.v.now().Location())
				if c.preview != nil {
					c.active[id].Preview = c.preview.PreviewKind(ctx, run)
				}
			}
			var changes []present.Change
			if projector := c.active[id]; projector != nil {
				changes = projector.Apply(e)
				if live && e.Kind == "state" && e.Run != nil && e.Run.State == core.Completed && c.preview != nil {
					if card := present.VerifiedResult(projector); card != nil {
						c.presentResult(*e.Run, *card)
					}
				}
			}
			v := c.v
			v.mu.Lock()
			err = v.applyLocked(e, changes, live)
			settled := v.settled
			v.mu.Unlock()
			if err != nil {
				return err
			}
			if e.Run != nil && e.Run.State != core.Running {
				delete(c.active, id)
				if settled != nil {
					settled(p.ThreadID(e.Run.SessionID))
				}
			}
			c.cursor[id] = e.Sequence
		}
	}
	return nil
}

func (v *View) applyLocked(e core.Event, changes []present.Change, live bool) error {
	if live && e.Sequence == 1 && e.Run != nil && e.Run.Request.Loop.Version == 1 {
		for _, language := range v.languages.take() {
			if err := v.publishLocked("settings/updated", p.SettingsUpdated{Change: p.Change{Seq: v.head + 1}, Language: language}, nil); err != nil {
				return err
			}
		}
	}
	var thread *p.Thread
	if e.Run != nil {
		thread = v.index.header(*e.Run)
		if t := v.index.firstRequest(e); t != nil {
			thread = t
		}
	}
	if l := e.SessionLabel; l != nil {
		thread = v.index.label(p.ThreadID(l.SessionID), l.Label, e.Time)
	}
	if thread != nil && live {
		if err := v.publishLocked("thread/updated", p.ThreadUpdated{Change: p.Change{Seq: v.head + 1}, Thread: *thread}, nil); err != nil {
			return err
		}
	}
	for _, c := range changes {
		v.index.apply(c)
		if !live || c.Kind == present.TurnUpdated {
			continue
		}
		method := string(c.Kind)
		change := p.Change{Seq: v.head + 1}
		var payload any
		switch {
		case c.Item != nil:
			item := v.fitItem(*c.Item)
			payload = p.ItemChanged{Change: change, Item: item}
		case c.Turn != nil:
			turn := *c.Turn
			if !v.models {
				turn.Provider = ""
			}
			payload = p.TurnChanged{Change: change, Turn: turn}
		case c.Approval != nil:
			payload = p.ApprovalChanged{Change: change, Approval: *c.Approval}
		case c.Question != nil:
			payload = p.QuestionChanged{Change: change, Question: *c.Question}
		case c.Delta != nil:
			if err := v.publishDelta(*c.Delta); err != nil {
				return err
			}
			continue
		default:
			return fmt.Errorf("unknown view change %q", method)
		}
		if err := v.publishLocked(method, payload, nil); err != nil {
			return err
		}
	}
	return nil
}

func (v *View) publishLocked(method string, payload any, d *p.ItemDelta) error {
	f, err := encodeChange(method, payload, d)
	if err != nil {
		return err
	}
	v.head++
	v.ring.add(f, v.now())
	if len(v.screens) == 0 {
		v.window = deltaWindow{}
		return nil
	}
	frame := v.window.prepare(f)
	for s := range v.screens {
		if !s.live.push(frame) {
			s.closeLocked()
			continue
		}
		s.signal()
	}
	return nil
}

func (v *View) disconnectLocked() {
	for s := range v.screens {
		s.closeLocked()
	}
}
