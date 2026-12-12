package rpc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/artifactcheck"
	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	p "github.com/bivlabs/biv/core/protocol"
)

func parityResearch(t *testing.T) {
	s := parityServer(t, core.Config{}, parityCalls(
		parityCall("set_brief", `{"kind":"change","scale":"small_change","goal":"record","for_whom":"team","done_when":["stored"],"files_estimate":3}`),
		parityCall("set_todo", `{"items":[{"id":"a","title":"first","status":"doing"},{"id":"b","title":"second","status":"pending"}]}`),
		parityCall("write_file", `{"path":"marker","content":"done"}`)))
	s.both(t, func(t *testing.T, v paritySide) {
		now := time.Now().UTC()
		reset := now.Add(time.Hour)
		if err := s.engine.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", BindingID: s.binding, Source: "query", ObservedAt: now,
			Windows: []quota.Window{{Name: "primary", UsedPercent: 96, Minutes: 300, ResetAt: &reset}}}); err != nil {
			t.Fatal(err)
		}
		c := v.cut(t, v.start(t, "research", "record"))
		var waiver, write uint64
		for _, e := range c.events {
			if e.ResearchWaiver == looprules.NearLimit {
				waiver = e.Sequence
			}
			if e.File != nil && e.Kind == "file_write_finished" && e.File.Outcome == "applied" {
				write = e.Sequence
			}
			if e.ResearchRead != nil && len(e.ResearchRead.URLs) != 0 {
				t.Fatal("unobserved source")
			}
		}
		if waiver == 0 || write <= waiver {
			t.Fatalf("waiver=%d write=%d reads=%d", waiver, write, c.Request.Loop.Reads)
		}
	})
}

const parityChoiceBrief = `{"kind":"change","scale":"small_change","goal_id":"g","goal":"record","for_whom":"team","done_when":["stored"],"finish_ids":["out"],"files_estimate":1,"open_choices":["style","scope"],"choice_details":[{"choice_id":"style","class":"taste","provenance":"unresolved","reason":"style","recommended_option_id":"blue","dependent_paths":["view"]},{"choice_id":"scope","class":"scope","provenance":"unresolved","reason":"scope","recommended_option_id":"small","dependent_paths":["result"]}]}`
const parityRequired = `{"choice_id":"scope","title":"Scope","prompt":"Scope?","required":true,"options":[{"id":"small","label":"Small (Recommended)"},{"id":"large","label":"Large"}]}`

func (v paritySide) event(t *testing.T, id p.TurnID, after uint64, match func(core.Event) bool) core.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		r, events, changed, err := v.engine.EventBatch(core.RunID(id), after)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			after = e.Sequence
			if match(e) {
				return e
			}
		}
		if after < r.Sequence {
			continue
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("missing event after %d, state=%s", after, r.State)
		}
	}
}

func parityQuestions(t *testing.T) {
	s := parityServer(t, core.Config{}, parityCalls(parityCall("set_brief", parityChoiceBrief),
		parityCall("ask_user", `{"choice_id":"style","title":"Style","prompt":"Style?","required":false,"options":[{"id":"blue","label":"Blue (Recommended)"},{"id":"red","label":"Red"}]}`),
		parityCall("ask_user", parityRequired)))
	s.both(t, func(t *testing.T, v paritySide) {
		id := v.start(t, "questions", "choose")
		first := v.event(t, id, 0, func(e core.Event) bool { return e.Question != nil || e.Assumption != nil })
		if v.mode == p.Attended {
			if first.Question == nil {
				t.Fatal("screen skipped optional question")
			}
			q := first.Question
			invoke[p.QuestionResult](t, v.peer, "question/answer", p.QuestionAnswerParams{ID: q.ID, Revision: first.Sequence, SHA256: q.SHA256, RequestKey: "style", Answer: p.Answer{Choices: []string{"red"}}})
		} else if a := first.Assumption; a == nil || a.ChoiceID != "style" || a.OptionID != "blue" {
			t.Fatal("wrong optional default")
		}
		req := v.event(t, id, first.Sequence, func(e core.Event) bool { return e.Question != nil })
		if !req.Question.Spec.Required {
			t.Fatal("required question lost")
		}
		answer := p.QuestionAnswerParams{ID: req.Question.ID, Revision: req.Sequence, SHA256: req.Question.SHA256, RequestKey: req.Question.ID, Answer: p.Answer{Text: "fixture scope"}}
		if v.mode == p.Unattended {
			out := v.receipt(t, id)
			if out.Outcome != p.RunNeedsAnswer || out.Hold == nil || out.Hold.ID != answer.ID || out.Hold.Revision != answer.Revision ||
				!slices.Equal(out.Assumptions, []p.ReceiptAssumption{{Choice: "style", Option: "blue"}}) {
				t.Fatal("wrong unresolved question", out.Hold)
			}
			bad := answer
			bad.Revision++
			expectFault(t, v.peer, "question/answer", bad, p.CodeBiv, p.ErrConflict)
			bad = answer
			bad.Answer = p.Answer{}
			expectFault(t, v.peer, "question/answer", bad, p.CodeInvalidParams, "")
		}
		got := invoke[p.QuestionResult](t, v.peer, "question/answer", answer)
		if got.Question.Answer == nil || got.Question.Answer.Text != answer.Answer.Text {
			t.Fatal("missing bound free text")
		}
	})
}

