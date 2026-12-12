package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func workBoundaryFixture(t *testing.T) (*Engine, Run, *journal) {
	t.Helper()
	run := Run{ID: "work", SessionID: "session", SessionIndex: 1, State: Running,
		Request: Request{Workspace: t.TempDir(), Mode: "work", AllowExec: true, WorkDisposition: WorkDispositionRequest{Version: 1}}}
	j, err := openJournal(filepath.Join(t.TempDir(), "work.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
		t.Fatal(err)
	}
	engine := &Engine{ctx: t.Context(), config: Config{Directory: t.TempDir()},
		runs: map[RunID]*activeRun{run.ID: {journal: j, ctx: t.Context()}}}
	return engine, run, j
}

func TestWorkCommandDenialBindsOneExactOccurrence(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "same body", true: "different body"}[changed], func(t *testing.T) {
			engine, run, j := workBoundaryFixture(t)
			call := provider.ToolCall{ID: "reused", Name: "run_command",
				Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","exit 7"]}`)}
			if err := j.append(Event{Kind: "tool_started", ToolCall: &call}); err != nil {
				t.Fatal(err)
			}
			runtime := runTools{engine: engine, run: run}
			if err := runtime.recordCommandAdmission(j, call, evidence.Scope{Paths: []string{"input"}},
				[]string{"/bin/sh", "-c", "exit 7"}, ErrConflict); !errors.Is(err, ErrConflict) {
				t.Fatal(err)
			}
			if err := j.append(Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole,
				ToolCallID: call.ID, Content: "not started", IsError: true}}); err != nil {
				t.Fatal(err)
			}
			if changed {
				call.Arguments = json.RawMessage(`{"argv":["/bin/sh","-c","exit 9"]}`)
			}
			if err := j.append(Event{Kind: "tool_started", ToolCall: &call}); err != nil {
				t.Fatal(err)
			}
			executor := tools.Executor{Workspace: run.Request.Workspace, Policy: tools.Policy{Exec: true}}
			reply, execErr := workspaceBinding(t, executor).Execute(t.Context(), call)
			var outcome struct {
				ExitCode int `json:"exit_code"`
			}
			if execErr == nil || json.Unmarshal([]byte(reply), &outcome) != nil ||
				outcome.ExitCode != map[bool]int{false: 7, true: 9}[changed] {
				t.Fatalf("fixture did not execute the failing command: %s %v", reply, execErr)
			}
			if err := j.append(Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole,
				ToolCallID: call.ID, Content: reply, IsError: true}}); err != nil {
				t.Fatal(err)
			}
			_, events, _, err := j.snapshot(0)
			if err != nil {
				t.Fatal(err)
			}
			state := workResolution{checks: map[string]Event{}}
			state.inspect(run, events, false)
			if !slices.ContainsFunc(state.check.Blockers, func(b WorkResolutionBlock) bool {
				return b.Code == "external_effect_unresolved" && len(b.Refs) == 1 && b.Refs[0].Sequence == 5
			}) {
				t.Fatalf("prior denial hid the later executed failure: %+v", state.check)
			}
		})
	}
}

