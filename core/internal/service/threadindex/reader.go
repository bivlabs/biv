package threadindex

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
)

type Reader struct {
	db     *store.Index
	mu     sync.RWMutex
	ready  bool
	feed   *core.CommitFeed
	failed atomic.Bool
	report func(error)
}

func NewReader(db *store.Index, report func(error)) *Reader { return &Reader{db: db, report: report} }

func (r *Reader) failure(ctx context.Context, err error) {
	if ctx.Err() == nil && r.failed.CompareAndSwap(false, true) && r.report != nil {
		r.report(err)
	}
}

func (r *Reader) read(ctx context.Context, runs []core.Run, f func() error) bool {
	if r == nil || r.failed.Load() || !r.mu.TryRLock() {
		return false
	}
	defer r.mu.RUnlock()
	if !r.ready || r.feed.Invalidated() {
		return false
	}
	cuts, err := r.db.Cuts(ctx)
	if err != nil {
		r.failure(ctx, err)
		return false
	}
	m := make(map[core.RunID]uint64, len(cuts))
	for _, c := range cuts {
		if c.ProjectorVersion == ProjectorVersion && c.Through > 0 {
			m[core.RunID(c.RunID)] = uint64(c.Through)
		}
	}
	for _, run := range runs {
		n, ok := m[run.ID]
		if !ok || n != run.Sequence {
			return false
		}
	}
	if f != nil {
		if err := f(); err != nil {
			r.failure(ctx, err)
			return false
		}
	}
	return !r.feed.Invalidated()
}

func (r *Reader) CaughtUp(ctx context.Context, runs []core.Run) bool {
	return r.read(ctx, runs, nil)
}

func (r *Reader) ListThreads(ctx context.Context, runs []core.Run, workspace string) (rows []store.Thread, ok bool) {
	ok = r.read(ctx, runs, func() (err error) {
		rows, err = r.db.Threads(ctx, store.ThreadQuery{Workspace: workspace, Limit: math.MaxInt})
		return err
	})
	return rows, ok
}

func (r *Reader) Search(ctx context.Context, query string, limit int, before time.Time, runs []core.Run, forgotten func(string, uint64) bool) (out core.ConversationSearch, ok bool) {
	ok = r.read(ctx, runs, func() (err error) {
		candidates := make([]RunCandidate, len(runs))
		for i, run := range runs {
			candidates[i] = RunCandidate{run.ID, run.SessionID, run.State}
		}
		out, err = NewSearcher(r.db).Search(ctx, query, limit, before, candidates, forgotten)
		return err
	})
	return out, ok
}
