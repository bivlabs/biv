package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRequiredHoldAndSafeOptionalAssumption(t *testing.T) {
	const brief = `{"kind":"change","scale":"small_change","goal_id":"g","goal":"fixture","for_whom":"team","done_when":["loaded"],"finish_ids":["load"],"files_estimate":1,"open_choices":["style","scope"],"choice_details":[{"choice_id":"style","class":"taste","provenance":"unresolved","reason":"style","recommended_option_id":"blue","dependent_paths":["view"]},{"choice_id":"scope","class":"scope","provenance":"unresolved","reason":"scope","recommended_option_id":"small","dependent_paths":["app"]}]}`
	const optional = `{"choice_id":"style","title":"Style","prompt":"Which style?","required":false,"options":[{"id":"red","label":"First (추천)"},{"id":"blue","label":"Second"}]}`
	const required = `{"choice_id":"scope","title":"Scope","prompt":"Which scope?","required":true,"options":[{"id":"small","label":"Small"},{"id":"large","label":"Large"}]}`
	auth := newScreens(t)
	client := attendanceClient(t, auth, "initiator", "submit", "read", "control")
	other := attendanceClient(t, auth, "other", "submit", "read", "control")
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
	var turn p.TurnID
	var q p.QuestionAnswerParams
	if !t.Run("commit", func(t *testing.T) {
		f, e, _ := durableScreen(t, auth, cfg)
		if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
			t.Fatal(err)
		}
		ws := existingBriefDir(t)
		c := initializedAttendancePeer(t, f, client.Token)
		th := invoke[p.ThreadResult](t, c, "thread/start", p.ThreadStartParams{RequestKey: "thread", Workspace: ws, Attendance: p.Unattended}).Thread
		turn = invoke[p.TurnResult](t, c, "turn/start", p.TurnStartParams{Thread: th.ID, RequestKey: "start", Text: "fixture", Loop: p.LoopRequest{Version: 1}}).Turn.ID
		run := waitTurn(t, e, turn)
		_, events, _, err := e.EventBatch(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		var assumptions []decisions.Assumption
		for _, ev := range events {
			if ev.Owner != nil || ev.Approval != nil || ev.ApprovalDecision != nil || ev.Answer != nil {
				t.Fatalf("unexpected attribution/decision at %d (%s)", ev.Sequence, ev.Kind)
			}
			if ev.Assumption != nil {
				assumptions = append(assumptions, *ev.Assumption)
			}
			if ev.Hold != nil {
				h := ev.Hold.Hold
				if ev.Question == nil || h.ID != ev.Question.ID || h.Sequence != ev.Sequence || h.Thread != string(th.ID) || h.Root != run.ID || h.CallID != "scope" || h.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(required))) || h.Cursor+1 != h.Sequence || h.Kind != decisions.RequiredQuestion || !h.Deadline.Equal(*run.DeadlineAt) || ev.Hold.Decision.Outcome != decisions.HoldPending {
					t.Fatalf("invalid checkpoint %+v", h)
				}
				q = p.QuestionAnswerParams{ID: h.ID, Revision: h.Sequence, SHA256: h.SHA256, RequestKey: "answer", Answer: p.Answer{Choices: []string{"large"}}}
			}
		}
		if !slices.Equal(assumptions, []decisions.Assumption{{ChoiceID: "style", OptionID: "blue"}}) {
			t.Errorf("assumptions: %+v", assumptions)
		}
		if run.State != core.NeedsAnswer || q.ID == "" {
			t.Fatalf("state=%s question=%q error=%s", run.State, q.ID, run.Error)
		}
	}) {
		return
	}
	t.Run("reopen", func(t *testing.T) {
		f, e, _ := durableScreen(t, auth, cfg)
		qs, err := e.Questions(core.RunID(turn))
		if err != nil || len(qs) != 1 || qs[0].State != "pending" {
			t.Fatalf("reopened questions=%+v err=%v", qs, err)
		}
		c := initializedAttendancePeer(t, f, client.Token)
		stranger := initializedAttendancePeer(t, f, other.Token)
		seen := invoke[p.TurnResumeResult](t, stranger, p.TurnResumeMethod, p.TurnResumeParams{Turn: turn, Mode: p.ResumeObserve})
		if seen.Turn != turn || seen.Hold == nil || seen.Hold.ID != q.ID || seen.Cut != q.Revision || seen.Hold.Disposition != "pending" {
			t.Fatalf("recovered hold: %+v", seen)
		}
		expectFault(t, stranger, "question/answer", q, p.CodeBiv, p.ErrConflict)
		bad := q
		bad.SHA256 = strings.Repeat("0", 64)
		expectFault(t, c, "question/answer", bad, p.CodeBiv, p.ErrConflict)
		bad = q
		bad.Revision++
		expectFault(t, c, "question/answer", bad, p.CodeBiv, p.ErrConflict)
		bad = q
		bad.Answer = p.Answer{}
		expectFault(t, c, "question/answer", bad, p.CodeInvalidParams, "")
		first := invoke[p.QuestionResult](t, c, "question/answer", q)
		cut, _, err := e.Status(core.RunID(turn))
		if err != nil {
			t.Fatal(err)
		}
		second := invoke[p.QuestionResult](t, c, "question/answer", q)
		if !reflect.DeepEqual(first, second) || !reflect.DeepEqual(first.Question.Answer, &q.Answer) {
			t.Fatal(first, second)
		}
		run, events, _, err := e.EventBatch(core.RunID(turn), 0)
		if err != nil {
			t.Fatal(err)
		}
		var answers, intents, results int
		for _, ev := range events {
			if ev.Approval != nil || ev.ApprovalDecision != nil || ev.Owner != nil {
				t.Fatal(ev.Kind)
			}
			if ev.Answer != nil {
				answers++
			}
			if ev.Kind == "question_continuing" && ev.Hold.Intent.DecisionKey != "" {
				intents++
			}
			if ev.Message != nil && ev.Message.ToolCallID == "scope" {
				var a core.QuestionAnswer
				if ev.Message.IsError || ev.Hold == nil || ev.Hold.Result.ID == "" || json.Unmarshal([]byte(ev.Message.Content), &a) != nil || a.QuestionID != q.ID || !slices.Equal(a.Choices, q.Answer.Choices) {
					t.Fatal(ev.Kind, ev.Sequence)
				}
				results++
			}
		}
		if cut.Sequence != run.Sequence || answers != 1 || intents != 1 || results != 1 || run.State != core.AnswerReady || rounds.Load() != 1 {
			t.Fatalf("sequence=%d->%d answers=%d intents=%d results=%d state=%s rounds=%d", cut.Sequence, run.Sequence, answers, intents, results, run.State, rounds.Load())
		}
		peer := receiptPeer(t, f, client.Token)
		saved := invoke[p.TurnReceipt](t, peer, p.TurnReceiptMethod, p.TurnResumeParams{Turn: turn, Mode: p.ResumeContinue, RequestKey: "continue"})
		if saved.Outcome != p.RunCancelled || saved.Reason != turnpolicy.Restarted ||
			!slices.Equal(saved.NextChoices, []string{string(turnpolicy.StartNew)}) || saved.Thread != seen.Thread || saved.Hold != nil || rounds.Load() != 1 {
			t.Fatal(saved)
		}
		if ended, _, err := e.Status(core.RunID(turn)); err != nil || ended.State != core.Cancelled {
			t.Fatal(ended.State, err)
		}
	})
}
