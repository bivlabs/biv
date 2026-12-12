package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/artifactcheck"
	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	"github.com/bivlabs/biv/core/protocol"
)

type settlementBackend struct {
	codeOfferBackend
	reply func(context.Context, provider.Input) (provider.Turn, error)
}

func (b *settlementBackend) Complete(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	return b.reply(ctx, in)
}

func settlementRun(t *testing.T, ctx context.Context, b *settlementBackend) (*core.Engine, core.Run) {
	t.Helper()
	e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: b,
		Backends:         map[provider.Name]provider.Backend{provider.OpenAI: b},
		ModelConcurrency: core.ModelConcurrency{Total: 3, PerAuthRoute: 3, PerWorkspace: 3}})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	storagecheck.OK(t, e.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", Source: "query", ObservedAt: time.Now(),
		Windows: []quota.Window{{Name: "weekly", UsedPercent: 25}}}))
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	storagecheck.OK(t, os.WriteFile(filepath.Join(ws, "seed"), nil, 0600))
	r, err := e.Submit(ctx, core.Request{RequestID: "settle", Workspace: ws, Mode: "work", Prompt: "root",
		Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture", MaxTurns: 16,
		Loop: core.LoopRequest{Version: 1}, WorkDisposition: core.WorkDispositionRequest{Version: 1},
		AllowWrite: true, AllowExec: true, Unattended: true})
	storagecheck.OK(t, err)
	return e, r
}

func awaitSettlementEvent(t *testing.T, ctx context.Context, e *core.Engine, id core.RunID, match func(core.Event) bool) core.Event {
	t.Helper()
	var pos uint64
	for {
		run, events, changed, err := e.Snapshot(id, pos)
		storagecheck.OK(t, err)
		for _, ev := range events {
			if match(ev) {
				return ev
			}
			pos = ev.Sequence
		}
		if run.State != core.Running {
			t.Fatalf("missing event before %s: %s", run.State, run.Error)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-changed:
		}
	}
}

func TestFinalReceiptFollowsLastDescendant(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(fmt.Sprintf("stop=%t", stop), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			leafStarted, release := make(chan struct{}), make(chan struct{})
			backend := &settlementBackend{reply: func(model context.Context, in provider.Input) (provider.Turn, error) {
				prompt := in.Messages[0].Content
				if prompt == "leaf" {
					close(leafStarted)
					select {
					case <-ctx.Done():
						return provider.Turn{}, ctx.Err()
					case <-release:
						return provider.Turn{Text: "leaf-final"}, model.Err()
					}
				}
				last := in.Messages[len(in.Messages)-1]
				if last.Role == provider.ToolRole {
					if last.IsError {
						return provider.Turn{}, fmt.Errorf("spawn refused: %s", last.Content)
					}
					return provider.Turn{Text: "candidate"}, nil
				}
				if len(in.Messages) > 1 {
					return provider.Turn{Text: "adopted-final"}, nil
				}
				next, turns := "mid", 6
				if prompt == "mid" {
					next, turns = "leaf", 1
				}
				args := fmt.Sprintf(`{"request_id":%q,"prompt":%q,"allow_delegate":%t,"max_turns":%d}`, next, next, next == "mid", turns)
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "spawn", Name: "task_spawn", Arguments: json.RawMessage(args)}}}, nil
			}}
			e, root := settlementRun(t, ctx, backend)
			candidate := awaitSettlementEvent(t, ctx, e, root.ID, func(ev core.Event) bool {
				return ev.Message != nil && ev.Message.Role == provider.Assistant && len(ev.Message.ToolCalls) == 0
			})
			select {
			case <-leafStarted:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			requirePending := func() {
				t.Helper()
				got, err := FinalReceipt(ctx, e, root.ID)
				if err != nil || got != nil {
					t.Fatalf("premature receipt: %+v, %v", got, err)
				}
			}
			requirePending()
			terminal := func(ev core.Event) bool {
				return ev.Kind == "state" && ev.Run != nil && ev.Run.State != core.Running
			}
			if stop {
				storagecheck.OK(t, e.Cancel(root.ID))
				awaitSettlementEvent(t, ctx, e, root.ID, terminal)
				requirePending()
			}
			close(release)
			end := awaitSettlementEvent(t, ctx, e, root.ID, terminal)
			tree, err := e.Tasks(root.ID)
			storagecheck.OK(t, err)
			for _, task := range tree.Tasks {
				awaitSettlementEvent(t, ctx, e, task.ID, terminal)
			}
			got, err := FinalReceipt(ctx, e, root.ID)
			storagecheck.OK(t, err)
			if got == nil || len(got.Children) != 2 {
				t.Fatalf("missing descendant endings: %+v", got)
			}
			for _, child := range got.Children {
				_, ev, err := e.Event(child.ID, child.Terminal)
				storagecheck.OK(t, err)
				if !terminal(ev) || ev.Run.State != child.State || ev.Run.ParentRunID != child.Parent {
					t.Fatalf("wrong child ending: %+v", child)
				}
				if !stop {
					_, a, err := e.Event(child.Parent, child.Adopted)
					storagecheck.OK(t, err)
					if a.TaskResult == nil || a.TaskResult.Run.ID != child.ID || a.TaskResult.Run.Sequence != child.Terminal ||
						child.Parent == root.ID && (a.Sequence <= candidate.Sequence || a.Sequence >= end.Sequence) {
						t.Fatalf("adoption order: %+v", child)
					}
				}
			}
			if stop && (got.Receipt.Outcome != protocol.RunCancelled || got.Receipt.Report != "") ||
				!stop && (got.Receipt.Outcome != protocol.RunDone || got.Receipt.Report != "adopted-final") {
				t.Fatalf("incorrect final report: %+v", got.Receipt)
			}
			_, events, _, err := e.Snapshot(root.ID, 0)
			storagecheck.OK(t, err)
			view, _, _ := present.Convert(present.English, events, nil)
			if !slices.ContainsFunc(view.Items, func(i protocol.Item) bool { return i.Text == candidate.Message.Content && i.Superseded }) {
				t.Fatal("screen kept discarded candidate as a final reply")
			}
		})
	}
}

