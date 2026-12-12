package rpc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestDeclaredForkHasFreshAuthority(t *testing.T) {
	ws := matrixDir(t)
	t.Setenv("HOME", ws)
	if err := os.WriteFile(filepath.Join(ws, ".zshrc"), []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	m := matrixStart(t, ws, p.Attended, core.Config{}, provider.ToolCall{ID: "write", Name: "write_file", Arguments: []byte(`{"path":".zshrc","content":"after"}`)})
	var approved bool
	m.finish(t, func(a p.Approval) { m.decide(t, a, p.DecisionApprove); approved = true })
	src, _, err := m.engine.Status(m.id)
	if err != nil || !approved {
		t.Fatal(src.ID, approved, err)
	}
	th := p.ThreadID(src.SessionID)
	typed := invoke[p.TurnResult](t, m.task, "turn/start", p.TurnStartParams{Thread: th, RequestKey: "typed", Text: "note", InputSource: p.InputTyped})
	if r := waitTurn(t, m.engine, typed.Turn.ID); r.Request.OwnerInput == nil || r.State != core.Completed {
		t.Fatal(r.ID, r.State)
	}
	fresh := initializedAttendancePeer(t, m.fixture, m.keys.Task.Token)
	q := p.ThreadForkParams{Thread: th, AfterTurn: typed.Turn.ID, RequestKey: "fork"}
	expectFault(t, fresh, "thread/fork", q, p.CodeBiv, p.ErrRefused)
	q.Attendance = p.Unattended
	branch := invoke[p.ThreadResult](t, fresh, "thread/fork", q).Thread
	if branch.ID == th || branch.Workspace != ws {
		t.Fatal(branch)
	}
	start := p.TurnStartParams{Thread: branch.ID, Attendance: p.Unattended, InputSource: p.InputTyped, RequestKey: "branch", Text: "summary"}
	expectFault(t, m.task, "turn/start", start, p.CodeBiv, p.ErrRefused)
	id := invoke[p.TurnResult](t, fresh, "turn/start", start).Turn.ID
	r := waitTurn(t, m.engine, id)
	if r.State != core.Completed || r.Attendance != p.Unattended || !r.Request.Unattended || r.Request.OwnerInput != nil || r.Request.Fork == nil || r.Request.Fork.RunID != core.RunID(typed.Turn.ID) {
		t.Fatal(r.ID, r.State, r.Attendance, r.Error)
	}
	_, events, _, err := m.engine.Snapshot(r.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Owner != nil || ev.Answer != nil || ev.Approval != nil || ev.ApprovalDecision != nil || ev.Hold != nil {
			t.Fatal(ev.Sequence, ev.Kind)
		}
	}
	m.watch.Close()
	for depth := 1; depth < 16; depth++ {
		q.Thread, q.AfterTurn, q.RequestKey = branch.ID, id, string(branch.ID)
		branch = invoke[p.ThreadResult](t, fresh, "thread/fork", q).Thread
		start.Thread, start.RequestKey = branch.ID, string(branch.ID)
		id = invoke[p.TurnResult](t, fresh, "turn/start", start).Turn.ID
		if r := waitTurn(t, m.engine, id); r.State != core.Completed {
			t.Fatal(depth, r.State)
		}
	}
	q.Thread, q.AfterTurn, q.RequestKey = branch.ID, id, string(branch.ID)
	expectFault(t, fresh, "thread/fork", q, p.CodeInvalidParams, "")
	list := invoke[p.ThreadListResult](t, fresh, "thread/list", p.ThreadListParams{Workspace: ws})
	if len(list.Threads) != 17 {
		t.Fatal(len(list.Threads))
	}
}
