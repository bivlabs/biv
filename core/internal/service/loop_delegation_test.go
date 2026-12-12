package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type helperBackend struct {
	codeOfferBackend
	mode       string
	started    atomic.Int32
	both       chan struct{}
	rootRounds atomic.Int32
}

func (b *helperBackend) Complete(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	has := func(name string) bool {
		return slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == name })
	}
	done := provider.Turn{Text: "done"}
	call := func(id, name, args string) provider.ToolCall {
		return provider.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
	}
	if has("set_brief") {
		if b.rootRounds.Add(1) != 1 {
			return done, nil
		}
		if has("task_graph") != (b.mode != "zero") || has("task_spawn") != (b.mode != "zero") {
			return provider.Turn{}, fmt.Errorf("unexpected helper offer for %s", b.mode)
		}
		if b.mode == "zero" {
			return provider.Turn{ToolCalls: []provider.ToolCall{call("unoffered", "task_spawn", `{"request_id":"extra","prompt":"inspect","max_turns":1}`)}}, nil
		}
		if b.mode != "graph" {
			return done, nil
		}
		graph := func(id, right string) provider.ToolCall {
			args := fmt.Sprintf(`{"request_id":%q,"nodes":[{"task":{"request_id":"left","prompt":"left","allow_write":true,"max_turns":2,"write_scope":["left"]}},{"task":{"request_id":"right","prompt":"right","allow_write":true,"max_turns":2,"write_scope":[%q]}}]}`, id, right)
			return call(id, "task_graph", args)
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{
			call("brief", "set_brief", `{"kind":"change","scale":"small_change","goal":"write","for_whom":"reader","done_when":["two files"],"files_estimate":2}`),
			graph("overlap", "left/nested"), graph("pair", "right"),
		}}, nil
	}
	if in.Messages[len(in.Messages)-1].Role != provider.User {
		return done, nil
	}
	if has("run_command") || !has("write_file") {
		return provider.Turn{}, fmt.Errorf("invalid child grants")
	}
	if b.started.Add(1) == 2 {
		close(b.both)
	}
	select {
	case <-ctx.Done():
		return provider.Turn{}, ctx.Err()
	case <-b.both:
	}
	side := in.Messages[0].Content
	if side != "left" && side != "right" {
		return provider.Turn{}, fmt.Errorf("unknown child input")
	}
	return provider.Turn{ToolCalls: []provider.ToolCall{
		call("outside", "write_file", `{"path":"sentinel","content":"unexpected"}`),
		call("inside", "write_file", fmt.Sprintf(`{"path":%q,"content":%q}`, side, side)),
	}}, nil
}

func TestOrdinaryTurnOffersAndSettlesScopedHelpers(t *testing.T) {
	for _, mode := range []string{"direct", "zero", "graph"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			b := &helperBackend{mode: mode, both: make(chan struct{})}
			e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: b, Backends: map[provider.Name]provider.Backend{provider.OpenAI: b},
				ModelConcurrency: core.ModelConcurrency{Total: 3, PerAuthRoute: 3, PerWorkspace: 3}})
			storagecheck.OK(t, err)
			defer e.Close()
			ws, err := filepath.EvalSymlinks(t.TempDir())
			storagecheck.OK(t, err)
			storagecheck.OK(t, os.WriteFile(filepath.Join(ws, "sentinel"), []byte("original"), 0600))
			used := 80.0
			switch mode {
			case "zero":
				used = 100
			case "graph":
				used = 50
			}
			storagecheck.OK(t, e.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", ObservedAt: time.Now(), Source: "query", Windows: []quota.Window{{Name: "weekly", UsedPercent: used}}}))
			events := admitOfferTurn(t, ctx, NewThreads(e, present.English), ws, "write")
			root := events[0].Run
			list, err := e.Tasks(root.ID)
			storagecheck.OK(t, err)
			if mode == "zero" {
				if list.MaxTasks != 0 || list.TaskTurns != 0 || !codeReplies(events)["unoffered"].IsError {
					t.Fatalf("zero budget %+v", list)
				}
			} else if list.MaxTasks != 2 || list.TaskTurns <= 0 {
				t.Fatalf("budget %+v", list)
			}
			if mode != "graph" {
				if list.ReservedTasks != 0 || list.ReservedTurns != 0 || len(e.List()) != 1 {
					t.Fatalf("direct descendants %+v", list)
				}
				return
			}
			if list.ReservedTasks != 2 || list.ReservedTurns != 4 || b.started.Load() != 2 {
				t.Fatalf("reservations %+v", list)
			}
			seen := map[core.RunID]uint64{}
			refused, debits := 0, 0
			for _, ev := range events {
				if a := ev.GraphAdmission; a != nil && a.RequestID == "overlap" && a.Stage == "request" && !a.ExecutionStarted {
					refused++
				}
				if ev.Kind == "task_result" {
					r := ev.TaskResult.Run
					if seen[r.ID] != 0 || r.State != core.Completed || r.RootRunID != root.ID || r.Sequence == 0 {
						t.Fatalf("adoption %s/%d", r.ID, r.Sequence)
					}
					seen[r.ID] = r.Sequence
				}
				if d := ev.RoundDebit; d != nil {
					debits++
					if d.Used != debits {
						t.Fatalf("debit %+v", d)
					}
				}
			}
			if refused != 1 || len(seen) != 2 || debits != int(b.rootRounds.Load())+4 {
				t.Fatalf("refused=%d adopted=%v debits=%d", refused, seen, debits)
			}
			settled, err := FinalReceipt(ctx, e, root.ID)
			storagecheck.OK(t, err)
			if settled == nil || !slices.Equal(settled.Receipt.Changes, []string{"left", "right"}) {
				t.Fatalf("receipt missed helper changes or included a refused write: %+v", settled)
			}
			u := settled.Usage
			if u.Billing != "unmeasured" || u.HelperRuns != 2 || u.Helpers.Output.Unreported != 4 || u.Lead.Output.Unreported < 1 ||
				u.Lead.Output.Unreported+u.Helpers.Output.Unreported+u.Other.Output.Unreported != u.Total.Output.Unreported || u.Total.Output.Value != nil {
				t.Fatalf("usage split: %+v", u)
			}
			for _, r := range e.List() {
				if r.ID == root.ID {
					continue
				}
				_, child, _, err := e.Snapshot(r.ID, 0)
				storagecheck.OK(t, err)
				terminal := false
				for _, ev := range child {
					if ev.Kind == "state" && ev.Run.State == core.Completed && ev.Sequence == seen[r.ID] {
						terminal = true
					}
				}
				replies := codeReplies(child)
				if !terminal || len(r.TaskRequest.WriteScope) != 1 || r.TaskRequest.WriteScope[0] != r.Request.Prompt ||
					!replies["outside"].IsError || replies["inside"].ToolCallID != "inside" || replies["inside"].IsError {
					t.Fatalf("child %s terminal=%t replies=%v", r.ID, terminal, replies)
				}
			}
			for file, want := range map[string]string{"left": "left", "right": "right", "sentinel": "original"} {
				got, err := os.ReadFile(filepath.Join(ws, file))
				if err != nil || string(got) != want {
					t.Fatalf("file %s=%q: %v", file, got, err)
				}
			}
		})
	}
}
