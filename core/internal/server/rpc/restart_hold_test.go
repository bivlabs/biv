package rpc

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

type restartHoldRun struct {
	auth   screenFixture
	client string
	cfg    core.Config
	rounds atomic.Int32
}

func newRestartHoldRun(t *testing.T) *restartHoldRun {
	auth := newScreens(t)
	r := &restartHoldRun{auth: auth, client: attendanceClient(t, auth, "initiator", "submit", "read", "control").Token}
	call := func(id, name, args string) provider.ToolCall {
		return provider.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
	}
	r.cfg = core.Config{Directory: t.TempDir(), Credentials: attendanceCredentials(t), Backends: map[provider.Name]provider.Backend{
		provider.OpenAI: checklistBackend{respond: func(context.Context, provider.Input) (provider.Turn, error) {
			if r.rounds.Add(1) == 1 {
				return provider.Turn{ToolCalls: []provider.ToolCall{
					call("brief", "set_brief", `{"kind":"change","scale":"small_change","goal":"letters","for_whom":"reader","done_when":["AB"],"files_estimate":1}`),
					call("todo", "set_todo", `{"items":[{"id":"A","title":"one","status":"pending"},{"id":"B","title":"two","status":"pending"}]}`),
					call("order", "ask_user", `{"title":"Order","prompt":"Which order?","required":true,"options":[{"id":"ab","label":"A first"},{"id":"ba","label":"B first"}]}`),
				}}, nil
			}
			return provider.Turn{Text: "AB"}, nil
		}},
	}}
	return r
}

func (r *restartHoldRun) boot(t *testing.T) (screenFixture, *core.Engine) {
	f, e, _ := durableScreen(t, r.auth, r.cfg)
	if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	return f, e
}

func (r *restartHoldRun) hold(t *testing.T, f screenFixture, e *core.Engine) (p.TurnID, p.QuestionAnswerParams) {
	ws := existingBriefDir(t)
	c := initializedAttendancePeer(t, f, r.client)
	th := invoke[p.ThreadResult](t, c, "thread/start", p.ThreadStartParams{RequestKey: "thread", Workspace: ws, Attendance: p.Unattended}).Thread
	turn := invoke[p.TurnResult](t, c, "turn/start", p.TurnStartParams{Thread: th.ID, RequestKey: "start", Text: "letters", Loop: p.LoopRequest{Version: 1}}).Turn.ID
	run := waitTurn(t, e, turn)
	_, events, _, err := e.EventBatch(run.ID, 0)
	if err != nil || run.State != core.NeedsAnswer {
		t.Fatalf("state=%s error=%s err=%v", run.State, run.Error, err)
	}
	for _, ev := range events {
		if h := ev.Hold; h != nil && h.Decision.Outcome == "pending" {
			return turn, p.QuestionAnswerParams{ID: h.Hold.ID, Revision: h.Hold.Sequence, SHA256: h.Hold.SHA256, RequestKey: "answer", Answer: p.Answer{Choices: []string{"ab"}}}
		}
	}
	t.Fatal("no pending hold")
	return "", p.QuestionAnswerParams{}
}

func (r *restartHoldRun) answerAndContinue(t *testing.T, f screenFixture, turn p.TurnID, q p.QuestionAnswerParams) p.TurnReceipt {
	invoke[p.QuestionResult](t, initializedAttendancePeer(t, f, r.client), "question/answer", q)
	return invoke[p.TurnReceipt](t, receiptPeer(t, f, r.client), p.TurnReceiptMethod, p.TurnResumeParams{Turn: turn, Mode: p.ResumeContinue, RequestKey: "continue"})
}

func TestRestartEndsHeldRunAndOffersChecklist(t *testing.T) {
	r := newRestartHoldRun(t)
	var turn p.TurnID
	var q p.QuestionAnswerParams
	if !t.Run("hold", func(t *testing.T) {
		f, e := r.boot(t)
		turn, q = r.hold(t, f, e)
	}) {
		return
	}
	f, e := r.boot(t)
	saved := r.answerAndContinue(t, f, turn, q)
	if saved.Outcome != p.RunCancelled || saved.Reason != turnpolicy.Restarted || saved.Hold != nil ||
		!slices.Equal(saved.NextChoices, []string{string(turnpolicy.Continue)}) || r.rounds.Load() != 1 {
		t.Fatal(saved)
	}
	run, _, err := e.Status(core.RunID(turn))
	if err != nil || run.State != core.Cancelled || run.Failure == nil || run.Failure.Category != turnpolicy.Restarted {
		t.Fatal(run.State, run.Failure, err)
	}
	qs, err := e.Questions(core.RunID(turn))
	if err != nil || slices.ContainsFunc(qs, func(v core.QuestionView) bool { return v.State == "pending" }) {
		t.Fatal(qs, err)
	}
	c := initializedAttendancePeer(t, f, r.client)
	seen := invoke[p.TurnResumeResult](t, c, p.TurnResumeMethod, p.TurnResumeParams{Turn: turn, Mode: p.ResumeObserve})
	if seen.Hold != nil || seen.Receipt == nil || seen.Receipt.Outcome != p.RunCancelled || seen.Receipt.Reason != turnpolicy.Restarted {
		t.Fatal(seen, seen.Receipt)
	}
	again := invoke[p.TurnReceipt](t, receiptPeer(t, f, r.client), p.TurnReceiptMethod, p.TurnResumeParams{Turn: turn, Mode: p.ResumeContinue, RequestKey: "continue"})
	if again.Outcome != saved.Outcome || again.Reason != saved.Reason || !slices.Equal(again.NextChoices, saved.NextChoices) || r.rounds.Load() != 1 {
		t.Fatal(again)
	}
}

func TestHeldRunWithLiveWorkerContinues(t *testing.T) {
	r := newRestartHoldRun(t)
	f, e := r.boot(t)
	turn, q := r.hold(t, f, e)
	done := r.answerAndContinue(t, f, turn, q)
	if done.Outcome == p.RunCancelled || done.Reason == turnpolicy.Restarted || r.rounds.Load() < 2 {
		t.Fatal(done, r.rounds.Load())
	}
	if run, _, err := e.Status(core.RunID(turn)); err != nil || run.State == core.Cancelled || run.Failure != nil && run.Failure.Category == turnpolicy.Restarted {
		t.Fatal(run.State, err)
	}
}
