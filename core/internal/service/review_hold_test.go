package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/service"
	caller "github.com/bivlabs/biv/core/internal/service/access"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	"github.com/bivlabs/biv/core/internal/tools"
	p "github.com/bivlabs/biv/core/protocol"
)

func holdCall(id, name, args string) provider.ToolCall {
	return provider.ToolCall{ID: id, Name: name, Arguments: []byte(args)}
}

var (
	holdBrief   = holdCall("brief", "set_brief", `{"kind":"change","scale":"small_change","goal":"replace note","for_whom":"requester","done_when":["saved"],"files_estimate":1}`)
	holdReplace = holdCall("replace", "write_file", `{"path":"note","content":"new"}`)
	holdSpawn   = holdCall("spawn", "task_spawn", `{"request_id":"child","prompt":"helper","allow_write":true,"allow_exec":true,"max_turns":2}`)
)

type holdModel struct {
	subscriptionBackend
	root, child             []provider.ToolCall
	rootRounds, childRounds atomic.Int32
}

func (m *holdModel) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	calls, rounds := m.root, &m.rootRounds
	if !slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == "set_brief" }) {
		calls, rounds = m.child, &m.childRounds
	}
	if rounds.Add(1) != 1 {
		return provider.Turn{Text: "Stopped."}, nil
	}
	return provider.Turn{ToolCalls: calls}, nil
}

type holdFixture struct {
	ctx  context.Context
	who  control.Principal
	s    *service.Threads
	ws   string
	path string
}

func newHoldFixture(t *testing.T, model *holdModel, paired bool) holdFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	store, op := legacyPrincipal(t)
	var who control.Principal
	if paired {
		keys, err := store.SetupClient(op, "fixture")
		storagecheck.OK(t, err)
		who, err = store.Authenticate(keys.Task.Token)
		storagecheck.OK(t, err)
		ctx = service.WithAttendanceConnection(ctx, who)
		pair, id, err := who.BeginPairing(ctx, ws, control.EffectSubject{})
		storagecheck.OK(t, err)
		_, _, err = store.AuthenticateDecision(ctx, p.PairingResponse(id, ws, keys.Management.Token))
		storagecheck.OK(t, err)
		service.EnablePairing(ctx, pair)
	} else {
		client, err := store.Register(op, control.Registration{RequestID: "caller", ClientName: "caller",
			Workspaces: []string{"/"}, Grants: []string{"submit", "read", "write", "exec"}, ExpiresAt: time.Now().Add(time.Hour)})
		storagecheck.OK(t, err)
		who, err = store.Authenticate(client.Token)
		storagecheck.OK(t, err)
		ctx = service.WithAttendanceConnection(ctx, who)
	}
	path := filepath.Join(ws, "note")
	storagecheck.OK(t, os.WriteFile(path, []byte("person"), 0600))
	backends := map[provider.Name]provider.Backend{provider.OpenAI: model}
	m := access.New(&subscriptionVault{result: credentials.ProbeResult{State: credentials.ProbeUsable}}, backends)
	t.Cleanup(func() { storagecheck.OK(t, m.Close()) })
	pin, err := m.Status(ctx, provider.OpenAI, provider.OAuth)
	storagecheck.OK(t, err)
	e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: m, Backends: backends,
		ModelConcurrency: core.ModelConcurrency{Total: 3, PerAuthRoute: 3, PerWorkspace: 3}})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	_, err = e.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"})
	storagecheck.OK(t, err)
	for _, binding := range []string{"", pin.BindingID} {
		storagecheck.OK(t, e.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", BindingID: binding, Source: "query",
			ObservedAt: time.Now().UTC(), Windows: []quota.Window{{Name: "weekly", UsedPercent: 25}}}))
	}
	return holdFixture{ctx: ctx, who: who, s: service.NewThreads(e, present.English), ws: ws, path: path}
}

func (f holdFixture) declaredRoot(t *testing.T, attendance p.Attendance) core.RunID {
	t.Helper()
	th, err := f.s.Start(f.ctx, f.who, p.ThreadStartParams{Workspace: f.ws, RequestKey: "reserve", Attendance: attendance})
	storagecheck.OK(t, err)
	turn, err := f.s.StartTurn(f.ctx, f.who, p.TurnStartParams{Thread: th.Thread.ID, RequestKey: "turn", Text: "replace note"})
	storagecheck.OK(t, err)
	return core.RunID(turn.Turn.ID)
}

