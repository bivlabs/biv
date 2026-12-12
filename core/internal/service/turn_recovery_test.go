package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type recoveryBackend struct {
	subscriptionBackend
	call func(context.Context, provider.Input, func(string) error) (provider.Turn, error)
}

func (b *recoveryBackend) Complete(ctx context.Context, in provider.Input, delta func(string) error) (provider.Turn, error) {
	return b.call(ctx, in, delta)
}

func terminal(t *testing.T, f signInFixture, id core.RunID) (core.Run, []core.Event) {
	t.Helper()
	for {
		r, events, changed, err := f.s.Engine.Snapshot(id, 0)
		storagecheck.OK(t, err)
		if r.State != core.Running {
			return r, events
		}
		select {
		case <-changed:
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		}
	}
}

func transient() error {
	return &provider.HTTPError{Status: 503, Code: "server_is_overloaded", HasRetryAfter: true}
}

func TestTransientRetryStaysBoundAndReportsExhaustion(t *testing.T) {
	for _, mode := range []string{"recovered", "exhausted", "partial", "uncertain"} {
		t.Run(mode, func(t *testing.T) {
			f := newSignInFixture(t, provider.OpenAI, p.Unattended, true)
			var attempts atomic.Int32
			b := &recoveryBackend{call: func(ctx context.Context, in provider.Input, delta func(string) error) (provider.Turn, error) {
				if in.Credential.BindingID != f.binding || in.Model != "fixture" {
					return provider.Turn{}, provider.ErrCredentials
				}
				n := attempts.Add(1)
				switch {
				case mode == "recovered" && n == 2:
					return provider.Turn{Text: "ok"}, nil
				case mode == "partial":
					if err := delta("part"); err != nil {
						return provider.Turn{}, err
					}
				case mode == "uncertain":
					return provider.Turn{}, &provider.Detail{Err: transient(), Phase: provider.PhaseToolWait}
				}
				return provider.Turn{}, transient()
			}}
			f.s.Engine.SetOAuthBackend(provider.OpenAI, b)
			start, err := f.s.StartTurn(f.ctx, f.who, f.q)
			storagecheck.OK(t, err)
			r, events := terminal(t, f, core.RunID(start.Turn.ID))
			var decisions []core.RecoveryDecision
			var numbers []int
			var recovered, deltas, rounds int
			for _, ev := range events {
				if d := ev.Recovery; d != nil {
					if d.Route == nil || d.Route.Account != f.binding || d.FailureReason != "overloaded" || d.Attempt != len(decisions)+1 {
						t.Fatalf("decision %+v", d)
					}
					decisions = append(decisions, *d)
				}
				if ev.ModelRequest != nil {
					numbers = append(numbers, ev.ModelRequest.Attempt)
				}
				if ev.ModelMetrics != nil && ev.ModelMetrics.Recovered != nil {
					recovered++
				}
				if ev.Kind == "text_delta" {
					deltas++
				}
				if ev.RoundDebit != nil {
					rounds++
				}
			}
			if len(decisions) == 0 || rounds != 1 || int(attempts.Load()) != len(numbers) {
				t.Fatalf("rounds=%d attempts=%v decisions=%v", rounds, numbers, decisions)
			}
			last := decisions[len(decisions)-1]
			switch mode {
			case "recovered", "exhausted":
				if !slices.Equal(numbers, []int{1, 2}) || decisions[0].Impact != turnpolicy.Retrying || decisions[0].Action != "retry" || decisions[0].DelayMS != 0 {
					t.Fatalf("attempts=%v decisions=%+v", numbers, decisions)
				}
				if mode == "recovered" {
					if r.State != core.Completed || recovered != 1 {
						t.Fatalf("state=%s recovered=%d", r.State, recovered)
					}
				} else if r.State != core.Failed || last.Outcome != "exhausted" || last.Impact != turnpolicy.Stopped || !slices.Equal(last.NextChoices, []turnpolicy.NextChoice{turnpolicy.RetryLater}) {
					t.Fatalf("state=%s decision=%+v", r.State, last)
				}
			default:
				impact := turnpolicy.Uncertain
				if mode == "partial" {
					impact = turnpolicy.Partial
					if deltas != 1 {
						t.Fatalf("deltas=%d", deltas)
					}
				}
				if !slices.Equal(numbers, []int{1}) || r.Failure == nil || r.Failure.RetrySafe || last.Action != "stop" || last.Impact != impact || !slices.Equal(last.NextChoices, []turnpolicy.NextChoice{turnpolicy.Inspect}) {
					t.Fatalf("attempts=%v decision=%+v", numbers, last)
				}
			}
		})
	}
}

