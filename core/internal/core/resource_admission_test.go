package core_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/core/admission"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

func resourceEngine(t *testing.T) (*core.Engine, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	adapter := backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}}
	engine, err := newTestEngine(t, ctx, core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	limits := engine.ModelScheduling("").Resources
	for name, want := range map[string]admission.Limits{
		"processes": {Total: 64, PerWorkspace: 16, QueueTotal: 64, QueuePerWorkspace: 16},
		"lsp":       {Total: 8, PerWorkspace: 2, QueueTotal: 64, QueuePerWorkspace: 16},
		"browser":   {Total: 2, PerWorkspace: 1, QueueTotal: 64, QueuePerWorkspace: 16},
	} {
		if limits[name].Limits != want {
			t.Fatalf("%s default limits: %+v", name, limits[name].Limits)
		}
	}
	if err := engine.Processes.Close(); err != nil {
		t.Fatal(err)
	}
	engine.Processes, err = processes.NewWithAdmission(ctx, t.TempDir(), admission.New(admission.Limits{
		Total: 2, PerWorkspace: 1, QueueTotal: 8, QueuePerWorkspace: 4,
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	return engine, ctx
}

func awaitProcessQueue(t *testing.T, ctx context.Context, engine *core.Engine, workspace string) {
	t.Helper()
	for {
		snapshot, changed := engine.Processes.Scheduling(workspace)
		if len(snapshot.Waiting) == 1 {
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

type processStartResult struct {
	record processes.Record
	err    error
}

func TestProcessAdmissionWaitAllowsOtherProjectsAndRunCancellation(t *testing.T) {
	engine, ctx := resourceEngine(t)
	inputA, inputB := request(t), request(t)
	inputA.RequestID, inputB.RequestID = "resource-project-a", "resource-project-b"
	inputA.AllowExec, inputB.AllowExec = true, true
	a, err := engine.Submit(ctx, inputA)
	if err != nil {
		t.Fatal(err)
	}
	b, err := engine.Submit(ctx, inputB)
	if err != nil {
		t.Fatal(err)
	}
	start := processes.Start{RequestID: "first", Argv: []string{"/bin/cat"}, Timeout: 30}
	first, err := engine.StartProcess(ctx, a.ID, start)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Processes.Cancel(first.ID)
	queued := make(chan processStartResult, 1)
	go func() {
		next := start
		next.RequestID = "queued"
		record, err := engine.StartProcess(ctx, a.ID, next)
		queued <- processStartResult{record, err}
	}()
	awaitProcessQueue(t, ctx, engine, inputA.Workspace)
	other := make(chan processStartResult, 1)
	go func() {
		record, err := engine.StartProcess(ctx, b.ID, start)
		other <- processStartResult{record, err}
	}()
	var second processes.Record
	select {
	case result := <-other:
		if result.err != nil {
			t.Fatal(result.err)
		}
		second = result.record
	case <-ctx.Done():
		t.Fatal("queued process held the engine lock")
	}
	scoped := engine.ModelScheduling(inputB.Workspace).Resources["processes"]
	if len(scoped.Active) != 1 || scoped.Active[0].RunID != string(b.ID) || len(scoped.Waiting) != 0 {
		t.Fatalf("resource view crossed workspace scope: %+v", scoped)
	}
	cancelled := make(chan error, 1)
	go func() { cancelled <- engine.Cancel(a.ID) }()
	select {
	case err := <-cancelled:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("capacity wait blocked run cancellation")
	}
	select {
	case result := <-queued:
		if result.err == nil || result.record.ID != "" {
			t.Fatalf("cancelled queued process was accepted: %+v", result)
		}
	case <-ctx.Done():
		t.Fatal("cancelled run retained its queued process")
	}
	view, _, err := engine.Processes.Snapshot(second.ID, 0)
	if err != nil || view.Process.State != processes.Running {
		t.Fatalf("cancellation affected another workspace: %+v, %v", view.Process, err)
	}
	for _, record := range engine.Processes.List() {
		if record.Request.RequestID == "queued" {
			t.Fatal("waiting work created a durable process receipt")
		}
	}
}

func TestQueuedEditorCanBeDiscardedWithoutStarting(t *testing.T) {
	engine, ctx := resourceEngine(t)
	key := drafts.Key{Workspace: t.TempDir(), SessionID: "editor-session"}
	blocker, err := engine.Processes.Start(ctx, processes.Owner{RunID: "blocker", Workspace: key.Workspace},
		processes.Start{RequestID: "hold", Argv: []string{"/bin/cat"}, Timeout: 30})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Processes.Cancel(blocker.ID)
	request := core.EditorRequest{Key: key, RequestID: "queued-editor", Argv: []string{"/bin/cat"},
		Cols: 80, Rows: 24, Timeout: 30}
	done := make(chan error, 1)
	go func() {
		_, err := engine.StartEditor(ctx, request)
		done <- err
	}()
	awaitProcessQueue(t, ctx, engine, key.Workspace)
	discarded := make(chan error, 1)
	var id string
	go func() {
		editors, err := engine.Editors(key)
		if err == nil {
			if len(editors) != 1 || editors[0].Process != nil {
				err = errors.New("queued editor has no unique prepared candidate")
			} else {
				id = editors[0].ID
				err = engine.DiscardEditor(id)
			}
		}
		discarded <- err
	}()
	select {
	case err := <-discarded:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("queued editor blocked discard")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("discarded queued editor reported success")
		}
	case <-ctx.Done():
		t.Fatal("discarded editor stayed queued")
	}
	editor, err := engine.Editor(id)
	if err != nil || !editor.Discarded || editor.Process != nil {
		t.Fatalf("discarded queued editor acquired a process: %+v, %v", editor, err)
	}
	records := engine.Processes.List()
	if len(records) != 1 || records[0].ID != blocker.ID || records[0].State != processes.Running {
		t.Fatalf("discard affected an unrelated process: %+v", records)
	}
}
