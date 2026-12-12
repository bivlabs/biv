package core_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestRootTurnCapIncludesHelpers(t *testing.T) {
	for _, version := range []int{1, 0} {
		name := map[int]string{1: "contested", 0: "legacy"}[version]
		t.Run(name, func(t *testing.T) {
			q := request(t)
			q.MaxTurns, q.MaxTasks, q.TaskTurns, q.Loop.Version = 3, 2, 3, version
			ready := make(chan string, 2)
			release := make(chan struct{})
			settled := make(chan struct{})
			var calls atomic.Int32
			list := toolCall(t, "inspect", "list_files", map[string]string{"path": "."})
			e := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
				n := calls.Add(1)
				if n <= 2 {
					ready <- in.RunID
					resume := release
					if n == 1 && version == 1 {
						resume = settled
					}
					select {
					case <-resume:
						return provider.Turn{ToolCalls: []provider.ToolCall{list}}, nil
					case <-ctx.Done():
						return provider.Turn{}, ctx.Err()
					}
				}
				if version == 1 {
					return provider.Turn{ToolCalls: []provider.ToolCall{toolCall(t, "inspect-more", "list_files", map[string]string{"path": "."})}}, nil
				}
				return provider.Turn{Text: "finished"}, nil
			}}, core.ModelConcurrency{Total: 2, PerAuthRoute: 2, PerWorkspace: 2})
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			root, err := e.Submit(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			waitFor := func(id core.RunID) {
				t.Helper()
				select {
				case got := <-ready:
					if got != string(id) {
						t.Fatalf("provider run=%s, want %s", got, id)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			waitFor(root.ID)
			childTurns := 3
			if version == 1 {
				childTurns--
			}
			child, err := e.Delegate(ctx, root.ID, core.TaskRequest{RequestID: "helper", Prompt: "inspect", MaxTurns: childTurns})
			if err != nil {
				t.Fatal(err)
			}
			waitFor(child.ID)
			if _, err := e.Delegate(ctx, root.ID, core.TaskRequest{RequestID: "extra", Prompt: "inspect", MaxTurns: 1}); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("reservation upper bound: %v", err)
			}
			close(release)
			if version == 1 {
				if _, err := e.TaskStatus(ctx, root.ID, child.ID, true); err != nil {
					t.Fatal(err)
				}
				close(settled)
			}
			final := completed(t, e, root.ID)
			childEnd, _, err := e.Status(child.ID)
			if err != nil || childEnd.State == core.Running || !child.DeadlineAt.Equal(*root.DeadlineAt) {
				t.Fatalf("child=%+v err=%v", childEnd, err)
			}
			used, metrics := 0, 0
			first := map[string]bool{}
			for _, id := range []core.RunID{root.ID, child.ID} {
				var cursor uint64
				for _, ev := range runEvents(t, e, id) {
					if d := ev.RoundDebit; d != nil {
						used++
						if id != root.ID || d.Used != used || d.Limit != 3 || d.Turn != 1 && d.Turn != 2 {
							t.Fatalf("invalid debit: %+v", d)
						}
						if d.Turn == 1 {
							first[d.RunID] = true
						}
						if used == d.Limit && d.RunID != string(root.ID) {
							t.Fatalf("last round spent by child: %+v", d)
						}
					}
					if ev.ModelMetrics != nil {
						metrics++
					}
					if ev.Message != nil && ev.Message.ToolCallID == list.ID && !ev.Message.IsError {
						cursor = ev.Sequence
					}
				}
				if cursor == 0 {
					t.Fatalf("run %s lost completed inspection", id)
				}
				if prefix, err := core.CommittedPrefix(e, id, cursor); err != nil || prefix.Through != cursor || prefix.ByteEnd == 0 {
					t.Fatalf("unreadable completed-step cursor: %+v %v", prefix, err)
				}
			}
			if version == 0 {
				if final.State != core.Completed || used != 0 || calls.Load() < 4 || metrics != int(calls.Load()) {
					t.Fatalf("legacy state=%s debits=%d calls=%d metrics=%d", final.State, used, calls.Load(), metrics)
				}
				return
			}
			f := final.Failure
			if childEnd.Failure == nil || childEnd.Failure.Category != "turn_limit" {
				t.Fatalf("child used the reserved parent round: %+v", childEnd)
			}
			if final.State != core.Failed || f == nil || f.Category != "turn_limit" || f.Outcome != "limit" ||
				f.Limit == nil || f.Limit.Name != "max_turns" || f.Limit.Value != 3 || used != 3 ||
				!first[string(root.ID)] || !first[string(child.ID)] || calls.Load() > 3 {
				t.Fatalf("state=%s failure=%+v used=%d calls=%d first=%v", final.State, f, used, calls.Load(), first)
			}
		})
	}
	t.Run("deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			q := request(t)
			q.Loop.Version, q.Timeout = 1, 1
			e := budgetEngine(t, backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
				<-ctx.Done()
				return provider.Turn{}, ctx.Err()
			}})
			r := offerRun(t, e, q)
			f := r.Failure
			if r.State != core.Failed || f == nil || f.Category != "deadline" || f.Outcome != "limit" ||
				f.Limit == nil || f.Limit.Name != "timeout_seconds" || f.Limit.Value != 1 {
				t.Fatalf("state=%s failure=%+v", r.State, f)
			}
		})
	})
	t.Run("retry", func(t *testing.T) {
		q := request(t)
		q.Loop.Version, q.MaxTurns, q.MaxRetries = 1, 1, 1
		var calls atomic.Int32
		e := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
			if calls.Add(1) == 1 {
				return provider.Turn{}, &provider.HTTPError{Status: 503, HasRetryAfter: true}
			}
			return provider.Turn{Text: "finished"}, nil
		}})
		r := offerRun(t, e, q)
		var used, attempts int
		for _, ev := range runEvents(t, e, r.ID) {
			if ev.RoundDebit != nil {
				used++
			}
			if ev.ModelMetrics != nil {
				attempts++
			}
		}
		if r.State != core.Completed || calls.Load() != 2 || used != 1 || attempts != 2 {
			t.Fatalf("state=%s calls=%d debits=%d attempts=%d", r.State, calls.Load(), used, attempts)
		}
	})
	t.Run("approval expiry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			q := existingBriefRequest(t)
			q.Loop.Version, q.Timeout, q.AllowWrite, q.ApprovalPolicy = 1, 1, true, "ask"
			brief := toolCall(t, "brief", "set_brief", map[string]any{"kind": "change", "scale": "small_change", "goal": "Write a note",
				"for_whom": "owner", "done_when": []string{"note exists"}, "files_estimate": 1})
			write := toolCall(t, "write", "write_file", map[string]string{"path": "note", "content": "note"})
			e := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				return provider.Turn{ToolCalls: []provider.ToolCall{brief, write}}, nil
			}})
			r := offerRun(t, e, q)
			a, err := e.Approvals(r.ID)
			if err != nil || len(a) != 1 || a[0].State != "expired" || a[0].Decided != nil ||
				r.Failure == nil || r.Failure.Category != "approval_expired" || r.Failure.Outcome != "denied" || r.Failure.Limit != nil {
				t.Fatalf("approvals=%v failure=%+v err=%v", a, r.Failure, err)
			}
		})
	})
}