func TestPinnedAccountLimitReturnsSafeCut(t *testing.T) {
	for _, mode := range []string{"limit", "reported-limit", "child-limit", "failed", "cancelled", "uncertain"} {
		t.Run(mode, func(t *testing.T) {
			f := newSignInFixture(t, provider.OpenAI, p.Unattended, true, "exec")
			storagecheck.OK(t, os.WriteFile(filepath.Join(f.workspace, "Makefile"), []byte("test:\n\t@test -s Makefile\n"), 0600))
			atCut, childStarted, afterRetry := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var calls, children atomic.Int32
			limit := &provider.HTTPError{Status: 429, Code: "usage_limit_reached", HasRetryAfter: true, ResetAt: time.Now().Add(time.Hour)}
			if mode == "reported-limit" {
				limit.Code = "rate_limit_exceeded"
				limit.Quota = &provider.Quota{Windows: []provider.QuotaWindow{{Name: "weekly", UsedPercent: 100, ResetAt: limit.ResetAt}}}
			}
			call := func(id, name, args string) provider.ToolCall {
				return provider.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
			}
			b := &recoveryBackend{call: func(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
				if in.Credential.BindingID != f.binding || in.Model != "fixture" {
					return provider.Turn{}, provider.ErrCredentials
				}
				if !slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == "set_brief" }) {
					if children.Add(1) == 1 {
						close(childStarted)
					}
					if mode == "child-limit" {
						select {
						case <-afterRetry:
							return provider.Turn{}, limit
						case <-ctx.Done():
							return provider.Turn{}, ctx.Err()
						}
					}
					<-ctx.Done()
					return provider.Turn{}, ctx.Err()
				}
				switch calls.Add(1) {
				case 1:
					return provider.Turn{ToolCalls: []provider.ToolCall{
						call("brief", "set_brief", `{"kind":"change","scale":"small_change","goal":"verify","for_whom":"reader","done_when":["checked"],"files_estimate":1}`),
						call("check", "run_command", `{"argv":["make","test"]}`),
						call("steps", "set_todo", `{"items":[{"id":"verified","title":"verify","status":"done"},{"id":"next","title":"report","status":"pending"}]}`),
					}}, nil
				case 2:
					close(atCut)
					select {
					case <-ctx.Done():
						return provider.Turn{}, ctx.Err()
					case <-childStarted:
					}
					return provider.Turn{}, transient()
				case 3:
					close(afterRetry)
					switch mode {
					case "limit", "reported-limit":
						return provider.Turn{}, limit
					case "uncertain":
						return provider.Turn{}, &provider.Detail{Err: transient(), Phase: provider.PhaseToolWait}
					case "cancelled", "child-limit":
						<-ctx.Done()
						return provider.Turn{}, ctx.Err()
					}
				}
				return provider.Turn{}, provider.ErrInvalidInput
			}}
			f.s.Engine.SetOAuthBackend(provider.OpenAI, b)
			start, err := f.s.StartTurn(f.ctx, f.who, f.q)
			storagecheck.OK(t, err)
			id := core.RunID(start.Turn.ID)
			select {
			case <-atCut:
			case <-f.ctx.Done():
				t.Fatal(f.ctx.Err())
			}
			task := core.TaskRequest{RequestID: "child", Prompt: "read", MaxTurns: 1, ModelSlot: "work"}
			_, err = f.s.Engine.Delegate(f.ctx, id, task)
			var refused *core.TaskSlotRefusal
			if !errors.As(err, &refused) || refused.Code != "route_pinned" {
				t.Fatalf("slot: %v", err)
			}
			f.s.Engine.SetOAuthBackend(provider.OpenAI, f.b)
			task.ModelSlot = ""
			child, err := f.s.Engine.Delegate(f.ctx, id, task)
			storagecheck.OK(t, err)
			if mode == "cancelled" {
				select {
				case <-afterRetry:
				case <-f.ctx.Done():
					t.Fatal(f.ctx.Err())
				}
				storagecheck.OK(t, f.s.Engine.Cancel(id))
			}
			r, events := terminal(t, f, id)
			cr, _, err := f.s.Engine.Status(child.ID)
			storagecheck.OK(t, err)
			if cr.State == core.Running || cr.Request.AuthBindingID != f.binding || children.Load() != 1 || calls.Load() != 3 || f.v.other.Load() != 0 || f.external.logins.Load() != 0 || f.b.generations.Load() != 0 {
				t.Fatalf("state=%s calls=%d/%d fallback=%d", cr.State, calls.Load(), children.Load(), f.external.logins.Load())
			}
			if (mode == "limit" || mode == "reported-limit" || mode == "child-limit") && (r.Failure == nil || r.Failure.Outcome != "limit" || r.Failure.Transient || !slices.Equal(r.Failure.NextChoices, []turnpolicy.NextChoice{turnpolicy.AfterReset})) || mode == "failed" && (r.State != core.Failed || r.Failure == nil || r.Failure.Outcome == "limit") || mode == "cancelled" && r.State != core.Cancelled {
				t.Fatalf("state=%s failure=%+v", r.State, r.Failure)
			}
			var todo, check uint64
			for _, ev := range events {
				if ev.Todo != nil {
					todo = ev.Sequence
				}
				if ev.Message != nil && ev.Message.ToolCallID == "check" && !ev.Message.IsError {
					check = ev.Sequence
				}
				if ev.Kind == "plan_limit_wait" {
					t.Fatal(ev.Kind)
				}
			}
			progress := r.Progress
			wantCut, wantSequence := "confirmed", todo
			if mode == "uncertain" {
				wantCut, wantSequence = "unknown", 0
			}
			if progress == nil || progress.Cut != wantCut || todo == 0 || progress.Sequence != wantSequence || !slices.Equal(progress.Done, []string{"verified"}) || progress.Rounds != 3 || check == 0 || !slices.Equal(progress.Checks, []core.CheckRef{{RunID: id, Sequence: check}}) {
				t.Fatalf("progress=%+v todo=%d check=%d", progress, todo, check)
			}
			if mode == "limit" {
				checkCrashCut(t, f, r)
			}
		})
	}
}

