package core

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/desktop/desktoptools"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func CharacterizationDefinitions(t *testing.T, e *Engine, run Run, withoutProcesses bool) []provider.Tool {
	t.Helper()
	e.mu.Lock()
	j := e.runs[run.ID].journal
	e.mu.Unlock()
	r, executor := e.runExecutor(t.Context(), j, run, run.Request)
	if withoutProcesses {
		executor.Processes = nil
	}
	bound, err := r.bind(executor)
	if err != nil {
		t.Fatal(err)
	}
	return bound.Definitions()
}

func CharacterizationOffer(t *testing.T, q Request) []provider.Tool {
	t.Helper()
	e := quarantineToolEngine(t)
	manager, err := processes.New(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	e.Processes = manager
	run := Run{ID: "offer", Request: q}
	j := aarJournal(t, run)
	r, executor := e.runExecutor(t.Context(), j, run, q)
	bound, err := r.bindOffer(t.Context(), executor, j, &contextState{})
	if err != nil {
		t.Fatal(err)
	}
	return newHostedSearch(q, nil, false).tools(bound.Definitions())
}

func TestComputerActionRequiresChangeBriefWithoutResearchCharge(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	e := quarantineToolEngine(t)
	run := Run{ID: "computer", State: Running, Request: Request{Workspace: t.TempDir(), Mode: "work", Loop: LoopRequest{Version: 1}}}
	j := aarJournal(t, run)
	e.runs[run.ID] = &activeRun{ctx: ctx, journal: j}
	r, executor := e.runExecutor(ctx, j, run, run.Request)
	s, err := desktoptools.Bind(e.toolSnapshot, &desktoptools.Handlers{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.bindSnapshot(executor, s)
	if err != nil {
		t.Fatal(err)
	}
	call := provider.ToolCall{Name: desktoptools.Act}
	if err := b.gate.Ports.CheckRules(ctx, call, registry.NoGrant); !errors.Is(err, tools.ErrPermission) {
		t.Fatal("missing brief accepted", err)
	}
	if _, err = r.loopTool(ctx, provider.ToolCall{Name: "set_brief", Arguments: []byte(`{"kind":"change","scale":"small_change","goal":"edit","for_whom":"owner","done_when":["edited"],"files_estimate":1}`)}); err != nil {
		t.Fatal(err)
	}
	before := j.log.Count()
	if err := b.gate.Ports.CheckRules(ctx, call, registry.NoGrant); err != nil {
		t.Fatal(err)
	}
	if j.log.Count() != before {
		t.Fatal("computer action charged research")
	}
}
