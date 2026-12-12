package rpc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/reservations"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRecoveredReservationFirstTurn(t *testing.T) {
	auth, dir := newScreens(t), t.TempDir()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := core.Config{Directory: dir, Credentials: viewCredentials{}, Backends: map[provider.Name]provider.Backend{
		provider.OpenAI: viewModel{complete: func(ctx context.Context, _ func(string) error) (provider.Turn, error) {
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}},
	}}
	q := p.ThreadStartParams{Workspace: ws, RequestKey: "reserve"}
	var th p.Thread
	var admitted p.Turn
	var winner p.TurnStartParams
	if !t.Run("reserve", func(t *testing.T) {
		f, e, _ := durableScreen(t, auth, cfg)
		if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
			t.Fatal(err)
		}
		watch := f.dial(t, nil)
		cut := watch.attach(t, p.AttachParams{})
		th = invoke[p.ThreadResult](t, f.dial(t, nil), "thread/start", q).Thread
		m := watch.recv(t)
		var update p.ThreadUpdated
		if m.Method != "thread/updated" || json.Unmarshal(m.Params, &update) != nil || update.Seq != cut.Seq+1 || update.Thread != th ||
			len(e.List()) != 0 || f.dial(t, nil).attach(t, p.AttachParams{}).Seq != update.Seq {
			t.Fatalf("reservation did not produce exactly one update and no run: %+v", m)
		}
	}) {
		return
	}
	if !t.Run("recover-and-race", func(t *testing.T) {
		f, e, _ := durableScreen(t, auth, cfg)
		cut := f.dial(t, nil).attach(t, p.AttachParams{})
		if cut.Seq != 0 || len(cut.Snapshot.Threads) != 1 || cut.Snapshot.Threads[0] != th {
			t.Fatalf("reservation not silently restored: %+v", cut)
		}
		a, b := f.dial(t, nil), f.dial(t, nil)
		if got := invoke[p.ThreadResult](t, a, "thread/start", q).Thread; got != th {
			t.Fatalf("retried reservation: %+v, want %+v", got, th)
		}
		changed := q
		changed.Workspace = t.TempDir()
		expectFault(t, a, "thread/start", changed, p.CodeBiv, p.ErrConflict)
		history := invoke[p.ThreadReadResult](t, a, "thread/read", p.ThreadReadParams{Thread: th.ID})
		if history.Thread != th || len(history.Turns) != 0 {
			t.Fatalf("recovered history: %+v", history)
		}
		peers := []viewPeer{a, b}
		starts := []p.TurnStartParams{{Thread: th.ID, Text: "first", RequestKey: "a"}, {Thread: th.ID, Text: "second", RequestKey: "b"}}
		for i, peer := range peers {
			peer.send(t, starts[i].RequestKey, "turn/start", starts[i])
		}
		var won, lost int
		for i, peer := range peers {
			m := peer.recv(t)
			var result p.TurnResult
			switch {
			case m.Error == nil && json.Unmarshal(m.Result, &result) == nil:
				won++
				admitted, winner = result.Turn, starts[i]
			case m.Error != nil && m.Error.Data != nil && m.Error.Data.Kind == p.ErrConflict:
				lost++
			default:
				t.Fatalf("unexpected first-turn result: %+v", m)
			}
		}
		if won != 1 || lost != 1 || admitted.Thread != th.ID || len(e.List()) != 1 {
			t.Fatalf("won %d, lost %d, turn %+v, runs %d", won, lost, admitted, len(e.List()))
		}
		invoke[p.TurnResult](t, a, "turn/stop", p.TurnStopParams{Turn: admitted.ID, RequestKey: "stop"})
		waitTurn(t, e, admitted.ID)
		list := invoke[p.ThreadListResult](t, a, "thread/list", p.ThreadListParams{})
		if len(list.Threads) != 1 || list.Threads[0].ID != th.ID || list.Threads[0].Turns != 1 || list.Threads[0].CreatedAt != th.CreatedAt {
			t.Fatalf("admitted thread: %+v", list)
		}
	}) {
		return
	}
	t.Run("skip-consumed", func(t *testing.T) {
		f, e, ops := durableScreen(t, auth, cfg)
		a := f.dial(t, nil)
		list := invoke[p.ThreadListResult](t, a, "thread/list", p.ThreadListParams{})
		if len(ops.ReservedThreads()) != 0 || len(list.Threads) != 1 || list.Threads[0].Turns != 1 || list.Threads[0].ID != th.ID {
			t.Fatalf("consumed reservation restored: %+v", list)
		}
		if retry := invoke[p.TurnResult](t, a, "turn/start", winner); retry.Turn.ID != admitted.ID || len(e.List()) != 1 {
			t.Fatalf("lost first-turn receipt: %+v", retry)
		}
	})
}

