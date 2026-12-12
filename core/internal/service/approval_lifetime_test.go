package service_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	p "github.com/bivlabs/biv/core/protocol"
)

type protectedWriter struct {
	turnFixture
	rounds atomic.Int32
}

func (w *protectedWriter) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	w.rounds.Add(1)
	call := provider.ToolCall{ID: "brief", Name: "set_brief", Arguments: []byte(`{"kind":"change","scale":"small_change","goal":"replace file","for_whom":"requester","done_when":["saved"],"files_estimate":1}`)}
	for _, m := range in.Messages {
		switch m.ToolCallID {
		case "brief":
			call = provider.ToolCall{ID: "replace", Name: "write_file", Arguments: []byte(`{"path":".zshrc","content":"new"}`)}
		case "replace":
			return provider.Turn{Text: "Done."}, nil
		}
	}
	return provider.Turn{ToolCalls: []provider.ToolCall{call}}, nil
}

type approvalFixture struct {
	ctx      context.Context
	who      control.Principal
	cfg      core.Config
	e        *core.Engine
	clock    atomic.Int64
	taskID   string
	commitAt atomic.Int64
	atClaim  atomic.Int64
	model    protectedWriter
	path     string
}

func newApprovalFixture(t *testing.T) *approvalFixture {
	t.Helper()
	f := new(approvalFixture)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	f.ctx = ctx
	store, operator := legacyPrincipal(t)
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	keys, err := store.SetupClient(operator, "fixture")
	storagecheck.OK(t, err)
	task, err := store.Authenticate(keys.Task.Token)
	storagecheck.OK(t, err)
	pair, id, err := task.BeginPairing(ctx, ws, control.EffectSubject{})
	storagecheck.OK(t, err)
	manager, _, err := store.AuthenticateDecision(ctx, p.PairingResponse(id, ws, keys.Management.Token))
	storagecheck.OK(t, err)
	f.ctx = service.WithAttendanceConnection(ctx, manager)
	service.EnablePairing(f.ctx, pair)
	f.who = manager
	f.taskID = keys.Task.Client.ID
	t.Setenv("HOME", ws)
	f.path = filepath.Join(ws, ".zshrc")
	storagecheck.OK(t, os.WriteFile(f.path, []byte("old"), 0600))
	f.clock.Store(time.Now().UnixNano())
	f.cfg = core.Config{Directory: t.TempDir(), Credentials: turnFixture{}, Clock: func() time.Time {
		now := f.clock.Load()
		if next := f.commitAt.Swap(0); next != 0 {
			f.clock.Store(next)
		}
		return time.Unix(0, now)
	},
		CheckRules: func(_ context.Context, _ core.RunID, call provider.ToolCall, _ registry.Grant) error {
			if at := f.atClaim.Load(); call.Name == "write_file" && at != 0 {
				f.clock.Store(at)
			}
			return nil
		},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: &f.model}}
	f.e, err = activefixture.New(t, f.ctx, f.cfg)
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, f.e.Close()) })
	return f
}

func (f *approvalFixture) ask(t *testing.T, key string) (core.Run, p.ApprovalDecideParams) {
	t.Helper()
	r, err := f.e.Submit(f.ctx, core.Request{RequestID: key, ClientID: f.taskID, Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: "replace one file", Mode: "work", Workspace: filepath.Dir(f.path), MaxTokens: 128, MaxTurns: 6, Timeout: 60,
		AllowWrite: true, ApprovalPolicy: "granted", Loop: core.LoopRequest{Version: 1, Reads: 4}})
	storagecheck.OK(t, err)
	awaitStateFixture(t, f.ctx, f.e, r.ID, "approval")
	list, err := f.e.Approvals(r.ID)
	storagecheck.OK(t, err)
	if len(list) != 1 || list[0].State != "pending" || !core.IsProtectedApproval(list[0].ID) {
		t.Fatalf("pending: %+v", list)
	}
	q := list[0].Requested
	return r, p.ApprovalDecideParams{RequestKey: key, ID: q.Approval.ID, Revision: q.Sequence, SHA256: q.Approval.SHA256, Decision: p.DecisionApprove}
}

