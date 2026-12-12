package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestIdResumeReadOnlyAttachAndTreeStop(t *testing.T) {
	auth := newScreens(t)
	control := attendanceClient(t, auth, "controller", "control", "read", "submit")
	read := attendanceClient(t, auth, "observer", "read")
	other := attendanceClient(t, auth, "other", "read", "control")
	var rounds atomic.Int32
	running, finish := make(chan struct{}), make(chan struct{})
	cfg := core.Config{Directory: t.TempDir(), Credentials: attendanceCredentials(t),
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: viewModel{complete: func(ctx context.Context, _ func(string) error) (provider.Turn, error) {
			switch rounds.Add(1) {
			case 1:
				return provider.Turn{ToolCalls: []provider.ToolCall{
					{ID: "before", Name: "read_file", Arguments: []byte(`{"path":"item"}`)},
					{ID: "choice", Name: "ask_user", Arguments: []byte(`{"title":"Q","prompt":"Q","options":[],"multi_select":false,"required":true}`)},
				}}, nil
			case 2:
				close(running)
				select {
				case <-finish:
					return provider.Turn{Text: "result"}, nil
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
			default:
				<-ctx.Done()
				return provider.Turn{}, ctx.Err()
			}
		}}}}
	f, e, ops := durableScreen(t, auth, cfg)
	if err := f.server.Register("preview/open", method(ops.OpenPreview)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "item"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	open := func(t *testing.T, token string) viewPeer { return initializedAttendancePeer(t, f, token) }
	start := func(t *testing.T, c viewPeer, key string) p.TurnID {
		t.Helper()
		th := invoke[p.ThreadResult](t, c, "thread/start", p.ThreadStartParams{RequestKey: key, Workspace: ws, Attendance: p.Unattended}).Thread
		return invoke[p.TurnResult](t, c, "turn/start", p.TurnStartParams{RequestKey: key, Thread: th.ID, Text: key, Loop: p.LoopRequest{Version: 1}}).Turn.ID
	}
	c := open(t, control.Token)
	trace := computerScreen{viewPeer: attendancePeer(t, f)}
	trace.trace.WriteString("{\"conn\":\"a\",\"event\":\"connect\"}\n")
	trace.call(t, "init", "session/initialize", p.InitializeParams{Protocol: p.Version, Credential: control.Token,
		Client: p.ClientInfo{Name: "Biv", Version: "1"}, Features: p.Features}, new(p.InitializeResult))
	trace.call(t, "attach", "session/attach", p.AttachParams{}, new(p.AttachResult))
	id := start(t, c, "first")
	if r := waitTurn(t, e, id); r.State != core.NeedsAnswer {
		t.Fatalf("hold = %s (%s)", r.State, r.Error)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	reader := open(t, read.Token)
	reader.attach(t, p.AttachParams{})
	q := p.TurnResumeParams{Turn: id, Mode: p.ResumeObserve}
	call := func(method string, params any) p.Message {
		reader.send(t, "observe", method, params)
		for {
			m := reader.recv(t)
			if m.ID == "observe" {
				return m
			}
			if m.Kind() != p.KindNotification {
				t.Fatalf("unexpected frame: %+v", m)
			}
		}
	}
	var pending p.TurnResumeResult
	if m := call(p.TurnResumeMethod, q); m.Error != nil || json.Unmarshal(m.Result, &pending) != nil {
		t.Fatalf("observe: %+v", m)
	}
	if pending.Hold == nil || pending.Hold.Disposition != "pending" || pending.Cut != pending.Hold.Revision || pending.Receipt != nil {
		t.Fatal(pending)
	}
	trace.call(t, "hold", p.TurnResumeMethod, q, new(p.TurnResumeResult))
	answer := p.QuestionAnswerParams{ID: pending.Hold.ID, Revision: pending.Hold.Revision,
		SHA256: pending.Hold.SHA256, RequestKey: "answer", Answer: p.Answer{Text: "chosen"}}
	q.Mode, q.RequestKey = p.ResumeContinue, "first-resume"
	for name, args := range map[string]any{p.TurnResumeMethod: q, "question/answer": answer, "preview/open": p.PreviewOpenParams{Item: p.ItemID(id + ":1")},
		"turn/stop": p.TurnStopParams{Turn: id, RequestKey: "forbidden"}} {
		if m := call(name, args); m.Error == nil || m.Error.Code != p.CodeBiv {
			t.Fatalf("observer mutation %s: %+v", name, m)
		}
	}
	expectFault(t, open(t, other.Token), p.TurnResumeMethod, q, p.CodeBiv, "")
	c = open(t, control.Token)
	invoke[p.QuestionResult](t, c, "question/answer", answer)
	c.send(t, "first", p.TurnResumeMethod, q)
	select {
	case <-running:
	case <-time.After(5 * time.Second):
		t.Fatal("committed answer did not reach the next model round")
	}
	joining := open(t, control.Token)
	joining.send(t, "join", p.TurnResumeMethod, q)
	close(finish)
	var first, joined p.TurnResumeResult
	for _, response := range []struct {
		peer viewPeer
		id   string
		out  *p.TurnResumeResult
	}{{c, "first", &first}, {joining, "join", &joined}} {
		m := response.peer.recv(t)
		if m.ID != response.id || m.Error != nil || json.Unmarshal(m.Result, response.out) != nil {
			t.Fatal(m)
		}
	}
	q.RequestKey = "second-resume"
	replayed := invoke[p.TurnResumeResult](t, c, p.TurnResumeMethod, q)
	if !replayed.Replay || first.Replay || first.Turn != id || first.Receipt == nil ||
		first.Receipt.Outcome != p.RunDone || first.Cut <= pending.Cut || rounds.Load() != 2 {
		t.Fatalf("first=%+v receipt=%+v replay=%+v rounds=%d", first, first.Receipt, replayed, rounds.Load())
	}
	first.Replay = true
	if !reflect.DeepEqual(first, replayed) || !reflect.DeepEqual(first, joined) {
		t.Fatal(first, joined, replayed)
	}
	page := invoke[p.ThreadReadResult](t, c, "thread/read", p.ThreadReadParams{Thread: first.Thread, Limit: 1})
	if len(page.Turns) != 1 || page.Turns[0].ID != id || page.Turns[0].State != p.TurnCompleted {
		t.Fatalf("continued history: state=%s", page.Thread.LastState)
	}
	trace.call(t, "replay", p.TurnResumeMethod, q, new(p.TurnResumeResult))
	_, events, _, err := e.Snapshot(core.RunID(id), 0)
	if err != nil {
		t.Fatal(err)
	}
	var before, results, claims int
	for _, ev := range events {
		if ev.ToolCall != nil && ev.Kind == "tool_started" && ev.ToolCall.ID == "before" {
			before++
		}
		if ev.Message != nil && ev.Message.ToolCallID == "choice" {
			var a core.QuestionAnswer
			if ev.Message.IsError || json.Unmarshal([]byte(ev.Message.Content), &a) != nil || a.QuestionID != answer.ID {
				t.Fatalf("invalid result at %d", ev.Sequence)
			}
			results++
		}
		if ev.Kind == "turn_continued" {
			claims++
		}
	}
	if before != 1 || results != 1 || claims != 1 {
		t.Fatal(before, results, claims)
	}
	t.Run("tree-stop", func(t *testing.T) {
		peer := open(t, control.Token)
		sibling := start(t, peer, "sibling")
		unrelated, err := e.Processes.Start(t.Context(), processes.Owner{RunID: string(sibling), Workspace: ws},
			processes.Start{RequestID: "sibling-program", Argv: []string{"/bin/cat"}, Keep: true})
		if err != nil {
			t.Fatal(err)
		}
		who, err := f.server.store.Authenticate(control.Token)
		if err != nil {
			t.Fatal(err)
		}
		m := core.MutationRecord{Key: "root", Digest: "root", Reservation: &core.ReservationOrigin{
			Session: "unattended-root", CreatedAt: time.Now().UTC(), Key: "reservation", Digest: "reservation"}}
		r, err := core.ParseRequest(core.Request{RequestID: m.Key, Workspace: ws, ClientID: control.Client.ID,
			Mode: "work", Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture", Prompt: "root",
			MaxTasks: 1, MaxTurns: 4, Loop: p.LoopRequest{Version: 1}, Unattended: true})
		if err != nil {
			t.Fatal(err)
		}
		root, err := e.SubmitWithWorkAccess(core.WithMutation(t.Context(), m, who.Commit), r, core.WorkAccess{Commit: who.Commit})
		if err != nil {
			t.Fatal(err)
		}
		child, err := e.Delegate(t.Context(), root.ID, core.TaskRequest{RequestID: "child", Prompt: "child", MaxTurns: 1})
		if err != nil {
			t.Fatal(err)
		}
		proc, err := e.Processes.Start(t.Context(), processes.Owner{RunID: string(child.ID), Workspace: ws, SessionID: string(child.SessionID)},
			processes.Start{RequestID: "program", Argv: []string{"/bin/cat"}, Keep: true})
		if err != nil {
			t.Fatal(err)
		}
		target := p.TurnID(root.ID)
		var ack p.TurnResult
		trace.call(t, "tree-stop", "turn/stop", p.TurnStopParams{Turn: target, RequestKey: "tree-stop"}, &ack)
		if ack.Turn.ID != target || ack.Turn.State != p.TurnStopped || ack.Turn.EndedAt == nil {
			t.Fatalf("stop did not confirm a terminal root: %+v", ack)
		}
		got := invoke[p.TurnResumeResult](t, peer, p.TurnResumeMethod, p.TurnResumeParams{Turn: target, Mode: p.ResumeObserve})
		want := []p.TurnID{target, p.TurnID(child.ID)}
		slices.Sort(want)
		if got.Receipt == nil || got.Receipt.Outcome != p.RunCancelled || !slices.Equal(got.Receipt.StoppedTurns, want) ||
			!slices.Equal(got.Receipt.StoppedProcesses, []p.ProcessID{p.ProcessID(proc.ID)}) {
			t.Fatalf("stop receipt=%+v; want %v, %s", got.Receipt, want, proc.ID)
		}
		live, _, err := e.Status(core.RunID(sibling))
		cut := readReceipt(t, f, control.Token, target)
		if cut.Outcome != p.RunCancelled || p.ReceiptExit(cut.Outcome) != 130 || cut.Hold != nil || cut.Cut != got.Cut || cut.Progress == nil {
			t.Fatal(cut)
		}
		if err != nil || live.State != core.Running {
			t.Fatal(live.State, err)
		}
		if prog, _, err := e.Processes.Status(unrelated.ID); err != nil || prog.State != processes.Running {
			t.Fatal(prog.State, err)
		}
		trace.call(t, "stopped", p.TurnResumeMethod, p.TurnResumeParams{Turn: target, Mode: p.ResumeObserve}, new(p.TurnResumeResult))
		trace.trace.WriteString("{\"conn\":\"a\",\"event\":\"disconnect\"}\n")
		data := strings.NewReplacer(string(id), "held-run", string(pending.Thread), "held-thread",
			pending.Hold.ID, "held-question", pending.Hold.Deadline.Format(time.RFC3339Nano), "2026-12-04T12:00:00Z",
			string(target), "stopped-root", string(child.ID), "stopped-child", string(proc.ID), "owned-program",
			ack.Turn.StartedAt.Format(time.RFC3339Nano), "2026-12-04T10:00:00Z",
			ack.Turn.EndedAt.Format(time.RFC3339Nano), "2026-12-04T10:01:00Z",
		).Replace(trace.trace.String())
		data = strings.ReplaceAll(data, `["stopped-root","stopped-child"]`, `["stopped-child","stopped-root"]`)
		rows := strings.Split(data, "\n")
		for i, line := range rows {
			if strings.Contains(line, `"id":"stopped","result":`) {
				rows[i] = strings.Replace(line, fmt.Sprintf(`"cut":%d`, got.Cut), `"cut":200`, 1)
			}
		}
		data = strings.Join(rows, "\n")
		const path = "../../../protocol/testdata/flows/gate-resume-tree-stop.jsonl"
		if os.Getenv("BIV_GATE_RECORDINGS_UPDATE") == "1" {
			if err := os.WriteFile(path, []byte(data), 0644); err != nil {
				t.Fatal(err)
			}
		}
		b, err := os.ReadFile(path)
		if err != nil || string(b) != data {
			t.Fatalf("gate resume flow drift: %v", err)
		}
	})
}

func TestObserveElapsedHoldDoesNotCommit(t *testing.T) {
	auth := newScreens(t)
	owner := attendanceClient(t, auth, "owner", "read", "submit", "control")
	reader := attendanceClient(t, auth, "read", "read")
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	f, e, _ := durableScreen(t, auth, core.Config{Directory: t.TempDir(), Credentials: attendanceCredentials(t),
		Clock: func() time.Time { return time.Unix(0, clock.Load()) },
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "q", Name: "ask_user", Arguments: []byte(`{"title":"Q","prompt":"Q","required":true}`)}}}, nil
		}}}})
	if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := initializedAttendancePeer(t, f, owner.Token)
	th := invoke[p.ThreadResult](t, c, "thread/start", p.ThreadStartParams{RequestKey: "th", Workspace: ws, Attendance: p.Unattended}).Thread
	id := invoke[p.TurnResult](t, c, "turn/start", p.TurnStartParams{RequestKey: "run", Thread: th.ID, Text: "fixture", Loop: p.LoopRequest{Version: 1}}).Turn.ID
	held := waitTurn(t, e, id)
	if held.State != core.NeedsAnswer {
		t.Fatal(held.State)
	}
	clock.Store(held.DeadlineAt.UnixNano())
	peer := initializedAttendancePeer(t, f, reader.Token)
	q := p.TurnResumeParams{Turn: id, Mode: p.ResumeObserve}
	out := invoke[p.TurnResumeResult](t, peer, p.TurnResumeMethod, q)
	if out.Hold == nil || out.Hold.Disposition != "expired" || out.Receipt == nil || out.Receipt.Outcome != p.RunLimit || out.Receipt.Reason != "question_expired" {
		t.Fatal(out)
	}
	expired := readReceipt(t, f, reader.Token, id)
	if expired.Hold != nil || expired.Outcome != p.RunLimit || p.ReceiptExit(expired.Outcome) != 4 || expired.Reason != out.Receipt.Reason || expired.Progress == nil || expired.Progress.Cut != "unknown" {
		t.Fatal(expired)
	}
	r, _, err := e.Status(core.RunID(id))
	if err != nil || r.State != held.State || r.Sequence != held.Sequence {
		t.Fatal(r.State, r.Sequence, held.Sequence, err)
	}
	expectFault(t, c, "question/answer", p.QuestionAnswerParams{ID: out.Hold.ID, Revision: out.Hold.Revision, SHA256: out.Hold.SHA256,
		RequestKey: "late", Answer: p.Answer{Text: "late"}}, p.CodeBiv, p.ErrConflict)
	closed := invoke[p.TurnResumeResult](t, peer, p.TurnResumeMethod, q)
	if closed.Cut <= out.Cut || closed.Receipt == nil || closed.Receipt.Outcome != p.RunLimit || closed.Receipt.Reason != "question_expired" {
		t.Fatal(closed)
	}
}