func TestReceiptSeparatesHandoffFromDirectCheckedWork(t *testing.T) {
	for _, handoff := range []bool{true, false} {
		t.Run(fmt.Sprintf("handoff=%t", handoff), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := filepath.Join(t.TempDir(), "go")
			storagecheck.OK(t, os.WriteFile(cmd, []byte("#!/bin/sh\ntest \"$(cat result)\" = 42\n"), 0700))
			b := &settlementBackend{reply: func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if handoff {
					return provider.Turn{Text: "Prepared. Sign locally. Key unavailable.", WorkDisposition: &provider.WorkDisposition{
						Kind: "deferred", SummaryQuote: "Prepared.", ReasonQuote: "Key unavailable.",
						Remaining: []provider.WorkRemaining{{Quote: "Sign locally.", ReasonQuote: "Key unavailable."}},
						Decisions: []provider.WorkDecision{}, Evidence: []provider.WorkEvidence{},
					}}, nil
				}
				if len(in.Messages) == 1 {
					return provider.Turn{ToolCalls: []provider.ToolCall{
						{ID: "brief", Name: "set_brief", Arguments: json.RawMessage(`{"kind":"change","scale":"small_change","goal":"write","for_whom":"reader","done_when":["result"],"files_estimate":1,"plan_page":"Write and check."}`)},
						{ID: "write", Name: "write_file", Arguments: json.RawMessage(`{"path":"result","content":"42"}`)},
						{ID: "test", Name: "run_command", Arguments: json.RawMessage(fmt.Sprintf(`{"argv":[%q,"test"]}`, cmd))},
					}}, nil
				}
				return provider.Turn{Text: "finished"}, nil
			}}
			e, root := settlementRun(t, ctx, b)
			events := packRunEvents(t, ctx, e, root.ID)
			got, err := FinalReceipt(ctx, e, root.ID)
			storagecheck.OK(t, err)
			if got == nil || got.Receipt.Outcome != protocol.RunDone || len(got.Children) != 0 {
				t.Fatalf("unexpected settlement: %+v", got)
			}
			r := got.Receipt
			if handoff {
				if r.Reason != "prepared_handoff" || len(r.Changes) != 0 || len(r.Checks) != 0 {
					t.Fatalf("handoff claimed work: %+v", r)
				}
			} else if !slices.Equal(r.Changes, []string{"result"}) || !slices.Equal(r.Checks, []protocol.ReceiptCheck{
				{Name: "test", Status: protocol.CheckPassed},
			}) {
				t.Fatalf("missing direct evidence: %+v, tool replies: %+v", r, codeReplies(events))
			}
		})
	}
}

