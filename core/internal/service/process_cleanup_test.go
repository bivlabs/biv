package service_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/service/access"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type cleanupModel struct {
	turnFixture
	waiting chan struct{}
}

func (m cleanupModel) Complete(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	last := in.Messages[len(in.Messages)-1]
	if last.Role == provider.User {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "cat", Name: "process_start",
			Arguments: []byte(`{"request_id":"cat","argv":["/bin/cat"],"timeout_seconds":30}`)}}}, nil
	}
	if last.IsError {
		return provider.Turn{}, errors.New(last.Content)
	}
	if in.Messages[0].Content == "ongoing" {
		close(m.waiting)
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}
	return provider.Turn{Text: "Done."}, nil
}

func TestCleanupOnlyStopsVisibleLeftovers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	store, operator := legacyPrincipal(t)
	caller := func(grant string) control.Principal {
		issued, err := store.Register(operator, control.Registration{RequestID: grant, ClientName: grant,
			Workspaces: []string{"/"}, Grants: []string{grant}, ExpiresAt: time.Now().Add(time.Hour)})
		storagecheck.OK(t, err)
		who, err := store.Authenticate(issued.Token)
		storagecheck.OK(t, err)
		return who
	}
	controlOnly, readOnly := caller("control"), caller("read")
	m := cleanupModel{waiting: make(chan struct{})}
	e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: turnFixture{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: m}})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	other, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	start := func(name, workspace, scope string) processes.Record {
		t.Helper()
		req, err := core.ParseRequest(core.Request{RequestID: name, Provider: provider.OpenAI, Auth: provider.APIKey,
			Model: "fixture", Prompt: name, Mode: "work", Workspace: workspace, MemoryScope: scope, AllowExec: true})
		storagecheck.OK(t, err)
		run, err := e.Submit(ctx, req)
		storagecheck.OK(t, err)
		if name == "ongoing" {
			select {
			case <-m.waiting:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		} else {
			awaitStateFixture(t, ctx, e, run.ID, "completed")
			r, _, err := e.Status(run.ID)
			if err != nil || r.State != core.Completed {
				t.Fatalf("run: %+v, %v", r, err)
			}
		}
		for _, r := range e.Processes.List() {
			if r.Owner.RunID == string(run.ID) && r.State == processes.Running {
				return r
			}
		}
		t.Fatalf("missing running program of %s", name)
		return processes.Record{}
	}
	local := start("local", ws, "")
	survivors := []processes.Record{start("elsewhere", other, ""), start("hidden", ws, "user"), start("ongoing", ws, "")}
	ops := service.ProcessCleanup{Checks: access.Checks{Engine: e}}
	q := p.ProcessCleanupParams{RequestKey: "quit", Workspace: ws + "/."}
	if _, err := ops.Cleanup(ctx, readOnly, q); !errors.Is(err, control.ErrForbidden) {
		t.Fatalf("without control: %v", err)
	}
	out, err := ops.Cleanup(ctx, controlOnly, q)
	storagecheck.OK(t, err)
	if len(out.Processes) != 1 {
		t.Fatalf("stopped: %+v", out)
	}
	v := out.Processes[0]
	if string(v.ID) != local.ID || v.State != p.WorkStopped || v.Workspace != ws || string(v.Thread) != local.Owner.SessionID ||
		v.ExitCode == nil || !v.StartedAt.Equal(local.CreatedAt) || v.Command != "/bin/cat" || v.Display.Title != v.Command {
		t.Fatalf("wrong stopped record: %+v", v)
	}
	for _, untouched := range survivors {
		r, _, err := e.Processes.Status(untouched.ID)
		if err != nil || r.State != processes.Running {
			t.Fatalf("changed untargeted program: %+v, %v", r, err)
		}
	}
	out, err = ops.Cleanup(ctx, controlOnly, q)
	if err != nil || out.Processes == nil || len(out.Processes) != 0 {
		t.Fatalf("repeat: %+v, %v", out, err)
	}
}