func (f *approvalFixture) decide(q p.ApprovalDecideParams) error {
	_, err := service.NewThreads(f.e, present.English).DecideProtected(f.ctx, f.who, q)
	return err
}

func closedConflict(err error, decision p.Decision) bool {
	var late *service.AlreadyDecided
	return errors.As(err, &late) && late.Approval != nil && late.Approval.Decision != nil && *late.Approval.Decision == decision
}

func (f *approvalFixture) checkClosed(t *testing.T, run core.Run, q p.ApprovalDecideParams, outcome decisions.HoldOutcome, terminal decisions.HoldTerminal, wantBytes string) {
	t.Helper()
	list, err := f.e.Approvals(run.ID)
	storagecheck.OK(t, err)
	if len(list) != 1 || list[0].State != string(outcome) || list[0].Decided == nil {
		t.Fatalf("approvals: %+v", list)
	}
	ref := decisions.HoldRef{ID: q.ID, Sequence: q.Revision, SHA256: q.SHA256}
	rec := list[0].Decided.Hold
	if rec == nil || rec.Hold.HoldRef != ref || rec.Decision.HoldRef != ref || rec.Decision.Outcome != outcome || rec.Terminal != terminal {
		t.Fatalf("terminal record: %+v", rec)
	}
	_, events, _, err := f.e.Snapshot(run.ID, 0)
	storagecheck.OK(t, err)
	decided := 0
	for _, ev := range events {
		if ev.Kind == "approval_decided" {
			decided++
		}
		if ev.Kind == "file_write_finished" && ev.File.Outcome == "applied" {
			t.Fatal("unexpected effect", ev.File)
		}
	}
	_, approvals, _ := present.Convert(present.English, events, nil)
	if decided != 1 || len(approvals) != 1 || approvals[0].Decision == nil || string(*approvals[0].Decision) != list[0].Decided.ApprovalDecision.Decision {
		t.Fatalf("decisions=%d replay=%+v", decided, approvals)
	}
	data, err := os.ReadFile(f.path)
	storagecheck.OK(t, err)
	if string(data) != wantBytes {
		t.Fatalf("target changed: %q", data)
	}
}

func TestExpiredApprovalCannotRunOrBeReused(t *testing.T) {
	f := newApprovalFixture(t)
	run, q := f.ask(t, "first")
	f.clock.Store(run.DeadlineAt.Add(time.Nanosecond).UnixNano())
	if err := f.decide(q); !closedConflict(err, p.DecisionExpired) {
		t.Fatalf("late approve: %v", err)
	}
	awaitStateFixture(t, f.ctx, f.e, run.ID, "terminal")
	f.checkClosed(t, run, q, decisions.HoldExpired, decisions.HoldTerminal{Kind: decisions.TerminalDenied, Reason: decisions.ApprovalExpired}, "old")

	storagecheck.OK(t, os.WriteFile(f.path, []byte("changed"), 0600))
	f.clock.Store(time.Now().UnixNano())
	next, replacement := f.ask(t, "second")
	if replacement.ID == q.ID || replacement.SHA256 == q.SHA256 {
		t.Fatal("replacement reused identity", replacement)
	}
	stale := replacement
	stale.SHA256 = q.SHA256
	if err := f.decide(stale); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("replacement accepted stale digest: %v", err)
	}
	if err := f.decide(q); !closedConflict(err, p.DecisionExpired) {
		t.Fatalf("original reopened: %v", err)
	}
	data, err := os.ReadFile(f.path)
	storagecheck.OK(t, err)
	if string(data) != "changed" {
		t.Fatalf("unapproved write: %q", data)
	}
	storagecheck.OK(t, f.decide(replacement))
	awaitStateFixture(t, f.ctx, f.e, next.ID, "terminal")
	data, err = os.ReadFile(f.path)
	storagecheck.OK(t, err)
	if string(data) != "new" {
		t.Fatalf("fresh approval did not run: %q", data)
	}
	storagecheck.OK(t, os.WriteFile(f.path, []byte("third"), 0600))
	third, approved := f.ask(t, "third")
	f.atClaim.Store(third.DeadlineAt.UnixNano())
	storagecheck.OK(t, f.decide(approved))
	awaitStateFixture(t, f.ctx, f.e, third.ID, "terminal")
	f.checkClosed(t, third, approved, decisions.HoldApproved, decisions.HoldTerminal{}, "third")
}

