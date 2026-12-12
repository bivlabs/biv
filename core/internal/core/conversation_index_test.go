package core_test

import (
	"context"
	"database/sql"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service/threadindex"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
)

func TestConversationIndexWriteFailureDoesNotBlockTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := shadowPath(t)
	db, err := store.OpenIndex(ctx, path)
	searchOK(t, err)
	defer db.Close()
	reader := threadindex.NewReader(db, nil)
	sqlDB, err := sqlite.Open(ctx, path, sqlite.Options{})
	searchOK(t, err)
	searchOK(t, sqlDB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER fail_index BEFORE INSERT ON source_cut BEGIN SELECT RAISE(ABORT,'test index write failure'); END`)
		return err
	}))
	searchOK(t, sqlDB.Close())
	feed := new(core.CommitFeed)
	adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "indexedlater"}, nil
	}}
	e, err := newTestEngine(t, ctx, core.Config{Directory: t.TempDir(), Commits: []*core.CommitFeed{feed}, Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}, ConversationIndex: reader.Search})
	searchOK(t, err)
	defer e.Close()
	worker := reader.Indexer(e)
	searchOK(t, worker.Sync(ctx))
	done := make(chan struct{})
	var writeErr error
	go func() { defer close(done); writeErr = worker.Run(ctx, feed) }()
	defer func() { cancel(); <-done }()
	in := request(t)
	r, err := e.Submit(ctx, in)
	searchOK(t, err)
	if final := completed(t, e, r.ID); final.State != core.Completed {
		t.Fatal(final)
	}
	select {
	case <-done:
		if writeErr == nil || !strings.Contains(writeErr.Error(), "test index write failure") || ctx.Err() != nil {
			t.Fatalf("index did not fail independently: %v", writeErr)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if reader.CaughtUp(ctx, e.List()) {
		t.Fatal("failed writer still serving")
	}
	got, err := core.SearchConversations(ctx, e, core.ConversationQuery{Workspace: in.Workspace, Query: "indexedlater"}, func(core.Run) bool { return true }, reader.Search)
	searchOK(t, err)
	if len(got.Matches) != 1 || got.Matches[0].RunID != r.ID {
		t.Fatal(got)
	}
}

func TestConversationRuntimeIndexUsesOnlyPriorRuns(t *testing.T) {
	ctx := t.Context()
	db, err := store.OpenIndex(ctx, shadowPath(t))
	searchOK(t, err)
	defer db.Close()
	reader := threadindex.NewReader(db, nil)
	var hits atomic.Int64
	index := func(ctx context.Context, q string, n int, before time.Time, runs []core.Run, forgot func(string, uint64) bool) (core.ConversationSearch, bool) {
		result, ok := reader.Search(ctx, q, n, before, runs, forgot)
		if ok && len(runs) == 1 && len(result.Matches) == 1 {
			hits.Add(1)
		}
		return result, ok
	}
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if len(in.Messages) == 1 && in.Messages[0].Content == "look back" {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "search", Name: "conversation_search", Arguments: []byte(`{"query":"cedar"}`)}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}}
	e, err := newTestEngine(t, ctx, core.Config{Directory: t.TempDir(), ConversationIndex: index, Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	searchOK(t, err)
	defer e.Close()
	in := request(t)
	in.Prompt = "cedar"
	in.MemoryScope = "workspace"
	if r := offerRun(t, e, in); r.State != core.Completed {
		t.Fatal(r)
	}
	searchOK(t, reader.Indexer(e).Sync(ctx))
	in.RequestID = "recall"
	in.Prompt = "look back"
	in.MaxTurns = 3
	if r := offerRun(t, e, in); r.State != core.Completed || hits.Load() != 1 {
		t.Fatalf("%s; indexed searches with one eligible prior hit: %d", r.State, hits.Load())
	}
}
