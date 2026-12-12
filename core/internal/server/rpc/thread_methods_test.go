package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func threadEngine(t *testing.T, model provider.Backend) viewEngine {
	t.Helper()
	f := engineView(t, model)
	if _, err := f.engine.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterThreads(f.server, f.view, service.NewThreads(f.engine, present.English)); err != nil {
		t.Fatal(err)
	}
	return f
}

func invoke[T any](t *testing.T, c viewPeer, method string, params any) T {
	t.Helper()
	c.send(t, "req", method, params)
	m := c.recv(t)
	var out T
	if m.ID != "req" || m.Error != nil || json.Unmarshal(m.Result, &out) != nil {
		t.Fatalf("%s: %+v %s", method, m, m.Result)
	}
	return out
}

func expectFault(t *testing.T, c viewPeer, method string, params any, code int, kind p.ErrorKind) *p.Error {
	t.Helper()
	c.send(t, "req", method, params)
	m := c.recv(t)
	if m.Error == nil || m.Error.Code != code || kind != "" && (m.Error.Data == nil || m.Error.Data.Kind != kind) {
		t.Fatalf("%s: expected %d %s, got %+v", method, code, kind, m)
	}
	return m.Error
}

func waitTurn(t *testing.T, e *core.Engine, id p.TurnID) core.Run {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		r, changed, err := e.Status(core.RunID(id))
		if err != nil {
			t.Fatal(err)
		}
		if r.State != core.Running {
			return r
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestConnectionLoopRequest(t *testing.T) {
	f := threadEngine(t, viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "ok"}, nil
	}})
	peer := f.dial(t, nil)
	th := invoke[p.ThreadResult](t, peer, "thread/start", p.ThreadStartParams{Workspace: f.workspace, RequestKey: "new"}).Thread
	q := p.TurnStartParams{Thread: th.ID, Text: "hello", RequestKey: "turn", Loop: p.LoopRequest{Version: 1}}
	result := invoke[p.TurnResult](t, peer, "turn/start", q)
	r := waitTurn(t, f.engine, result.Turn.ID)
	if r.State != core.Completed || r.Request.Loop != q.Loop {
		t.Fatalf("admitted loop: %+v, state: %s", r.Request.Loop, r.State)
	}
	q.Loop.Reads = 4
	expectFault(t, peer, "turn/start", q, p.CodeBiv, p.ErrConflict)
}