func TestDeniedExpiredCannotRemainPending(t *testing.T) {
	for _, mode := range []string{"deny", "deadline", "commit", "stop", "interrupted"} {
		t.Run(mode, func(t *testing.T) {
			f := newApprovalFixture(t)
			run, q := f.ask(t, "request")
			want, wire := decisions.HoldExpired, p.DecisionExpired
			term := decisions.HoldTerminal{Kind: decisions.TerminalDenied, Reason: decisions.ApprovalExpired}
			switch mode {
			case "deny":
				deny := q
				deny.Decision = p.DecisionDeny
				storagecheck.OK(t, f.decide(deny))
				want, wire, term.Reason = decisions.HoldDenied, p.DecisionDeny, decisions.Refused
			case "stop":
				storagecheck.OK(t, f.e.Cancel(run.ID))
				want, wire = decisions.HoldDenied, p.DecisionDeny
				term = decisions.HoldTerminal{Kind: decisions.TerminalCancelled, Reason: decisions.Cancelled}
			case "commit":
				f.commitAt.Store(run.DeadlineAt.UnixNano())
				err := f.decide(q)
				if !closedConflict(err, p.DecisionExpired) {
					t.Fatalf("deadline at commit: %v", err)
				}
			case "deadline":
				f.clock.Store(run.DeadlineAt.UnixNano())
				start, done := make(chan struct{}), make(chan error, 1)
				go func() {
					<-start
					done <- f.e.Cancel(run.ID)
				}()
				close(start)
				q.RequestKey = "racing"
				if err := f.decide(q); !closedConflict(err, wire) {
					t.Fatalf("late approval raced stop: %v", err)
				}
				select {
				case err := <-done:
					storagecheck.OK(t, err)
				case <-f.ctx.Done():
					t.Fatal(f.ctx.Err())
				}
			case "interrupted":
				name := filepath.Join("runs", string(run.ID)+".jsonl")
				prefix, err := os.ReadFile(filepath.Join(f.cfg.Directory, name))
				storagecheck.OK(t, err)
				f.cfg.Directory = t.TempDir()
				storagecheck.OK(t, os.MkdirAll(filepath.Join(f.cfg.Directory, "runs"), 0700))
				storagecheck.OK(t, os.WriteFile(filepath.Join(f.cfg.Directory, name), prefix, 0600))
				storagecheck.OK(t, f.e.Close())
				f.e, err = activefixture.New(t, f.ctx, f.cfg)
				storagecheck.OK(t, err)
			}
			q.RequestKey = "late"
			if err := f.decide(q); !closedConflict(err, wire) {
				t.Fatalf("closed approval: %v", err)
			}
			awaitStateFixture(t, f.ctx, f.e, run.ID, "terminal")
			f.checkClosed(t, run, q, want, term, "old")
			name := filepath.Join(f.cfg.Directory, "runs", string(run.ID)+".jsonl")
			storagecheck.OK(t, f.e.Close())
			before, err := os.ReadFile(name)
			storagecheck.OK(t, err)
			rounds := f.model.rounds.Load()
			f.e, err = activefixture.New(t, f.ctx, f.cfg)
			storagecheck.OK(t, err)
			f.checkClosed(t, run, q, want, term, "old")
			if err := f.decide(q); !closedConflict(err, wire) {
				t.Fatalf("late after restart: %v", err)
			}
			after, err := os.ReadFile(name)
			storagecheck.OK(t, err)
			if !bytes.Equal(before, after) || f.model.rounds.Load() != rounds {
				t.Fatal("restart or replay repeated work")
			}
		})
	}
}