func parityInterview(t *testing.T) {
	s := parityServer(t, core.Config{}, parityCalls(parityCall("set_brief", parityChoiceBrief),
		parityCall("write_file", `{"path":"result","content":"blocked"}`), parityCall("ask_user", parityRequired)))
	s.both(t, func(t *testing.T, v paritySide) {
		id := v.start(t, "scope", "choose")
		e := v.event(t, id, 0, func(e core.Event) bool { return e.Question != nil })
		_, events, _, err := s.engine.Snapshot(core.RunID(id), 0)
		if err != nil {
			t.Fatal(err)
		}
		msg := (parityCut{events: events}).tool(t, "write_file")
		if _, err := os.Stat(filepath.Join(v.ws, "result")); !errors.Is(err, os.ErrNotExist) || !msg.IsError {
			t.Fatal("unresolved path was not blocked")
		}
		if v.mode == p.Unattended {
			out := v.receipt(t, id)
			if p.ReceiptExit(out.Outcome) != 2 || len(out.OpenQuestions) != 1 || out.OpenQuestions[0].ID != e.Question.ID {
				t.Fatal("wrong return for unresolved scope")
			}
		}
		invoke[p.TurnResult](t, v.peer, "turn/stop", p.TurnStopParams{Turn: id, RequestKey: "stop-" + string(v.mode)})
	})
}

func parityRepair(t *testing.T) {
	s := parityServer(t, core.Config{}, parityCalls(parityCall("set_brief", `{"kind":"change","scale":"small_change","goal_id":"g","goal":"record","for_whom":"team","done_when":["stored"],"finish_ids":["out"],"files_estimate":1,"checks":[{"id":"out","kind":"text","target":"value.txt","expected":"right"}]}`),
		parityCall("write_file", `{"path":"value.txt","content":"wrong"}`), provider.Turn{Text: "42"},
		parityCall("edit_file", `{"path":"value.txt","old":"wrong","new":"right"}`)))
	s.both(t, func(t *testing.T, v paritySide) {
		id := v.start(t, "check", "record")
		c := v.cut(t, id)
		var outcomes []string
		for _, ev := range c.events {
			if x := ev.CompletionVerdict; x != nil && len(x.Checks) != 0 {
				r := x.Checks[0]
				if len(x.Checks) != 1 || r.ID != "out" || r.LastWrite == 0 || r.Digest != artifactcheck.Digest([]byte(map[bool]string{true: "wrong", false: "right"}[x.Repair])) {
					t.Fatal("incorrect check provenance", r)
				}
				outcomes = append(outcomes, r.Outcome)
			}
		}
		if !slices.Equal(outcomes, []string{"fail", "pass"}) {
			t.Fatal("repair sequence", outcomes)
		}
		if v.mode == p.Unattended {
			receipt := v.receipt(t, id)
			if !slices.ContainsFunc(receipt.Checks, func(c p.ReceiptCheck) bool { return c.Status == p.CheckPassed }) {
				t.Fatalf("final artifact passed; receipt checks=%v", receipt.Checks)
			}
		} else {
			h := invoke[p.ThreadReadResult](t, v.peer, "thread/read", p.ThreadReadParams{Thread: v.thread})
			card := false
			for _, turn := range h.Turns {
				for _, item := range turn.Items {
					if d := item.Detail; item.Kind == p.ItemEvidence && d != nil && d.Evidence != nil {
						card = slices.ContainsFunc(d.Evidence.Lines, func(l p.EvidenceLine) bool { return l.Mark == "checked" })
					}
				}
			}
			if !card {
				t.Fatal("missing verified artifact on screen card")
			}
		}
	})
}

func parityApproval(t *testing.T) {
	for _, disposition := range []string{"denied", "expired"} {
		t.Run(disposition, func(t *testing.T) { parityApprovalEnd(t, disposition) })
	}
}

func parityApprovalEnd(t *testing.T, disposition string) {
	var delta atomic.Int64
	s := parityServer(t, core.Config{Clock: func() time.Time { return time.Now().Add(time.Duration(delta.Load())) }}, parityCalls(parityBrief(), parityCall("write_file", `{"path":".zshrc","content":"after"}`)))
	s.both(t, func(t *testing.T, v paritySide) {
		t.Setenv("HOME", v.ws)
		delta.Store(0)
		path := filepath.Join(v.ws, ".zshrc")
		if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
			t.Fatal(err)
		}
		id := v.start(t, "protected", "record")
		event := v.event(t, id, 0, func(e core.Event) bool { return e.Approval != nil })
		a := p.Approval{ID: event.Approval.ID, Revision: event.Sequence, SHA256: event.Approval.SHA256}
		deny := p.ApprovalDecideParams{ID: a.ID, Revision: a.Revision, SHA256: a.SHA256, RequestKey: a.ID, Decision: p.DecisionDeny}
		approve := deny
		approve.Decision = p.DecisionApprove
		expectFault(t, v.peer, "approval/decideProtected", approve, p.CodeBiv, "")
		verifyOriginal(t, path, "before")
		if v.mode == p.Unattended {
			out := v.receipt(t, id)
			if out.Outcome != p.RunNeedsOwner || out.Hold == nil || out.Hold.ID != a.ID {
				t.Fatal("missing owner hold")
			}
			if disposition == "denied" {
				v.manager = reviewManager(t, matrixRun{fixture: v.screenFixture, keys: v.keys, id: core.RunID(id)}, v.ws, a)
			}
		}
		if disposition == "expired" {
			delta.Add(int64(48 * time.Hour))
			states, err := s.engine.Approvals(core.RunID(id))
			if err != nil || len(states) != 1 || states[0].State != "expired" {
				t.Fatal("approval did not expire", err)
			}
		} else {
			invoke[p.ApprovalResult](t, v.manager, "approval/decideProtected", deny)
		}
		v.cut(t, id)
		verifyOriginal(t, path, "before")
		if v.mode == p.Unattended && v.receipt(t, id).Outcome != p.RunDenied {
			t.Fatal("denial did not settle")
		}
	})
}