func (f holdFixture) undeclaredRoot(t *testing.T, unattended bool, policy string) core.RunID {
	t.Helper()
	r, err := f.s.Engine.Submit(f.ctx, core.Request{RequestID: "undeclared", ClientID: caller.Caller(f.who), Workspace: f.ws,
		Mode: "work", Prompt: "replace note", Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture", MaxTurns: 6,
		Loop: core.LoopRequest{Version: 1}, AllowWrite: true, AllowExec: true, ApprovalPolicy: policy, Unattended: unattended})
	storagecheck.OK(t, err)
	return r.ID
}

func (f holdFixture) await(t *testing.T, id core.RunID, match func(core.Event) bool) core.Run {
	t.Helper()
	for {
		r, events, changed, err := f.s.Engine.Snapshot(id, 0)
		storagecheck.OK(t, err)
		if slices.ContainsFunc(events, match) || r.State != core.Running {
			return r
		}
		select {
		case <-changed:
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		}
	}
}

func (f holdFixture) delegate(t *testing.T, root core.RunID) core.RunID {
	t.Helper()
	f.await(t, root, func(ev core.Event) bool { return ev.Message != nil && ev.Message.ToolCallID == "spawn" })
	tree, err := f.s.Engine.Tasks(root)
	storagecheck.OK(t, err)
	var child core.RunID
	for _, task := range tree.Tasks {
		if task.ID != root {
			child = task.ID
		}
	}
	if child == "" {
		t.Fatalf("no child admitted: %+v", tree)
	}
	if r := f.await(t, child, func(ev core.Event) bool { return ev.Approval != nil }); r.State == core.Running {
		storagecheck.OK(t, f.s.Engine.Cancel(root))
		storagecheck.OK(t, f.s.Engine.Cancel(child))
		f.await(t, child, func(core.Event) bool { return false })
	}
	f.await(t, root, func(core.Event) bool { return false })
	return child
}

type heldView struct {
	approvals, holds, applied int
	handling                  []string
	refused, class            string
	approval                  *core.ApprovalRequest
}

func viewHeld(t *testing.T, e *core.Engine, id core.RunID) heldView {
	t.Helper()
	_, events, _, err := e.Snapshot(id, 0)
	storagecheck.OK(t, err)
	var v heldView
	for _, ev := range events {
		if ev.Approval != nil {
			v.approvals++
			v.approval = ev.Approval
		}
		if ev.Hold != nil {
			v.holds++
		}
		if ev.File != nil && ev.File.Outcome == "applied" {
			v.applied++
		}
		if a := ev.Action; a != nil && a.ToolCallID == "replace" {
			v.handling = append(v.handling, a.Handling)
		}
		if msg := ev.Message; msg != nil && msg.ToolCallID == "replace" && msg.IsError {
			var receipt struct{ Refused, Class string }
			if json.Unmarshal([]byte(msg.Content), &receipt) == nil {
				v.refused, v.class = receipt.Refused, receipt.Class
			}
		}
	}
	return v
}

func (f holdFixture) file(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.ws, name))
	storagecheck.OK(t, err)
	return string(data)
}

func (f holdFixture) leftNothing(t *testing.T, root, child core.RunID, name string) {
	t.Helper()
	r, _, err := f.s.Engine.Status(root)
	storagecheck.OK(t, err)
	settled, err := service.FinalReceipt(f.ctx, f.s.Engine, root)
	storagecheck.OK(t, err)
	if settled == nil || slices.Contains(settled.Receipt.Changes, name) {
		t.Fatalf("final receipt: %+v", settled)
	}
	q := p.TurnResumeParams{Turn: p.TurnID(root), Mode: p.ResumeObserve}
	resumed, err := f.s.Resume(f.ctx, f.who, q)
	if r.Attendance == p.Unattended {
		if err != nil || resumed.Hold != nil || resumed.Receipt == nil {
			t.Fatalf("root resume: %+v %v", resumed, err)
		}
	} else if !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("root resume: %v", err)
	}
	receipt, err := service.ReceiptReader{Threads: f.s}.Read(f.ctx, f.who, q)
	if r.Attendance != "" {
		if err != nil || receipt.Hold != nil || slices.Contains(receipt.Changes, name) {
			t.Fatalf("root receipt: %+v %v", receipt, err)
		}
	} else if !errors.Is(err, control.ErrForbidden) {
		t.Fatalf("root receipt: %v", err)
	}
	q.Turn = p.TurnID(child)
	if _, err := f.s.Resume(f.ctx, f.who, q); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("child resume: %v", err)
	}
	if _, err := (service.ReceiptReader{Threads: f.s}).Read(f.ctx, f.who, q); !errors.Is(err, control.ErrForbidden) {
		t.Fatalf("child receipt: %v", err)
	}
}