func TestWorkHostedDeclarationRequiresEveryTerminalRecord(t *testing.T) {
	engine, run, j := workBoundaryFixture(t)
	runtime := runTools{engine: engine, run: run}
	_, _, err := runtime.recordHosted(t.Context(), tools.Executor{}, []provider.HostedCall{{
		Call: provider.ToolCall{ID: "hosted", Name: "web_search", Arguments: json.RawMessage(`{}`)}, Result: "found"}})
	if err != nil {
		t.Fatal(err)
	}
	_, events, _, err := j.snapshot(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, count := range []int{2, 3, 4} {
		state := workResolution{checks: map[string]Event{}}
		state.inspect(run, events[:count], false)
		blocked := slices.ContainsFunc(state.check.Blockers, func(b WorkResolutionBlock) bool {
			return b.Code == "external_effect_unresolved"
		})
		if blocked != (count < 4) {
			t.Fatalf("hosted prefix %d lost effect finality: %+v", count, state.check)
		}
	}
}

func TestWorkMissingStartedProcessCannotCountAsTerminal(t *testing.T) {
	engine, run, j := workBoundaryFixture(t)
	manager, err := processes.New(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	engine.Processes = manager
	record, err := engine.StartProcess(t.Context(), run.ID,
		processes.Start{RequestID: "process", Argv: []string{"/usr/bin/true"}, Timeout: 5})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		status, changed, err := manager.Status(record.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status.State != processes.Running {
			if status.State != processes.Completed {
				t.Fatalf("fixture failed: %+v", status)
			}
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := j.append(Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "Done."}}); err != nil {
		t.Fatal(err)
	}
	_, events, _, err := j.snapshot(0)
	if err != nil {
		t.Fatal(err)
	}
	run.Request.WorkDisposition.Resume = &WorkPendingRef{RunID: "original"}
	for _, present := range []bool{true, false} {
		if !present {
			engine.Processes = nil
		}
		result := engine.workResolutionLocked(run, events[len(events)-1], &WorkDisposition{}, nil)
		unsettled := slices.ContainsFunc(result.Blockers, func(b WorkResolutionBlock) bool { return b.Code == "process_unsettled" })
		if unsettled == present {
			t.Fatalf("process presence=%v, resolution=%+v", present, result)
		}
	}
}

func TestWorkSelectionAndPendingSurviveResolutionEventLimit(t *testing.T) {
	for _, selectors := range []bool{false, true} {
		t.Run(map[bool]string{false: "no selectors", true: "selected receipt"}[selectors], func(t *testing.T) {
			engine, run, j := workBoundaryFixture(t)
			for i := 0; i <= maxRecoveryEvents; i++ {
				if err := j.stageDelta("text_delta", "."); err != nil {
					t.Fatal(err)
				}
			}
			if err := j.flush(); err != nil {
				t.Fatal(err)
			}
			candidate := &provider.WorkDisposition{Kind: "partial", SummaryQuote: "Part done.",
				Remaining: []provider.WorkRemaining{{Quote: "Review remains.", ReasonQuote: "Needs review."}},
				Decisions: []provider.WorkDecision{}, Evidence: []provider.WorkEvidence{}}
			if selectors {
				call := provider.ToolCall{ID: "check", Name: "run_command", Arguments: json.RawMessage(`{"argv":["/usr/bin/true"]}`)}
				if err := j.append(Event{Kind: "tool_started", ToolCall: &call}); err != nil {
					t.Fatal(err)
				}
				if err := j.append(Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole,
					ToolCallID: call.ID, Content: `{"exit_code":0}`}}); err != nil {
					t.Fatal(err)
				}
				candidate.Evidence = []provider.WorkEvidence{{ToolCallID: call.ID}}
			}
			if err := j.append(Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant,
				Content: "Part done. Review remains. Needs review."}}); err != nil {
				t.Fatal(err)
			}
			_, events, _, err := j.snapshot(0)
			if err != nil {
				t.Fatal(err)
			}
			audit := &CompletionAudit{}
			audit.WorkDisposition = engine.workDispositionLocked(j, run, workFinal{events[len(events)-1], candidate}, audit)
			if audit.WorkDisposition == nil || len(audit.WorkDisposition.Remaining) != 1 ||
				selectors && len(audit.WorkDisposition.Evidence) != 1 {
				t.Fatal("effect scan cap removed a valid result")
			}
			if err := j.append(Event{Kind: "completion_audit", Audit: audit}); err != nil {
				t.Fatal(err)
			}
			run.State = Completed
			if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
				t.Fatal(err)
			}
			view, err := engine.PendingWork(t.Context(), run.Request.Workspace, 50, "", WorkAccess{})
			if err != nil || len(view.Items) != 1 {
				t.Fatalf("partial work was hidden: %+v %v", view, err)
			}
			if _, err := engine.workEventsLocked(run.ID); err == nil {
				t.Fatal("fixture did not exceed independent resolution bound")
			}
			if err := j.append(Event{Kind: "message", Redaction: &EventRedaction{}}); err != nil {
				t.Fatal(err)
			}
			view, err = engine.PendingWork(t.Context(), run.Request.Workspace, 50, "", WorkAccess{Run: func(RunID) bool { return false }})
			if err != nil || len(view.Items) != 0 {
				t.Fatalf("unreadable private record leaked through failure: %+v %v", view, err)
			}
			if _, err := engine.PendingWork(t.Context(), run.Request.Workspace, 50, "", WorkAccess{}); err == nil {
				t.Fatal("authorized unreadable record was silently skipped")
			}
		})
	}
}
