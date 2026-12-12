package threadindex

import (
	"bytes"
	"context"
	"errors"

	"github.com/bivlabs/biv/core/internal/core"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
)

type Indexer struct {
	*Reader
	engine *core.Engine
	index  runStore
}

type runStore interface {
	Cuts(context.Context) ([]store.CutRow, error)
	Cut(context.Context, string) (store.CutRow, bool, error)
	Projection(context.Context, string) (store.Projection, error)
	ApplyRun(context.Context, store.RunRows) error
	AdvanceRun(context.Context, store.RunRows, store.CutRow) error
	DeleteRun(context.Context, string) error
}

func New(e *core.Engine, i *store.Index) *Indexer { return NewReader(i, nil).Indexer(e) }

func (r *Reader) Indexer(e *core.Engine) *Indexer { return &Indexer{Reader: r, engine: e, index: r.db} }

func Rebuild(ctx context.Context, e *core.Engine, freshPath string) (*store.Index, error) {
	return store.Rebuild(ctx, freshPath, func(ctx context.Context, i *store.Index) error { return New(e, i).Sync(ctx) })
}

func (x *Indexer) Sync(ctx context.Context) (err error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	defer func() { x.ready = err == nil }()
	cuts, err := x.index.Cuts(ctx)
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	for _, r := range x.engine.List() {
		seen[string(r.ID)] = true
		if err := x.update(ctx, r.ID, false); err != nil {
			return err
		}
	}
	for _, c := range cuts {
		if !seen[c.RunID] {
			if err := x.index.DeleteRun(ctx, c.RunID); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func (x *Indexer) Run(ctx context.Context, feed *core.CommitFeed) error {
	if feed == nil {
		return errors.New("missing thread index commit feed")
	}
	x.mu.Lock()
	x.feed = feed
	x.mu.Unlock()
	if err := x.Sync(ctx); err != nil {
		return err
	}
	for {
		wake, err := x.drain(ctx, feed)
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		}
	}
}

func (x *Indexer) drain(ctx context.Context, feed *core.CommitFeed) (wakeNext <-chan struct{}, err error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	defer func() {
		if err != nil {
			x.ready = false
		}
	}()
	marks, wake := feed.Drain()
	for id, m := range marks {
		if err := x.update(ctx, id, m.Invalidated); err != nil {
			return nil, err
		}
	}
	return wake, nil
}

func (x *Indexer) update(ctx context.Context, id core.RunID, force bool) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := x.once(ctx, id, force)
		switch {
		case errors.Is(err, core.ErrPrefixChanged), errors.Is(err, store.ErrCutChanged):
			continue
		case errors.Is(err, core.ErrNotFound), errors.Is(err, core.ErrQuarantined):
			return x.index.DeleteRun(ctx, string(id))
		default:
			return err
		}
	}
}

func (x *Indexer) prefix(id core.RunID, through uint64) (core.Prefix, error) {
	p, err := core.CommittedPrefix(x.engine, id, through)
	if err != nil {
		r, _, statusErr := x.engine.Status(id)
		if statusErr != nil {
			return p, statusErr
		}
		if r.Sequence < through {
			return p, core.ErrPrefixChanged
		}
	}
	return p, err
}

func (x *Indexer) once(ctx context.Context, id core.RunID, force bool) error {
	run, _, err := x.engine.Status(id)
	if err != nil {
		return err
	}
	if core.MemoryExtractionRun(run) {
		return x.index.DeleteRun(ctx, string(id))
	}
	c, ok, err := x.index.Cut(ctx, string(id))
	if err != nil {
		return err
	}
	target, err := x.prefix(id, run.Sequence)
	if err != nil {
		return err
	}
	var after int64
	var prior store.Projection
	if !force && ok && c.ProjectorVersion == ProjectorVersion && c.Through > 0 && uint64(c.Through) <= target.Through {
		old := target
		if uint64(c.Through) != target.Through {
			old, err = x.prefix(id, uint64(c.Through))
			if err != nil {
				return err
			}
		}
		if old.ByteEnd == c.ByteEnd && bytes.Equal(old.SHA256[:], c.PrefixSHA256) {
			if old == target {
				return nil
			}
			prior, err = x.index.Projection(ctx, string(id))
			if err != nil {
				return err
			}
			after = c.Through
		}
	}
	s, err := begin(run, target, prior, after, core.ToolItemKindLookup(x.engine))
	if err != nil {
		return err
	}
	for s.pos < int64(target.Through) {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, batch, _, err := x.engine.EventBatch(id, uint64(s.pos))
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return core.ErrPrefixChanged
		}
		for _, e := range batch {
			if e.Sequence > target.Through {
				break
			}
			if err := s.apply(e); err != nil {
				return err
			}
		}
	}
	rows, err := s.finish()
	if err != nil {
		return err
	}
	check, err := x.prefix(id, target.Through)
	if err != nil {
		return err
	}
	if check != target {
		return core.ErrPrefixChanged
	}
	if after != 0 {
		err = x.index.AdvanceRun(ctx, rows, c)
	} else {
		err = x.index.ApplyRun(ctx, rows)
	}
	if err != nil {
		return err
	}
	check, err = x.prefix(id, target.Through)
	if err == nil && check != target {
		return core.ErrPrefixChanged
	}
	return err
}
