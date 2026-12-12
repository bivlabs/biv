package threadindex

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
	p "github.com/bivlabs/biv/core/protocol"
)

type gatedUpdate struct {
	*store.Index
	entered, release chan struct{}
}

func (g gatedUpdate) AdvanceRun(ctx context.Context, rows store.RunRows, cut store.CutRow) error {
	close(g.entered)
	select {
	case <-g.release:
		return g.Index.AdvanceRun(ctx, rows, cut)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestServingReaderFollowsOnlyCommittedCuts(t *testing.T) {
	ctx := testContext(t)
	feed := new(core.CommitFeed)
	e := engine(t, ctx, fixture(t), feed)
	path := filepath.Join(privateDir(t), "index.sqlite")
	idx := index(t, ctx, path)
	x := New(e, idx)
	x.feed = feed
	check(t, x.Sync(ctx))
	run := func() core.Run { r, _, err := e.Status("foreign"); check(t, err); return r }
	if !x.CaughtUp(ctx, []core.Run{run()}) {
		t.Fatal("synchronized run refused")
	}
	execute(t, ctx, path, `UPDATE threads SET title='index-only marker' WHERE thread_id='foreign'`)
	threads, _ := service.NewHistoryReaders(e, present.English, x.Reader)
	who := operator(t)
	assertTitle := func(want string) {
		t.Helper()
		out, err := threads.List(ctx, who, p.ThreadListParams{Workspace: "/work/other"})
		check(t, err)
		if len(out.Threads) != 1 || out.Threads[0].Title != want {
			t.Fatalf("want %q: %+v", want, out.Threads)
		}
	}
	assertTitle("index-only marker")
	changeLabel(t, ctx, e, 0, "new label")
	assertTitle("new label")
	if x.CaughtUp(ctx, []core.Run{run()}) {
		t.Fatal("stale committed sequence accepted")
	}
	g := gatedUpdate{idx, make(chan struct{}), make(chan struct{})}
	x.index = g
	work, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	var drainErr error
	go func() { defer close(done); _, drainErr = x.drain(work, feed) }()
	defer func() { cancel(); <-done }()
	select {
	case <-g.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	q := core.ConversationQuery{Workspace: "/work/other", Query: "foreign-only"}
	all := func(core.Run) bool { return true }
	want, err := e.SearchConversations(ctx, q, all)
	check(t, err)
	got, err := core.SearchConversations(ctx, e, q, all, x.Search)
	check(t, err)
	a, err := json.Marshal(want)
	check(t, err)
	b, err := json.Marshal(got)
	check(t, err)
	if string(a) != string(b) || x.CaughtUp(ctx, []core.Run{run()}) {
		t.Fatalf("blocked writer: %s vs %s", a, b)
	}
	close(g.release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check(t, drainErr)
	if !x.CaughtUp(ctx, []core.Run{run()}) {
		t.Fatal("committed suffix not served")
	}
	prior := run()
	eraseForeign(t, ctx, e)
	if run().Sequence != prior.Sequence || x.CaughtUp(ctx, []core.Run{run()}) {
		t.Fatal("same-sequence erasure served old generation")
	}
	_, err = x.drain(ctx, feed)
	check(t, err)
	if !x.CaughtUp(ctx, []core.Run{run()}) {
		t.Fatal("reprojected erasure not served")
	}
}
