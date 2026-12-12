package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

type steerDeliveryModel struct {
	provider.Backend
	rounds  atomic.Int32
	started chan struct{}
	release chan struct{}
	seen    chan []provider.Message
}

func (b *steerDeliveryModel) Complete(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	if b.rounds.Add(1) == 1 {
		close(b.started)
		select {
		case <-b.release:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: "first"}, nil
	}
	b.seen <- slices.Clone(in.Messages)
	return provider.Turn{Text: "done"}, nil
}

func steerDeliveryEvents(t *testing.T, e *core.Engine, turn p.TurnID, kind, text string) []core.Event {
	t.Helper()
	_, events, _, err := e.Snapshot(core.RunID(turn), 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []core.Event
	for _, ev := range events {
		if ev.Kind == kind && ev.Instruction != nil && ev.Instruction.Text == text {
			out = append(out, ev)
		}
	}
	return out
}

func steerDeliveryOldFault(t *testing.T, f *p.Error, want p.SteerDelivery) {
	t.Helper()
	if f.Data == nil || f.Data.Delivery != want {
		t.Fatalf("delivery: %+v, want %s", f.Data, want)
	}
	data := *f.Data
	data.Delivery = ""
	old := *f
	old.Data = &data
	got, _ := json.Marshal(old)
	today, _ := json.Marshal(threadFault(core.ErrConflict))
	if string(got) != string(today) {
		t.Fatalf("refusal differs from today's conflict: %s vs %s", got, today)
	}
}

func steerDeliveryWait[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	select {
	case v := <-c:
		return v
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	panic("unreachable")
}

func TestSteerDeliveredOnceThenNotTakenAfterTheEnd(t *testing.T) {
	model := &steerDeliveryModel{started: make(chan struct{}), release: make(chan struct{}), seen: make(chan []provider.Message, 1)}
	f := threadEngine(t, model)
	peer := f.dial(t, nil)
	th := invoke[p.ThreadResult](t, peer, "thread/start", p.ThreadStartParams{Workspace: f.workspace, RequestKey: "thread"}).Thread
	turn := invoke[p.TurnResult](t, peer, "turn/start", p.TurnStartParams{Thread: th.ID, Text: "first", RequestKey: "work"}).Turn.ID
	steerDeliveryWait(t, model.started)

	const text = "use the blue one"
	steer := p.TurnSteerParams{RequestKey: "steer", Turn: turn, Text: text}
	for range 2 {
		peer.send(t, "req", "turn/steer", steer)
		if m := peer.recv(t); m.Error != nil || string(m.Result) != "{}" {
			t.Fatalf("steer answer changed shape: %+v %s", m, m.Result)
		}
	}
	if queued := steerDeliveryEvents(t, f.engine, turn, "instruction_queued", text); len(queued) != 1 {
		t.Fatalf("queued %d", len(queued))
	}

	close(model.release)
	var read int
	for _, m := range steerDeliveryWait(t, model.seen) {
		if m.Role == provider.User && m.Content == text {
			read++
		}
	}
	if r := waitTurn(t, f.engine, turn); r.State != core.Completed {
		t.Fatalf("state %s", r.State)
	}
	if applied := steerDeliveryEvents(t, f.engine, turn, "instruction_applied", text); read != 1 || len(applied) != 1 || model.rounds.Load() != 2 {
		t.Fatalf("read %d, applied %d, rounds %d", read, len(applied), model.rounds.Load())
	}

	late := p.TurnSteerParams{RequestKey: "late", Turn: turn, Text: "and one more"}
	steerDeliveryOldFault(t, expectFault(t, peer, "turn/steer", late, p.CodeBiv, p.ErrConflict), p.SteerNotTaken)
	if n := len(steerDeliveryEvents(t, f.engine, turn, "instruction_queued", late.Text)); n != 0 {
		t.Fatalf("ended work queued %d", n)
	}
}

func TestSteerNotNowWhileWorkWaitsOnAnAnswer(t *testing.T) {
	const brief = `{"kind":"change","scale":"small_change","goal_id":"g","goal":"fixture","for_whom":"team","done_when":["loaded"],"finish_ids":["load"],"files_estimate":1,"open_choices":["style","scope"],"choice_details":[{"choice_id":"style","class":"taste","provenance":"unresolved","reason":"style","recommended_option_id":"blue","dependent_paths":["view"]},{"choice_id":"scope","class":"scope","provenance":"unresolved","reason":"scope","recommended_option_id":"small","dependent_paths":["app"]}]}`
	const optional = `{"choice_id":"style","title":"Style","prompt":"Which style?","required":false,"options":[{"id":"red","label":"First"},{"id":"blue","label":"Second"}]}`
	const required = `{"choice_id":"scope","title":"Scope","prompt":"Which scope?","required":true,"options":[{"id":"small","label":"Small"},{"id":"large","label":"Large"}]}`
	auth := newScreens(t)
	client := attendanceClient(t, auth, "initiator", "submit", "read", "control")
	var rounds atomic.Int32
	cfg := core.Config{Directory: t.TempDir(), Credentials: attendanceCredentials(t), Backends: map[provider.Name]provider.Backend{
		provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
			if rounds.Add(1) != 1 {
				return provider.Turn{}, fmt.Errorf("unexpected model round")
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "brief", Name: "set_brief", Arguments: json.RawMessage(brief)},
				{ID: "style", Name: "ask_user", Arguments: json.RawMessage(optional)},
				{ID: "scope", Name: "ask_user", Arguments: json.RawMessage(required)},
			}}, nil
		}},
	}}
	f, e, _ := durableScreen(t, auth, cfg)
	if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	ws := existingBriefDir(t)
	c := initializedAttendancePeer(t, f, client.Token)
	th := invoke[p.ThreadResult](t, c, "thread/start", p.ThreadStartParams{RequestKey: "thread", Workspace: ws, Attendance: p.Unattended}).Thread
	turn := invoke[p.TurnResult](t, c, "turn/start", p.TurnStartParams{Thread: th.ID, RequestKey: "start", Text: "fixture", Loop: p.LoopRequest{Version: 1}}).Turn.ID
	run := waitTurn(t, e, turn)
	_, events, _, err := e.EventBatch(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var q p.QuestionAnswerParams
	for _, ev := range events {
		if ev.Hold != nil {
			h := ev.Hold.Hold
			q = p.QuestionAnswerParams{ID: h.ID, Revision: h.Sequence, SHA256: h.SHA256, RequestKey: "answer", Answer: p.Answer{Choices: []string{"large"}}}
		}
	}
	if run.State != core.NeedsAnswer || q.ID == "" {
		t.Fatalf("state %s, question %q", run.State, q.ID)
	}

	waiting := p.TurnSteerParams{RequestKey: "waiting", Turn: turn, Text: "while you wait"}
	steerDeliveryOldFault(t, expectFault(t, c, "turn/steer", waiting, p.CodeBiv, p.ErrConflict), p.SteerNotNow)

	invoke[p.QuestionResult](t, c, "question/answer", q)
	if r, _, err := e.Status(core.RunID(turn)); err != nil || r.State != core.AnswerReady {
		t.Fatalf("after the answer: %s %v", r.State, err)
	}
	answered := p.TurnSteerParams{RequestKey: "answered", Turn: turn, Text: "before you go on"}
	steerDeliveryOldFault(t, expectFault(t, c, "turn/steer", answered, p.CodeBiv, p.ErrConflict), p.SteerNotNow)

	for _, text := range []string{waiting.Text, answered.Text} {
		if n := len(steerDeliveryEvents(t, e, turn, "instruction_queued", text)); n != 0 {
			t.Fatalf("paused work queued %q %d times", text, n)
		}
	}
	if rounds.Load() != 1 {
		t.Fatalf("rounds %d", rounds.Load())
	}
}
