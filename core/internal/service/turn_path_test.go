package service_test

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func turnPathEngine(t *testing.T) string {
	t.Helper()
	path := t.TempDir() + ":/usr/bin:/bin:/usr/sbin:/sbin"
	t.Setenv("PATH", path)
	return path
}

func turnPathRun(t *testing.T, run core.Run, request *string, effective string) {
	t.Helper()
	if run.ExecutionPath == nil || *run.ExecutionPath != effective || (run.Request.ExecutionPath == nil) != (request == nil) ||
		request != nil && *run.Request.ExecutionPath != *request {
		t.Fatalf("%s: path %v, request path %v; want %q and %v", run.ID, run.ExecutionPath, run.Request.ExecutionPath, effective, request)
	}
}

func TestTurnPathCarriesTheTerminalsSearchPath(t *testing.T) {
	turnPathEngine(t)
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false, "write", "exec")
	var calls planModeCalls
	f.s.Engine.SetOAuthBackend(provider.OpenAI, calls.backend())
	a, b := "/terminal-a/bin:/usr/bin", "/terminal-b/bin:/usr/bin"
	first, _ := planModeTurn(t, f, "first", "hello", &p.TurnOptions{ExecutionPath: &a})
	turnPathRun(t, first, &a, a)
	other, _ := planModeTurn(t, f, "other", "again", &p.TurnOptions{ExecutionPath: &b})
	turnPathRun(t, other, &b, b)
	kept, _ := planModeTurn(t, f, "kept", "and again", nil)
	turnPathRun(t, kept, nil, b)
}

func TestTurnPathNeedsTheExecGrant(t *testing.T) {
	engine := turnPathEngine(t)
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false, "write")
	var calls planModeCalls
	f.s.Engine.SetOAuthBackend(provider.OpenAI, calls.backend())
	a := "/terminal-a/bin:/usr/bin"
	run, _ := planModeTurn(t, f, "first", "hello", &p.TurnOptions{ExecutionPath: &a})
	if run.Request.AllowExec {
		t.Fatal("a caller without exec was allowed commands")
	}
	turnPathRun(t, run, nil, engine)
}

func TestTurnPathBranchKeepsItsSourcesFirst(t *testing.T) {
	turnPathEngine(t)
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false, "write", "exec")
	var calls planModeCalls
	f.s.Engine.SetOAuthBackend(provider.OpenAI, calls.backend())
	a, b := "/terminal-a/bin:/usr/bin", "/terminal-b/bin:/usr/bin"
	source, _ := planModeTurn(t, f, "source", "hello", &p.TurnOptions{ExecutionPath: &a})
	fork, err := f.s.Fork(f.ctx, f.who, p.ThreadForkParams{Thread: f.q.Thread, AfterTurn: p.TurnID(source.ID), RequestKey: "branch",
		Attendance: p.Unattended})
	storagecheck.OK(t, err)
	f.q.Thread = fork.Thread.ID
	first, _ := planModeTurn(t, f, "branch-first", "from here", &p.TurnOptions{ExecutionPath: &b})
	if first.Request.Fork == nil || first.Request.Fork.RunID != source.ID {
		t.Fatalf("the branch's first turn lost its source: %+v", first.Request.Fork)
	}
	turnPathRun(t, first, nil, a)
	next, _ := planModeTurn(t, f, "branch-next", "go on", &p.TurnOptions{ExecutionPath: &b})
	turnPathRun(t, next, &b, b)
}
