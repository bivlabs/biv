package rpc

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/vcs"
	p "github.com/bivlabs/biv/core/protocol"
)

func movedConfig(into *string) core.Config {
	return core.Config{
		TurnStart: func(_ context.Context, run core.Run) (core.SavePoint, error) {
			return core.SavePoint{Root: run.Request.Workspace, Branch: "main", Head: "2222222222222222222222222222222222222222"}, nil
		},
		TurnEnd: func(_ context.Context, _ core.Run, sp core.SavePoint, _ string, _ vcs.Writes) (core.TurnRange, error) {
			return core.TurnRange{Start: sp.Head, End: sp.Head}, nil
		},
		ProjectHolds: func(_ context.Context, workspace string, recorded []vcs.Recorded) []string {
			if workspace != *into {
				return nil
			}
			var folders []string
			for _, r := range recorded {
				folders = append(folders, r.Folder)
			}
			return folders
		},
	}
}

func TestThreadMovedListsAndContinuesAsACopy(t *testing.T) {
	var into string
	cfg := movedConfig(&into)
	cfg.Directory = t.TempDir()
	f := engineViewConfig(t, viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}}, cfg)
	if _, err := f.engine.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterThreads(f.server, f.view, service.NewThreads(f.engine, present.English)); err != nil {
		t.Fatal(err)
	}
	folder := func() string {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	into = folder()
	lookalike := folder()
	c := f.dial(t, nil)
	th := invoke[p.ThreadResult](t, c, "thread/start", p.ThreadStartParams{RequestKey: "root", Workspace: f.workspace}).Thread
	r := invoke[p.TurnResult](t, c, "turn/start", p.TurnStartParams{RequestKey: "one", Text: "one", Thread: th.ID})
	first := waitTurn(t, f.engine, r.Turn.ID)

	listed := invoke[p.ThreadMovedResult](t, c, "thread/moved", p.ThreadMovedParams{Workspace: into})
	if len(listed.Threads) != 1 || listed.Threads[0].ID != th.ID || listed.Threads[0].Workspace != f.workspace {
		t.Fatalf("moved folder lists %+v", listed.Threads)
	}
	if none := invoke[p.ThreadMovedResult](t, c, "thread/moved", p.ThreadMovedParams{Workspace: lookalike}); none.Threads == nil || len(none.Threads) != 0 {
		t.Fatalf("a look-alike folder lists %+v", none.Threads)
	}
	journal := filepath.Join(cfg.Directory, "runs", string(first.ID)+".jsonl")
	before, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	expectFault(t, c, "thread/fork", p.ThreadForkParams{RequestKey: "stray", Thread: th.ID, AfterTurn: p.TurnID(first.ID), Workspace: lookalike}, p.CodeInvalidParams, "")
	fork := invoke[p.ThreadResult](t, c, "thread/fork", p.ThreadForkParams{RequestKey: "here", Thread: th.ID, AfterTurn: p.TurnID(first.ID), Workspace: into}).Thread
	if fork.Workspace != into {
		t.Fatalf("continued in %s", fork.Workspace)
	}
	next := waitTurn(t, f.engine, invoke[p.TurnResult](t, c, "turn/start", p.TurnStartParams{RequestKey: "two", Text: "two", Thread: fork.ID}).Turn.ID)
	if next.State != core.Completed || next.Request.Workspace != into || next.Request.Fork == nil || next.Request.Fork.From != f.workspace {
		t.Fatalf("continued turn %s in %s from %+v: %s", next.State, next.Request.Workspace, next.Request.Fork, next.Error)
	}
	read := invoke[p.ThreadReadResult](t, c, "thread/read", p.ThreadReadParams{Thread: fork.ID})
	if len(read.Turns) != 2 || read.Turns[1].ID != p.TurnID(first.ID) || read.Thread.Turns != 1 {
		t.Fatalf("continued history %+v", read)
	}
	if after, err := os.ReadFile(journal); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("continuing wrote the original conversation: %v", err)
	}
	if original := invoke[p.ThreadReadResult](t, c, "thread/read", p.ThreadReadParams{Thread: th.ID}); len(original.Turns) != 1 || original.Thread.Workspace != f.workspace {
		t.Fatalf("original %+v", original)
	}
}

