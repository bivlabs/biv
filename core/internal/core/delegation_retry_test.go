package core_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

func TestDelegationBudgetRetryAfterHeadroomChange(t *testing.T) {
	q := request(t)
	q.Loop.Version, q.Auth, q.MaxTurns = 1, provider.OAuth, 10
	cfg := core.Config{Directory: t.TempDir(), Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{
		provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) { return provider.Turn{Text: "done"}, nil }},
	}}
	open := func() *core.Engine {
		e, err := newTestEngine(t, t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	run := offerRun(t, e, q)
	if err := e.Quota.Record(quota.Status{Provider: string(q.Provider), Auth: string(q.Auth), Source: "query", ObservedAt: time.Now(), Windows: []quota.Window{{Name: "weekly", UsedPercent: 30}}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open()
	defer e.Close()
	replay, err := e.Submit(t.Context(), q)
	if err != nil || replay.ID != run.ID || replay.Sequence != run.Sequence || replay.Request.MaxTasks != 1 || replay.Request.TaskTurns != 9 {
		t.Fatalf("replay %s budget %d/%d seq %d: %v", replay.ID, replay.Request.MaxTasks, replay.Request.TaskTurns, replay.Sequence, err)
	}
	q.MaxTasks, q.TaskTurns = replay.Request.MaxTasks, replay.Request.TaskTurns
	if _, err := e.Submit(t.Context(), q); !errors.Is(err, core.ErrConflict) || len(e.List()) != 1 {
		t.Fatalf("changed input: %v", err)
	}
	q.RequestID, q.MaxTasks, q.TaskTurns = "fresh", 0, 0
	if fresh := offerRun(t, e, q); fresh.Request.MaxTasks != 4 {
		t.Fatalf("fresh %d", fresh.Request.MaxTasks)
	}
}