func TestReservedTurnAdmissionLostResponseAndStop(t *testing.T) {
	f := threadEngine(t, viewModel{complete: func(ctx context.Context, _ func(string) error) (provider.Turn, error) {
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}})
	peer := f.dial(t, nil)
	watch := f.dial(t, nil)
	watch.attach(t, p.AttachParams{})
	start := p.ThreadStartParams{Workspace: f.workspace, RequestKey: "one"}
	th := invoke[p.ThreadResult](t, peer, "thread/start", start).Thread
	if th.Turns != 0 || len(f.engine.List()) != 0 {
		t.Fatal("reservation created a run")
	}
	var change p.ThreadUpdated
	m := watch.recv(t)
	if m.Method != "thread/updated" || json.Unmarshal(m.Params, &change) != nil || change.Thread != th {
		t.Fatal("reservation not published", m)
	}
	q := p.TurnStartParams{Thread: th.ID, Text: "first", RequestKey: "work"}
	lost := f.dial(t, func(m p.Message, _ <-chan struct{}) error {
		if m.ID == "lost" {
			return net.ErrClosed
		}
		return nil
	})
	lost.send(t, "lost", "turn/start", q)
	lost.eof(t)
	r := invoke[p.TurnResult](t, peer, "turn/start", q)
	if r.Turn.Thread != th.ID || r.Turn.State != p.TurnRunning || len(f.engine.List()) != 1 {
		t.Fatal(r)
	}
	if again := invoke[p.ThreadResult](t, peer, "thread/start", start); again.Thread != th {
		t.Fatal(again)
	}
	q.Text = "different"
	expectFault(t, peer, "turn/start", q, p.CodeBiv, p.ErrConflict)
	q.Text = "first"
	ins := p.TurnSteerParams{RequestKey: "steer", Text: "use this instead", Turn: r.Turn.ID}
	for range 2 {
		invoke[p.Empty](t, peer, "turn/steer", ins)
	}
	stop := p.TurnStopParams{Turn: r.Turn.ID, RequestKey: "stop"}
	ack := invoke[p.TurnResult](t, peer, "turn/stop", stop)
	waitTurn(t, f.engine, r.Turn.ID)
	key := core.QueueKey{SessionID: core.SessionID(th.ID), Workspace: f.workspace}
	if _, err := f.engine.ChangeQueue(t.Context(), core.QueueChange{QueueKey: key, RequestID: "resume", Action: "resume", AfterRunID: core.RunID(r.Turn.ID)}); err != nil {
		t.Fatal(err)
	}
	again := invoke[p.TurnResult](t, peer, "turn/stop", stop)
	queue, _, _, err := f.engine.Queue(key, 0)
	if err != nil || queue.Policy.Paused {
		t.Fatalf("retry paused the queue again: %+v, %v", queue.Policy, err)
	}
	if ack.Turn.State != p.TurnRunning || again.Turn.State != ack.Turn.State {
		t.Fatal("stop acknowledgement changed", ack, again)
	}
	replay := invoke[p.TurnResult](t, peer, "turn/start", q)
	if replay.Turn.ID != r.Turn.ID || replay.Turn.State != p.TurnRunning || len(replay.Turn.Items) != 0 {
		t.Fatal("did not replay admission", replay)
	}
	_, events, _, err := f.engine.Snapshot(core.RunID(r.Turn.ID), 0)
	if err != nil {
		t.Fatal(err)
	}
	var stops, steers int
	for _, e := range events {
		if e.Kind == "stop_requested" {
			stops++
		}
		if e.Kind == "instruction_queued" && e.Instruction.Text == ins.Text {
			steers++
		}
	}
	if stops != 1 || steers != 1 {
		t.Fatalf("%d stop receipts, %d steers", stops, steers)
	}
}

func TestTwoFirstTurnsAdmitOnlyOne(t *testing.T) {
	f := threadEngine(t, viewModel{complete: func(ctx context.Context, _ func(string) error) (provider.Turn, error) {
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}})
	a, b := f.dial(t, nil), f.dial(t, nil)
	th := invoke[p.ThreadResult](t, a, "thread/start", p.ThreadStartParams{RequestKey: "new", Workspace: f.workspace}).Thread
	for i, c := range []viewPeer{a, b} {
		k := []string{"a", "b"}[i]
		c.send(t, k, "turn/start", p.TurnStartParams{RequestKey: k, Thread: th.ID, Text: k})
	}
	var won, lost int
	for _, c := range []viewPeer{a, b} {
		m := c.recv(t)
		if m.Error == nil {
			won++
		} else if m.Error.Data != nil && m.Error.Data.Kind == p.ErrConflict {
			lost++
		} else {
			t.Fatal(m.Error)
		}
	}
	if won != 1 || lost != 1 || len(f.engine.List()) != 1 {
		t.Fatalf("won %d lost %d", won, lost)
	}
}

