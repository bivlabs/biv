package rpc

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestQuestionBindingAnswerAndSkip(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer p.Answer
	}{{"choices-and-note", p.Answer{Choices: []string{"blue", "red"}, Text: "both"}}, {"free-text", p.Answer{Text: "use green"}}, {"skip", p.Answer{}}} {
		t.Run(tc.name, func(t *testing.T) {
			asked := false
			f := threadEngine(t, viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
				if asked {
					return provider.Turn{Text: "done"}, nil
				}
				asked = true
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "palette", Name: "ask_user", Arguments: json.RawMessage(`{"title":"Palette","prompt":"Which colors?","required":false,"multi_select":true,"options":[{"id":"blue","label":"Blue"},{"id":"red","label":"Red"}]}`)}}}, nil
			}})
			watch, c := f.dial(t, nil), f.dial(t, nil)
			watch.attach(t, p.AttachParams{})
			r := f.submit(t, "ask", "choose colors")
			var askedOn p.QuestionChanged
			for askedOn.Question.ID == "" {
				m := watch.recv(t)
				if m.Method == "question/requested" {
					if err := json.Unmarshal(m.Params, &askedOn); err != nil {
						t.Fatal(err)
					}
				} else if m.Method == "turn/completed" {
					t.Fatal(m)
				}
			}
			target := askedOn.Question
			q := p.QuestionAnswerParams{ID: target.ID, Revision: target.Revision, RequestKey: "answer", Answer: tc.answer}
			expectFault(t, c, "question/answer", q, p.CodeInvalidParams, "")
			q.SHA256 = strings.Repeat("0", 64)
			expectFault(t, c, "question/answer", q, p.CodeInvalidParams, "")
			q.SHA256 = target.SHA256
			q.Revision++
			expectFault(t, c, "question/answer", q, p.CodeBiv, p.ErrConflict)
			q.Revision = target.Revision
			result := invoke[p.QuestionResult](t, c, "question/answer", q)
			if !reflect.DeepEqual(result.Question.Answer, &tc.answer) {
				t.Fatal(result)
			}
			waitTurn(t, f.engine, p.TurnID(r.ID))
			retry := invoke[p.QuestionResult](t, c, "question/answer", q)
			if !reflect.DeepEqual(result, retry) {
				t.Fatal(retry)
			}
			q.Answer.Text += "changed"
			expectFault(t, c, "question/answer", q, p.CodeBiv, p.ErrConflict)
			q.RequestKey = "another"
			fault := expectFault(t, c, "question/answer", q, p.CodeBiv, p.ErrAlreadyDecided)
			if !reflect.DeepEqual(fault.Data.Question, &result.Question) {
				t.Fatal(fault)
			}
			list, err := f.engine.Questions(r.ID)
			if err != nil || len(list) != 1 || list[0].Answered == nil || list[0].Answered.Answer.Skipped != (tc.name == "skip") {
				t.Fatal("incorrect committed answer", list, err)
			}
		})
	}
}

func TestApprovalOutlivesLastSocketAndRejectsBadBinding(t *testing.T) {
	first := true
	f := threadEngine(t, viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		if first {
			first = false
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "note", Name: "write_file", Arguments: json.RawMessage(`{"path":"example","content":"note"}`)}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	c := f.dial(t, nil)
	c.attach(t, p.AttachParams{})
	req, err := core.ParseRequest(core.Request{RequestID: "approval", Workspace: f.workspace, Mode: "work", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture", Prompt: "make a note", AllowWrite: true, ApprovalPolicy: "ask", MaxTurns: 2, MaxTokens: 100, Timeout: 20})
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.engine.Submit(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	var seen p.ApprovalChanged
	for seen.Approval.ID == "" {
		m := c.recv(t)
		if m.Method == "approval/requested" {
			if err = json.Unmarshal(m.Params, &seen); err != nil {
				t.Fatal(err)
			}
		} else if m.Method == "turn/completed" {
			t.Fatal("missing approval")
		}
	}
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	<-c.done
	list, err := f.engine.Approvals(r.ID)
	if err != nil || len(list) != 1 || list[0].State != "pending" {
		t.Fatal(list, err)
	}
	screen := f.dial(t, nil)
	cut := screen.attach(t, p.AttachParams{})
	if len(cut.Snapshot.Approvals) != 1 || cut.Snapshot.Approvals[0].ID != seen.Approval.ID {
		t.Fatal(cut)
	}
	answer := f.dial(t, nil)
	q := p.ApprovalDecideParams{RequestKey: "answer", Decision: p.DecisionDeny, ID: seen.Approval.ID, Revision: seen.Approval.Revision, SHA256: strings.Repeat("0", 64)}
	expectFault(t, answer, "approval/decide", q, p.CodeBiv, p.ErrConflict)
	q.SHA256 = seen.Approval.SHA256
	q.Revision++
	expectFault(t, answer, "approval/decide", q, p.CodeBiv, p.ErrConflict)
	q.Revision--
	win := invoke[p.ApprovalResult](t, answer, "approval/decide", q)
	if win.Approval.Decision == nil || *win.Approval.Decision != p.DecisionDeny {
		t.Fatal(win)
	}
	waitTurn(t, f.engine, p.TurnID(r.ID))
}