func TestFinalReceiptReportsOnlyRecheckedArtifactAfterRepair(t *testing.T) {
	const path = "records.json"
	const before, after = `{"a":1,"b":0}`, `{"a":1,"b":2}`
	round := 0
	b := &settlementBackend{reply: func(context.Context, provider.Input) (provider.Turn, error) {
		round++
		var name, args string
		switch round {
		case 1:
			name, args = "set_brief", `{"kind":"change","scale":"small_change","goal_id":"record","goal":"store","for_whom":"reader","plan_page":"Store and check both values.","done_when":["first","second"],"finish_ids":["a","b"],"files_estimate":1,"checks":[{"id":"a","kind":"json","target":"records.json","selector":"/a","expected":"1"},{"id":"b","kind":"json","target":"records.json","selector":"/b","expected":"2"}]}`
		case 2:
			name, args = "write_file", fmt.Sprintf(`{"path":%q,"content":%q}`, path, before)
		case 4:
			name, args = "edit_file", fmt.Sprintf(`{"path":%q,"old":%q,"new":%q}`, path, before, after)
		default:
			return provider.Turn{Text: "finished"}, nil
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: name, Name: name, Arguments: json.RawMessage(args)}}}, nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	e, root := settlementRun(t, ctx, b)
	events := packRunEvents(t, ctx, e, root.ID)
	got, err := FinalReceipt(ctx, e, root.ID)
	storagecheck.OK(t, err)

	view, _, _ := present.Convert(present.English, events, nil)
	var repairMarks, finalMarks []string
	for _, item := range view.Items {
		if item.Detail == nil || item.Detail.Evidence == nil {
			continue
		}
		for _, line := range item.Detail.Evidence.Lines {
			if !strings.Contains(line.Text, path) {
				continue
			}
			if item.Detail.Evidence.Repair {
				repairMarks = append(repairMarks, line.Mark)
			} else if item.Kind == protocol.ItemEvidence {
				finalMarks = append(finalMarks, line.Mark)
			}
		}
	}
	if !slices.Equal(repairMarks, []string{"checked", "failed"}) || !slices.Equal(finalMarks, []string{"checked", "checked"}) {
		t.Fatalf("screen artifact marks: repair=%v final=%v; tool replies=%v", repairMarks, finalMarks, codeReplies(events))
	}
	digest := artifactcheck.Digest([]byte(after))
	want := []protocol.ReceiptCheck{
		{Name: "repair_round:1", Status: protocol.CheckUnchecked},
		{Name: "artifact:a:" + digest + ":" + path, Status: protocol.CheckPassed},
		{Name: "artifact:b:" + digest + ":" + path, Status: protocol.CheckPassed},
	}
	if got == nil || !slices.Equal(got.Receipt.Checks, want) {
		t.Fatalf("expected only the repair and the two checks of the final bytes: %+v", got)
	}
}

func TestReceiptDropsArtifactPassAtNextWrite(t *testing.T) {
	const path = "series.txt"
	digest := artifactcheck.Digest([]byte("first"))
	check := artifactcheck.Receipt{ID: "sample", Target: path, Digest: digest, Outcome: "pass", LastWrite: 1, Sequence: 2}
	verdict := func(seq uint64) core.Event {
		return core.Event{Kind: "completion_verdict", Sequence: seq, CompletionVerdict: &looprules.CompletionVerdict{Checks: []artifactcheck.Receipt{check}}}
	}
	var facts receiptEvidence
	paths := map[string]bool{}
	facts.observe(verdict(2), paths)
	want := []protocol.ReceiptCheck{{Name: "artifact:sample:" + digest + ":" + path, Status: protocol.CheckPassed}}
	if got := facts.currentChecks(); !slices.Equal(got, want) {
		t.Fatalf("missing check before rewrite: %v", got)
	}
	facts.observe(core.Event{Kind: "file_write_finished", Sequence: 3, File: &core.FileWriteEvidence{Path: path, Outcome: "applied"}}, paths)
	if got := facts.currentChecks(); len(got) != 0 {
		t.Fatalf("rewrite retained old check: %v", got)
	}
	check.LastWrite = 3
	facts.observe(verdict(4), paths)
	if got := facts.currentChecks(); len(got) != 0 {
		t.Fatalf("verdict credited a pre-write observation: %v", got)
	}
}