func TestForkCutPagingAndExport(t *testing.T) {
	f := threadEngine(t, viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}})
	c := f.dial(t, nil)
	th := invoke[p.ThreadResult](t, c, "thread/start", p.ThreadStartParams{RequestKey: "root", Workspace: f.workspace}).Thread
	start := func(id p.ThreadID, text string) core.Run {
		t.Helper()
		r := invoke[p.TurnResult](t, c, "turn/start", p.TurnStartParams{RequestKey: text, Text: text, Thread: id})
		return waitTurn(t, f.engine, r.Turn.ID)
	}
	first := start(th.ID, "one")
	fork := invoke[p.ThreadResult](t, c, "thread/fork", p.ThreadForkParams{RequestKey: "fork", Thread: th.ID, AfterTurn: p.TurnID(first.ID)}).Thread
	_, err := f.engine.ChangeSessionLabel(t.Context(), core.SessionLabelChange{RequestID: "label", Workspace: f.workspace, SessionID: first.SessionID, Label: "later"})
	if err != nil {
		t.Fatal(err)
	}
	second := start(th.ID, "two")
	req := p.ThreadReadParams{Thread: th.ID, Limit: 1}
	r := invoke[p.ThreadReadResult](t, c, "thread/read", req)
	if len(r.Turns) != 1 || r.Turns[0].ID != p.TurnID(second.ID) || r.Next == "" {
		t.Fatal(r)
	}
	req.Cursor = r.Next
	r = invoke[p.ThreadReadResult](t, c, "thread/read", req)
	if len(r.Turns) != 1 || r.Turns[0].ID != p.TurnID(first.ID) || r.Next != "" {
		t.Fatal(r)
	}
	list := p.ThreadListParams{Limit: 1}
	page := invoke[p.ThreadListResult](t, c, "thread/list", list)
	if len(page.Threads) != 1 || page.Threads[0] != fork || page.Next == "" {
		t.Fatal(page)
	}
	list.Cursor = page.Next
	page = invoke[p.ThreadListResult](t, c, "thread/list", list)
	if len(page.Threads) != 1 || page.Threads[0].ID != th.ID || page.Next != "" {
		t.Fatal(page)
	}
	branch := start(fork.ID, "branch")
	if branch.SessionID != core.SessionID(fork.ID) || branch.Request.Fork == nil || branch.Request.Fork.RunID != first.ID || branch.Request.Fork.Sequence != first.Sequence {
		t.Fatal(branch.Request.Fork)
	}
	r = invoke[p.ThreadReadResult](t, c, "thread/read", p.ThreadReadParams{Thread: fork.ID})
	if len(r.Turns) != 2 || r.Turns[1].ID != p.TurnID(first.ID) || r.Thread.Turns != 1 {
		t.Fatal(r)
	}
	ex := invoke[p.ThreadExportResult](t, c, "thread/export", p.ThreadExportParams{Thread: fork.ID})
	var data []byte
	for {
		part := invoke[p.BlobReadResult](t, c, "blob/read", p.BlobReadParams{Blob: ex.Blob, Offset: int64(len(data)), Length: 4096})
		data = append(data, part.Data...)
		if part.EOF {
			break
		}
	}
	var last core.Event
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		if err := json.Unmarshal(line, &last); err != nil {
			t.Fatal(err)
		}
		if last.RunID == second.ID || last.RunID == first.ID && last.Sequence > first.Sequence {
			t.Fatal("export passed the cut", last.Sequence)
		}
	}
	if last.RunID != branch.ID || last.Sequence != branch.Sequence {
		t.Fatalf("incomplete export: %s %d", last.RunID, last.Sequence)
	}
}

func TestThreadRouteOnTheConnection(t *testing.T) {
	f := threadEngine(t, viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "ok"}, nil
	}})
	peer := f.dial(t, nil)
	th := invoke[p.ThreadResult](t, peer, "thread/start", p.ThreadStartParams{Workspace: f.workspace, RequestKey: "new"}).Thread
	if got := invoke[p.ThreadRouteResult](t, peer, p.ThreadRouteMethod, p.ThreadRouteParams{Thread: th.ID}); got != (p.ThreadRouteResult{Plan: p.RoutePlanAuto}) {
		t.Fatalf("read = %+v", got)
	}
	q := p.ThreadRouteParams{Thread: th.ID, RequestKey: "choose", Plan: p.RoutePlanChatGPT}
	if got := invoke[p.ThreadRouteResult](t, peer, p.ThreadRouteMethod, q); got != (p.ThreadRouteResult{Plan: p.RoutePlanChatGPT, Result: p.RouteChanged}) {
		t.Fatalf("chatgpt = %+v", got)
	}
	q.Plan = p.RoutePlanAuto
	expectFault(t, peer, p.ThreadRouteMethod, q, p.CodeBiv, p.ErrConflict)
}