func TestRecoveredMovedForkKeepsItsOldFolder(t *testing.T) {
	auth, ws, into := newScreens(t), matrixDir(t), matrixDir(t)
	cfg := movedConfig(&into)
	cfg.Directory, cfg.Credentials = t.TempDir(), viewCredentials{}
	cfg.Backends = map[provider.Name]provider.Backend{provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}}}
	var fork p.Thread
	if !t.Run("reserve", func(t *testing.T) {
		f, e, _ := durableScreen(t, auth, cfg)
		if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
			t.Fatal(err)
		}
		a := f.dial(t, nil)
		parent := invoke[p.ThreadResult](t, a, "thread/start", p.ThreadStartParams{Workspace: ws, RequestKey: "root"}).Thread
		first := invoke[p.TurnResult](t, a, "turn/start", p.TurnStartParams{Thread: parent.ID, Text: "first", RequestKey: "first"})
		waitTurn(t, e, first.Turn.ID)
		fork = invoke[p.ThreadResult](t, a, "thread/fork", p.ThreadForkParams{Thread: parent.ID, AfterTurn: first.Turn.ID, RequestKey: "here", Workspace: into}).Thread
	}) {
		return
	}
	t.Run("admit", func(t *testing.T) {
		f, e, _ := durableScreen(t, auth, cfg)
		r := invoke[p.TurnResult](t, f.dial(t, nil), "turn/start", p.TurnStartParams{Thread: fork.ID, Text: "go on", RequestKey: "go on"})
		next := waitTurn(t, e, r.Turn.ID)
		if next.State != core.Completed || next.Request.Workspace != into || next.Request.Fork == nil || next.Request.Fork.From != ws {
			t.Fatalf("recovered fork ran %s in %s from %+v: %s", next.State, next.Request.Workspace, next.Request.Fork, next.Error)
		}
	})
}

func TestDeclaredForkContinuesAfterTheOldFolderIsGone(t *testing.T) {
	ws, into := matrixDir(t), matrixDir(t)
	m := matrixStart(t, ws, p.Attended, movedConfig(&into), provider.ToolCall{ID: "write", Name: "write_file", Arguments: []byte(`{"path":"note.txt","content":"saved"}`)})
	m.finish(t, func(a p.Approval) { m.decide(t, a, p.DecisionApprove) })
	src, _, err := m.engine.Status(m.id)
	if err != nil || src.State != core.Completed {
		t.Fatal(src.State, err)
	}
	if err := os.RemoveAll(ws); err != nil {
		t.Fatal(err)
	}
	fresh := initializedAttendancePeer(t, m.fixture, m.keys.Task.Token)
	q := p.ThreadForkParams{Thread: p.ThreadID(src.SessionID), AfterTurn: p.TurnID(src.ID), RequestKey: "here", Attendance: p.Unattended, Workspace: into}
	branch := invoke[p.ThreadResult](t, fresh, "thread/fork", q).Thread
	if branch.Workspace != into {
		t.Fatalf("continued in %s", branch.Workspace)
	}
	start := p.TurnStartParams{Thread: branch.ID, Attendance: p.Unattended, InputSource: p.InputTyped, RequestKey: "branch", Text: "go on"}
	r := waitTurn(t, m.engine, invoke[p.TurnResult](t, fresh, "turn/start", start).Turn.ID)
	if r.State != core.Completed || r.Request.Workspace != into || r.Request.Fork == nil || r.Request.Fork.From != ws {
		t.Fatalf("continued turn %s in %s from %+v: %s", r.State, r.Request.Workspace, r.Request.Fork, r.Error)
	}
}
