package rpc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestSocketSnapshotContainsOnlyUnansweredGates(t *testing.T) {
	modelStep := 0
	f := engineView(t, viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		modelStep++
		switch modelStep {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "choose", Name: "ask_user", Arguments: json.RawMessage(`{"title":"File format","prompt":"Which format should I use?","options":[],"multi_select":false,"required":true}`)}}}, nil
		case 2:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "file", Name: "write_file", Arguments: json.RawMessage(`{"path":"report.txt","content":"done"}`)}}}, nil
		default:
			return provider.Turn{Text: "Done"}, nil
		}
	}})
	watch := f.dial(t, nil)
	watch.attach(t, p.AttachParams{})
	req, err := core.ParseRequest(core.Request{RequestID: "gates", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture", Prompt: "prepare a report", Mode: "work", Workspace: f.workspace, MaxTokens: 100, MaxTurns: 3, Timeout: 15, AllowWrite: true, ApprovalPolicy: "ask"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.engine.Submit(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	next := func(method string) p.Message {
		t.Helper()
		for {
			m := watch.recv(t)
			if m.Method == method {
				return m
			}
			if m.Method == "turn/completed" {
				t.Fatalf("turn ended before %s", method)
			}
		}
	}
	snap := func() *p.Snapshot {
		t.Helper()
		screen := f.dial(t, nil)
		a := screen.attach(t, p.AttachParams{})
		if a.Snapshot == nil {
			t.Fatal("missing snapshot")
		}
		return a.Snapshot
	}
	var q p.QuestionChanged
	if err := json.Unmarshal(next("question/requested").Params, &q); err != nil {
		t.Fatal(err)
	}
	s := snap()
	if len(s.Threads) != 1 || s.Threads[0].LastState != p.TurnWaiting {
		t.Fatalf("thread not waiting for question: %+v", s.Threads)
	}
	if len(s.Questions) != 1 || s.Questions[0].SHA256 != q.Question.SHA256 || s.Questions[0].Revision != q.Question.Revision || len(s.Approvals) != 0 || len(s.Running) != 1 || s.Running[0].State != p.TurnWaiting {
		t.Fatalf("pending question not indexed: %+v", s)
	}
	_, err = f.engine.AnswerQuestion(t.Context(), run.ID, core.QuestionAnswer{RequestID: "choose-text", QuestionID: q.Question.ID, RequestedSequence: q.Question.Revision, SHA256: q.Question.SHA256, Text: "plain text"})
	if err != nil {
		t.Fatal(err)
	}
	next("question/answered")
	var a p.ApprovalChanged
	if err := json.Unmarshal(next("approval/requested").Params, &a); err != nil {
		t.Fatal(err)
	}
	s = snap()
	if len(s.Questions) != 0 || len(s.Approvals) != 1 || s.Approvals[0].ID != a.Approval.ID || s.Approvals[0].Decision != nil || s.Approvals[0].SHA256 != a.Approval.SHA256 || s.Running[0].State != p.TurnWaiting {
		t.Fatalf("pending approval not indexed: %+v", s)
	}
	_, err = f.engine.DecideApproval(t.Context(), run.ID, core.ApprovalDecision{RequestID: "deny-file", ApprovalID: a.Approval.ID, RequestedSequence: a.Approval.Revision, SHA256: a.Approval.SHA256, Decision: "deny"})
	if err != nil {
		t.Fatal(err)
	}
	next("approval/resolved")
	var update p.ThreadUpdated
	if err := json.Unmarshal(next("thread/updated").Params, &update); err != nil {
		t.Fatal(err)
	}
	if update.Thread.ID != p.ThreadID(run.SessionID) || update.Thread.LastState != p.TurnCompleted {
		t.Fatalf("terminal thread update: %+v", update)
	}
	next("turn/completed")
	s = snap()
	if len(s.Running) != 0 || len(s.Questions) != 0 || len(s.Approvals) != 0 || len(s.Threads) != 1 || s.Threads[0] != update.Thread || s.Threads[0].Turns != 1 {
		t.Fatalf("finished turn or gate retained: %+v", s)
	}
}
