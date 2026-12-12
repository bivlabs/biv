package rpc_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

type folderModel struct {
	provider.Backend
	started, stopping, release chan struct{}
}

func (m folderModel) Complete(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	for i := len(in.Messages) - 1; i >= 0; i-- {
		if in.Messages[i].Role != provider.User {
			continue
		}
		switch in.Messages[i].Content {
		case "finish", "later":
			return provider.Turn{Text: "ok"}, nil
		case "hidden":
			close(m.started)
			<-ctx.Done()
			close(m.stopping)
			<-m.release
			return provider.Turn{}, ctx.Err()
		}
		break
	}
	<-ctx.Done()
	return provider.Turn{}, ctx.Err()
}

func TestFolderStopIncludesUnseenRunsAndDescendants(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := control.Initialize(filepath.Join(dir, "control")); err != nil {
		t.Fatal(err)
	}
	m := folderModel{started: make(chan struct{}), stopping: make(chan struct{}), release: make(chan struct{})}
	f := bootRecording(t, dir, m, flowCredentials{})
	release := sync.OnceFunc(func() { close(m.release) })
	defer release()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.store.SetupClient(f.operator, "second")
	if err != nil || b.Task.Client.ID == f.issued.Client.ID {
		t.Fatal("second registration", err)
	}
	req := func(id, client, folder, prompt string) core.Request {
		r, err := core.ParseRequest(core.Request{RequestID: id, ClientID: client, Workspace: folder, Prompt: prompt,
			Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture", Mode: "work",
			MaxTurns: 4, MaxTasks: 4, TaskTurns: 8, MaxTokens: 100, Timeout: 60})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	start := func(r core.Request) core.Run {
		run, err := f.engine.Submit(f.ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		}
	}
	terminal := func(id core.RunID) core.State {
		for {
			r, changed, err := f.engine.Status(id)
			if err != nil {
				t.Fatal(err)
			}
			if r.State != core.Running {
				return r.State
			}
			wait(changed)
		}
	}
	a := f.issued.Client.ID
	doneA := start(req("a-done", a, ws, "finish"))
	doneB := start(req("b-done", b.Task.Client.ID, ws, "finish"))
	if terminal(doneA.ID) != core.Completed || terminal(doneB.ID) != core.Completed {
		t.Fatal("retained process owners did not finish")
	}
	if err := syscall.Mkfifo(filepath.Join(ws, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	program := func(id string, owner core.Run) string {
		r, err := f.engine.Processes.Start(f.ctx, processes.Owner{RunID: string(owner.ID), SessionID: string(owner.SessionID), Workspace: ws},
			processes.Start{RequestID: id, Argv: []string{"/bin/cat", "pipe"}, Keep: true})
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	mine, theirs, shell := program("mine", doneA), program("theirs", doneB), program("shell", core.Run{ID: "owner-shell"})
	natural, err := f.engine.Processes.Start(f.ctx, processes.Owner{RunID: string(doneA.ID), SessionID: string(doneA.SessionID), Workspace: ws},
		processes.Start{RequestID: "independent", Argv: []string{"/bin/cat"}, Keep: true})
	if err != nil {
		t.Fatal(err)
	}
	hidden := start(req("hidden", a, ws, "hidden"))
	wait(m.started)
	head := start(req("head", a, ws, "work"))
	away := start(req("away", a, other, "work"))
	child := func(parent core.Run, id string, delegate bool) core.Run {
		r, err := f.engine.Delegate(f.ctx, parent.ID, core.TaskRequest{RequestID: id, Prompt: id, AllowDelegate: delegate,
			MaxTurns: 2, MaxTokens: 64, Timeout: 30})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	helper := child(head, "helper", true)
	nested := child(helper, "nested", false)
	next := req("later", a, ws, "later")
	next.SessionID = head.SessionID
	key := core.QueueKey{Workspace: ws, SessionID: head.SessionID}
	if _, err := f.engine.ChangeQueue(f.ctx, core.QueueChange{QueueKey: key, RequestID: "enqueue", Action: "add", AfterRunID: head.ID, Request: &next}); err != nil {
		t.Fatal(err)
	}
	c := f.dial(t)
	c.initialize(t, f.issued.Token, p.Version)
	c.send(t, "cut", p.FolderStopMethod, p.FolderStopParams{Workspace: ws, RequestKey: "cut"})
	wait(m.stopping)
	if _, err := f.engine.Submit(f.ctx, req("same", a, ws, "work")); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("same-folder admission: %v", err)
	}
	another := start(req("another", a, other, "work"))
	if _, err := f.engine.Processes.Write(f.ctx, natural.ID, processes.Input{RequestID: "eof", EOF: true}); err != nil {
		t.Fatal(err)
	}
	for {
		proc, changed, err := f.engine.Processes.Status(natural.ID)
		if err != nil {
			t.Fatal(err)
		}
		if proc.State != processes.Running {
			if proc.State != processes.Completed {
				t.Fatal(proc.State)
			}
			break
		}
		wait(changed)
	}
	if terminal(head.ID) != core.Cancelled || terminal(nested.ID) != core.Cancelled {
		t.Fatal("tree was not stopped")
	}
	queue, _, _, err := f.engine.Queue(key, 0)
	if err != nil || !queue.Policy.Paused || len(queue.Items) != 1 || queue.Items[0].State != "waiting" {
		t.Fatalf("queue during cut: %+v %v", queue, err)
	}
	resume := core.QueueChange{QueueKey: key, RequestID: "resume", Action: "resume", AfterRunID: head.ID, ExpectedRevision: queue.Revision}
	if _, err := f.engine.ChangeQueue(f.ctx, resume); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("resume during cut: %v", err)
	}
	release()
	msg := flowRead(t, c, p.FolderStopMethod)
	var result p.FolderStopResult
	if msg.ID != "cut" || msg.Error != nil || json.Unmarshal(msg.Result, &result) != nil {
		t.Fatalf("stop response: %+v", msg)
	}
	want := []p.TurnID{p.TurnID(head.ID), p.TurnID(hidden.ID), p.TurnID(helper.ID), p.TurnID(nested.ID)}
	slices.Sort(want)
	if !slices.Equal(result.Cancelled, want) || len(result.Finished) != 0 || !slices.Equal(result.PausedItems, []string{"later"}) ||
		!slices.Equal(result.PausedQueues, []p.ThreadID{p.ThreadID(head.SessionID)}) || !slices.Equal(result.Processes, []p.ProcessID{p.ProcessID(mine)}) ||
		!slices.Equal(result.EndedProcesses, []p.ProcessID{p.ProcessID(natural.ID)}) || result.FinishedCount != 1 || result.StoppedCount != 5 || result.PausedCount != 1 {
		t.Fatalf("receipt: %+v; wanted turns %v", result, want)
	}
	for _, id := range []string{shell, theirs} {
		r, _, err := f.engine.Processes.Status(id)
		if err != nil || r.State != processes.Running {
			t.Fatalf("unrelated process %s: %s %v", id, r.State, err)
		}
	}
	for _, r := range []core.Run{away, another} {
		state, _, err := f.engine.Status(r.ID)
		if err != nil || state.State != core.Running {
			t.Fatalf("unrelated run %s: %s %v", r.ID, state.State, err)
		}
	}
	queue, _, _, err = f.engine.Queue(key, 0)
	if err != nil {
		t.Fatal(err)
	}
	resume.ExpectedRevision = queue.Revision
	if _, err := f.engine.ChangeQueue(f.ctx, resume); err != nil {
		t.Fatal(err)
	}
	for _, r := range []core.Run{away, another} {
		if err := f.engine.Cancel(r.ID); err != nil {
			t.Fatal(err)
		}
	}
	for {
		v, _, changed, err := f.engine.Queue(key, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(v.Items) == 1 && v.Items[0].State == string(core.Completed) {
			break
		}
		wait(changed)
	}
}