func TestReviewHoldOnlyAtDeclaredUnattendedRoot(t *testing.T) {
	t.Run("declared unattended root", func(t *testing.T) {
		f := newHoldFixture(t, &holdModel{root: []provider.ToolCall{holdBrief, holdReplace}}, false)
		id := f.declaredRoot(t, p.Unattended)
		q := p.TurnResumeParams{Turn: p.TurnID(id), Mode: p.ResumeObserve}
		receipt, err := service.ReceiptReader{Threads: f.s}.Read(f.ctx, f.who, q)
		storagecheck.OK(t, err)
		h := receipt.Hold
		if receipt.Outcome != p.RunNeedsOwner || h == nil || !core.IsProtectedApproval(h.ID) || h.Kind != string(decisions.ApprovalHold) ||
			h.Disposition != string(decisions.HoldPending) || receipt.Cut != h.Revision {
			t.Fatalf("receipt: %+v", receipt)
		}
		resumed, err := f.s.Resume(f.ctx, f.who, q)
		storagecheck.OK(t, err)
		if !reflect.DeepEqual(resumed.Hold, h) || resumed.Receipt != nil || resumed.Cut != h.Revision || resumed.State != string(core.Running) {
			t.Fatalf("resume: %+v", resumed)
		}
		list, err := f.s.Engine.Approvals(id)
		storagecheck.OK(t, err)
		v := viewHeld(t, f.s.Engine, id)
		if len(list) != 1 || list[0].ID != h.ID || list[0].State != "pending" || v.approvals != 1 || v.approval.ID != h.ID ||
			v.approval.ToolCall.ID != "replace" || v.approval.Danger == nil || v.approval.Danger.Class != tools.ReplaceFileClass ||
			!slices.Equal(v.handling, []string{"ask"}) || v.refused != "" || v.applied != 0 || f.file(t, "note") != "person" {
			t.Fatalf("approvals=%+v view=%+v file=%q", list, v, f.file(t, "note"))
		}
		storagecheck.OK(t, f.s.Engine.Cancel(id))
		awaitStateFixture(t, f.ctx, f.s.Engine, id, "stopped")
		if f.file(t, "note") != "person" {
			t.Fatal("file changed after stop")
		}
	})
	t.Run("undeclared unattended root", func(t *testing.T) {
		f := newHoldFixture(t, &holdModel{root: []provider.ToolCall{holdBrief, holdReplace}}, false)
		id := f.undeclaredRoot(t, true, "guarded")
		awaitStateFixture(t, f.ctx, f.s.Engine, id, "approval")
		r, _, err := f.s.Engine.Status(id)
		storagecheck.OK(t, err)
		list, err := f.s.Engine.Approvals(id)
		storagecheck.OK(t, err)
		v := viewHeld(t, f.s.Engine, id)
		if r.State != core.Completed || r.Attendance != "" || !r.Request.Unattended || len(list) != 0 || v.approvals != 0 || v.holds != 0 ||
			!slices.Equal(v.handling, []string{"refuse"}) || v.refused != "needs_owner" || v.class != tools.ReplaceFileClass ||
			v.applied != 0 || f.file(t, "note") != "person" {
			t.Fatalf("state=%s attendance=%q approvals=%+v view=%+v file=%q", r.State, r.Attendance, list, v, f.file(t, "note"))
		}
		q := p.TurnResumeParams{Turn: p.TurnID(id), Mode: p.ResumeObserve}
		if _, err := f.s.Resume(f.ctx, f.who, q); !errors.Is(err, core.ErrNotFound) {
			t.Fatalf("resume: %v", err)
		}
		if _, err := (service.ReceiptReader{Threads: f.s}).Read(f.ctx, f.who, q); !errors.Is(err, control.ErrForbidden) {
			t.Fatalf("receipt: %v", err)
		}
		settled, err := service.FinalReceipt(f.ctx, f.s.Engine, id)
		storagecheck.OK(t, err)
		if settled == nil || settled.Receipt.Outcome != p.RunDone || slices.Contains(settled.Receipt.Changes, "note") {
			t.Fatalf("final receipt: %+v", settled)
		}
	})
}