func TestReservationAppendFailurePublishesNothing(t *testing.T) {
	f, e, ops := durableScreen(t, newScreens(t), core.Config{Directory: t.TempDir()})
	working := ops.Durable
	broken, _, err := reservations.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := broken.Close(); err != nil {
		t.Fatal(err)
	}
	ops.Durable = broken
	who, err := f.server.store.Authenticate(f.token)
	if err != nil {
		t.Fatal(err)
	}
	q := p.ThreadStartParams{Workspace: t.TempDir(), RequestKey: "failed"}
	if _, err := ops.Start(t.Context(), who, q); err == nil {
		t.Fatal("closed log accepted reservation")
	}
	cut := f.dial(t, nil).attach(t, p.AttachParams{})
	if cut.Seq != 0 || len(cut.Snapshot.Threads) != 0 || len(ops.ReservedThreads()) != 0 || len(e.List()) != 0 {
		t.Fatalf("failed append became visible: %+v", cut)
	}
	ops.Durable = working
	q.Workspace = t.TempDir()
	if _, err := ops.Start(t.Context(), who, q); err != nil {
		t.Fatalf("failed append bound the request key: %v", err)
	}
}

func TestRecoveredForkUsesOriginalCut(t *testing.T) {
	auth, dir := newScreens(t), t.TempDir()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := core.Config{Directory: dir, Credentials: viewCredentials{}, Backends: map[provider.Name]provider.Backend{
		provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
			return provider.Turn{Text: "done"}, nil
		}},
	}}
	var src core.Run
	var fork, orphan p.Thread
	if !t.Run("reserve", func(t *testing.T) {
		f, e, _ := durableScreen(t, auth, cfg)
		if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
			t.Fatal(err)
		}
		a := f.dial(t, nil)
		parent := invoke[p.ThreadResult](t, a, "thread/start", p.ThreadStartParams{Workspace: ws, RequestKey: "root"}).Thread
		first := invoke[p.TurnResult](t, a, "turn/start", p.TurnStartParams{Thread: parent.ID, Text: "first", RequestKey: "first"})
		src = waitTurn(t, e, first.Turn.ID)
		q := p.ThreadForkParams{Thread: parent.ID, AfterTurn: first.Turn.ID, RequestKey: "fork"}
		fork = invoke[p.ThreadResult](t, a, "thread/fork", q).Thread
		q.RequestKey = "orphan"
		orphan = invoke[p.ThreadResult](t, a, "thread/fork", q).Thread
		_, err := e.ChangeSessionLabel(t.Context(), core.SessionLabelChange{RequestID: "later", Workspace: ws, SessionID: src.SessionID, Label: "later"})
		if err != nil {
			t.Fatal(err)
		}
	}) {
		return
	}
	if !t.Run("admit", func(t *testing.T) {
		f, e, _ := durableScreen(t, auth, cfg)
		a := f.dial(t, nil)
		r := invoke[p.TurnResult](t, a, "turn/start", p.TurnStartParams{Thread: fork.ID, Text: "branch", RequestKey: "branch"})
		branch := waitTurn(t, e, r.Turn.ID)
		if ref := branch.Request.Fork; ref == nil || ref.RunID != src.ID || ref.Sequence != src.Sequence {
			t.Fatalf("lost parent cut: %+v, want %s at %d", ref, src.ID, src.Sequence)
		}
	}) {
		return
	}
	if err := os.Rename(filepath.Join(dir, "runs", string(src.ID)+".jsonl"), filepath.Join(dir, "missing-parent")); err != nil {
		t.Fatal(err)
	}
	t.Run("missing-parent", func(t *testing.T) {
		f, e, ops := durableScreen(t, auth, cfg)
		var found bool
		for _, th := range ops.ReservedThreads() {
			if th == orphan {
				found = true
			}
		}
		if !found {
			t.Fatal("missing parent discarded the reservation")
		}
		before := len(e.List())
		expectFault(t, f.dial(t, nil), "turn/start", p.TurnStartParams{Thread: orphan.ID, Text: "orphan", RequestKey: "orphan"}, p.CodeBiv, p.ErrNotFound)
		if len(e.List()) != before {
			t.Fatal("missing parent admitted a run")
		}
	})
}
