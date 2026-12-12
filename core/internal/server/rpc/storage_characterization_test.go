package rpc

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/core/testdata/storagefixture"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/service/testdata/indexfixture"
	"github.com/bivlabs/biv/core/internal/store/reservations"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

func storageScreen(t *testing.T, auth screenFixture, dir string, caught bool) screenFixture {
	t.Helper()
	now := func() time.Time { return time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC) }
	f, _, _ := durableScreen(t, auth, core.Config{Directory: dir, Clock: now}, func(e *core.Engine) service.HistoryIndex { return indexfixture.New(t, e, caught) })
	return f
}

func durableScreen(t *testing.T, auth screenFixture, cfg core.Config, withIndex ...func(*core.Engine) service.HistoryIndex) (screenFixture, *core.Engine, *service.Threads) {
	t.Helper()
	return durableServer(t, screenFixture{New(auth.server.store, "storage"), auth.token}, cfg, withIndex...)
}

func durableServer(t *testing.T, auth screenFixture, cfg core.Config, withIndex ...func(*core.Engine) service.HistoryIndex) (screenFixture, *core.Engine, *service.Threads) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	feed := new(core.CommitFeed)
	cfg.Commits = []*core.CommitFeed{feed}
	e, err := activefixture.New(t, ctx, fixtureConfig(t, cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	s := auth.server
	store, records, err := reservations.Open(cfg.Directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	var source service.HistoryIndex
	if len(withIndex) > 0 {
		source = withIndex[0](e)
	}
	threads, _ := service.NewHistoryReaders(e, present.English, source)
	threads.Durable = store
	if err := threads.Recover(ctx, records); err != nil {
		t.Fatal(err)
	}
	v, err := RegisterView(ctx, s, e, feed, present.English, cfg.Clock, threads.ReservedThreads()...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); <-v.Done() })
	if err := RegisterThreads(s, v, threads); err != nil {
		t.Fatal(err)
	}
	return screenFixture{s, auth.token}, e, threads
}

func TestStorageCharacterizationThreadList(t *testing.T) {
	for _, caught := range []bool{false, true} {
		t.Run(fmt.Sprintf("caught=%t", caught), func(t *testing.T) {
			var r *indexfixture.Reader
			f, _, _ := durableScreen(t, newScreens(t), core.Config{Directory: storagefixture.Threads(t, "../../core/testdata")}, func(e *core.Engine) service.HistoryIndex { r = indexfixture.New(t, e, caught); return r })
			checkThreadPages(t, f)
			r.Verify(t)
		})
	}
}

func checkThreadPages(t *testing.T, f screenFixture) {
	operator := f.dial(t, nil)
	who, err := f.server.store.Authenticate(f.token)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := f.server.store.Register(who, control.Registration{RequestID: "reader", ClientName: "reader",
		Workspaces: []string{"/"}, Grants: []string{"read"}, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	restricted := screenFixture{f.server, reader.Token}.dial(t, nil)
	pages := func(peer viewPeer, workspace string) []p.ThreadListResult {
		t.Helper()
		q := p.ThreadListParams{Workspace: workspace, Limit: 1}
		var pages []p.ThreadListResult
		for {
			page := invoke[p.ThreadListResult](t, peer, "thread/list", q)
			q.Cursor = page.Next
			if q.Cursor != "" {
				page.Next = "<cursor>"
			}
			pages = append(pages, page)
			if q.Cursor == "" {
				return pages
			}
			if len(pages) > 4 {
				t.Fatal("cursor failed to advance past the four fixture threads")
			}
		}
	}
	storagefixture.Golden(t, "thread-list", map[string][]p.ThreadListResult{
		"all": pages(operator, ""), "workspace": pages(operator, storagefixture.Workspace),
		"without-user-memory-grant": pages(restricted, storagefixture.Workspace),
	})
}

func TestStorageCharacterizationThreadHistoryCuts(t *testing.T) {
	for _, caught := range []bool{false, true} {
		t.Run(fmt.Sprintf("caught=%t", caught), func(t *testing.T) { checkHistoryCuts(t, caught) })
	}
}

func checkHistoryCuts(t *testing.T, caught bool) {
	f := storageScreen(t, newScreens(t), storagefixture.Threads(t, "../../core/testdata"), caught)
	c := f.dial(t, nil)
	read := func(id p.ThreadID) p.ThreadReadResult {
		return invoke[p.ThreadReadResult](t, c, "thread/read", p.ThreadReadParams{Thread: id})
	}
	storagefixture.Golden(t, "history-cuts", map[string]p.ThreadReadResult{
		"parent-at-end": read("notes"), "branch-after-parent-event-10": read("branch"),
	})
}

func TestStorageCharacterizationEmptyThreadSurvivesRestart(t *testing.T) {
	for _, caught := range []bool{false, true} {
		t.Run(fmt.Sprintf("caught=%t", caught), func(t *testing.T) { checkEmptyThreadRestart(t, caught) })
	}
}

func checkEmptyThreadRestart(t *testing.T, caught bool) {
	dir, workspace, auth := t.TempDir(), t.TempDir(), newScreens(t)
	var created p.Thread
	observations := map[string][]string{}
	for _, boot := range []string{"before-restart", "after-restart"} {
		if !t.Run(boot, func(t *testing.T) {
			c := storageScreen(t, auth, dir, caught).dial(t, nil)
			if boot == "before-restart" {
				created = invoke[p.ThreadResult](t, c, "thread/start", p.ThreadStartParams{RequestKey: "empty", Workspace: workspace}).Thread
				if created.ID == "" || created.Workspace != workspace || created.Turns != 0 || created.CreatedAt.IsZero() || !created.CreatedAt.Equal(created.UpdatedAt) {
					t.Fatalf("invalid empty reservation: %+v", created)
				}
			}
			page := invoke[p.ThreadListResult](t, c, "thread/list", p.ThreadListParams{Workspace: workspace})
			if page.Next != "" || len(page.Threads) != 1 {
				t.Fatalf("expected only the reserved thread: %+v", page)
			}
			observations[boot] = []string{}
			for _, thread := range page.Threads {
				if thread != created {
					t.Fatalf("listed reservation differs from thread/start: %+v, want %+v", thread, created)
				}
				observations[boot] = append(observations[boot], "started-empty-thread")
			}
		}) {
			return
		}
	}
	storagefixture.Golden(t, "empty-restart", observations)
}