func checkCrashCut(t *testing.T, f signInFixture, r core.Run) {
	t.Helper()
	dir := t.TempDir()
	target := filepath.Join(dir, "runs")
	storagecheck.OK(t, os.Mkdir(target, 0700))
	storagecheck.OK(t, os.CopyFS(target, os.DirFS(filepath.Join(f.dir, "runs"))))
	path := filepath.Join(target, string(r.ID)+".jsonl")
	raw, err := os.ReadFile(path)
	storagecheck.OK(t, err)
	last := bytes.LastIndexByte(bytes.TrimSuffix(raw, []byte{'\n'}), '\n')
	if last < 0 {
		t.Fatal("missing prefix")
	}
	storagecheck.OK(t, os.Truncate(path, int64(last+1)))
	e, err := activefixture.New(t, f.ctx, core.Config{Directory: dir, Credentials: turnFixture{}})
	storagecheck.OK(t, err)
	defer func() { storagecheck.OK(t, e.Close()) }()
	got, _, err := e.Status(r.ID)
	storagecheck.OK(t, err)
	if got.State != core.Interrupted || got.Request.AuthBindingID != r.Request.AuthBindingID || got.Request.Model != r.Request.Model || got.Request.MaxTurns != r.Request.MaxTurns || !got.DeadlineAt.Equal(*r.DeadlineAt) || !reflect.DeepEqual(got.Progress, r.Progress) {
		t.Fatalf("recovered %+v, want %+v", got.Progress, r.Progress)
	}
}
