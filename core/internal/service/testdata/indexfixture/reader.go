package indexfixture

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/service/threadindex"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
)

type Reader struct {
	r                 *threadindex.Reader
	want              bool
	indexed, fallback atomic.Int64
}

func New(t *testing.T, e *core.Engine, caught bool) *Reader {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	i, err := store.OpenIndex(t.Context(), filepath.Join(dir, "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	r := &Reader{r: threadindex.NewReader(i, nil), want: caught}
	gate := make(chan struct{})
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		select {
		case <-ctx.Done():
			done <- nil
		case <-gate:
			done <- r.r.Indexer(e).Sync(ctx)
		}
	}()
	t.Cleanup(func() {
		cancel()
		if !caught {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
		if err := i.Close(); err != nil {
			t.Error(err)
		}
	})
	if caught {
		close(gate)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (r *Reader) count(ok bool) {
	if ok {
		r.indexed.Add(1)
	} else {
		r.fallback.Add(1)
	}
}

func (r *Reader) ListThreads(ctx context.Context, runs []core.Run, ws string) ([]store.Thread, bool) {
	rows, ok := r.r.ListThreads(ctx, runs, ws)
	r.count(ok)
	return rows, ok
}
func (r *Reader) Search(ctx context.Context, q string, n int, before time.Time, runs []core.Run, forgot func(string, uint64) bool) (core.ConversationSearch, bool) {
	out, ok := r.r.Search(ctx, q, n, before, runs, forgot)
	r.count(ok)
	return out, ok
}
func (r *Reader) Verify(t *testing.T) {
	t.Helper()
	i, f := r.indexed.Load(), r.fallback.Load()
	if r.want && (i == 0 || f != 0) || !r.want && (f == 0 || i != 0) {
		t.Fatalf("want indexed=%t; indexed %d, fallback %d", r.want, i, f)
	}
}