func TestReviewHoldChildKeepsTheTreeReplacementRule(t *testing.T) {
	refusals := []struct {
		name   string
		paired bool
		root   func(holdFixture, *testing.T) core.RunID
	}{
		{"declared unattended root", false, func(f holdFixture, t *testing.T) core.RunID { return f.declaredRoot(t, p.Unattended) }},
		{"attended paired root", true, func(f holdFixture, t *testing.T) core.RunID { return f.declaredRoot(t, p.Attended) }},
		{"undeclared unattended root", false, func(f holdFixture, t *testing.T) core.RunID { return f.undeclaredRoot(t, true, "guarded") }},
		{"undeclared attended root", false, func(f holdFixture, t *testing.T) core.RunID { return f.undeclaredRoot(t, false, "guarded") }},
	}
	for _, row := range refusals {
		t.Run("refused under "+row.name, func(t *testing.T) {
			f := newHoldFixture(t, &holdModel{root: []provider.ToolCall{holdBrief, holdSpawn}, child: []provider.ToolCall{holdReplace}}, row.paired)
			root := row.root(f, t)
			child := f.delegate(t, root)
			r, _, err := f.s.Engine.Status(root)
			storagecheck.OK(t, err)
			v := viewHeld(t, f.s.Engine, child)
			if row.paired && r.Request.Unattended || !slices.Equal(v.handling, []string{"refuse"}) || v.refused != "needs_owner" ||
				v.class != tools.ReplaceFileClass || v.approvals != 0 || v.holds != 0 || v.applied != 0 || f.file(t, "note") != "person" {
				t.Fatalf("root unattended=%t child view=%+v file=%q", r.Request.Unattended, v, f.file(t, "note"))
			}
			f.leftNothing(t, root, child, "note")
		})
	}
	applied := []struct {
		name        string
		root, child []provider.ToolCall
		file, want  string
	}{
		{"root-created file", []provider.ToolCall{holdBrief, holdCall("create", "write_file", `{"path":"made","content":"root"}`), holdSpawn},
			[]provider.ToolCall{holdCall("replace", "write_file", `{"path":"made","content":"child"}`)}, "made", "child"},
		{"child-created file", []provider.ToolCall{holdBrief, holdSpawn}, []provider.ToolCall{
			holdCall("create", "write_file", `{"path":"own","content":"one"}`), holdCall("replace", "write_file", `{"path":"own","content":"two"}`)}, "own", "two"},
		{"edit of the person's file", []provider.ToolCall{holdBrief, holdSpawn},
			[]provider.ToolCall{holdCall("replace", "edit_file", `{"path":"note","old":"person","new":"edited"}`)}, "note", "edited"},
	}
	for _, row := range applied {
		t.Run("applied: "+row.name, func(t *testing.T) {
			f := newHoldFixture(t, &holdModel{root: row.root, child: row.child}, false)
			root := f.declaredRoot(t, p.Unattended)
			child := f.delegate(t, root)
			v := viewHeld(t, f.s.Engine, child)
			if slices.Contains(v.handling, "refuse") || v.refused != "" || v.approvals != 0 || v.holds != 0 || f.file(t, row.file) != row.want {
				t.Fatalf("child view=%+v file=%q", v, f.file(t, row.file))
			}
		})
	}
	t.Run("protected class under a granted tree", func(t *testing.T) {
		f := newHoldFixture(t, &holdModel{root: []provider.ToolCall{holdBrief, holdSpawn},
			child: []provider.ToolCall{holdCall("replace", "edit_file", `{"path":".zshrc","old":"person","new":"edited"}`)}}, false)
		t.Setenv("HOME", f.ws)
		storagecheck.OK(t, os.WriteFile(filepath.Join(f.ws, ".zshrc"), []byte("person"), 0600))
		child := f.delegate(t, f.undeclaredRoot(t, true, "granted"))
		v := viewHeld(t, f.s.Engine, child)
		if !slices.Equal(v.handling, []string{"refuse"}) || v.refused != "needs_owner" || v.class != "shell_startup" ||
			v.approvals != 0 || v.holds != 0 || f.file(t, ".zshrc") != "person" {
			t.Fatalf("child view=%+v file=%q", v, f.file(t, ".zshrc"))
		}
	})
	t.Run("protected command in the background", func(t *testing.T) {
		dir := "keep"
		f := newHoldFixture(t, &holdModel{root: []provider.ToolCall{holdBrief, holdSpawn},
			child: []provider.ToolCall{holdCall("replace", "process_start", fmt.Sprintf(`{"request_id":"rm","argv":["rm","-rf",%q]}`, dir))}}, false)
		storagecheck.OK(t, os.Mkdir(filepath.Join(f.ws, dir), 0700))
		storagecheck.OK(t, os.WriteFile(filepath.Join(f.ws, dir, "kept"), []byte("person"), 0600))
		child := f.delegate(t, f.declaredRoot(t, p.Unattended))
		v := viewHeld(t, f.s.Engine, child)
		if v.refused != "foreground_required" || v.class != "delete_recursive" || v.approvals != 0 || v.holds != 0 ||
			f.file(t, filepath.Join(dir, "kept")) != "person" {
			t.Fatalf("child view=%+v", v)
		}
	})
}
