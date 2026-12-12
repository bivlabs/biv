package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func approvalInput(event core.Event, decision string) core.ApprovalDecision {
	return core.ApprovalDecision{RequestID: "operator-decision", ApprovalID: event.Approval.ID,
		RequestedSequence: event.Sequence, SHA256: event.Approval.SHA256, Decision: decision}
}

func TestFileAndCommandEffectsWaitForExactDecision(t *testing.T) {
	for _, tc := range []struct {
		name, tool, args, initial, expected string
	}{
		{"write", "write_file", `{"path":"marker","content":"approved"}`, "", "approved"},
		{"edit", "edit_file", `{"path":"marker","old":"original","new":"approved"}`, "original", "approved"},
		{"append", "append_file", fmt.Sprintf(`{"path":"marker","content":"approved","expected_sha256":"%x"}`, sha256.Sum256([]byte("original"))), "original", "originalapproved"},
		{"command", "run_command", `{"argv":["/bin/sh","-c","printf approved >> marker"],"timeout_seconds":10}`, "", "approved"},
		{"observed command", "run_command", `{"argv":["/bin/sh","-c","printf approved >> marker"],"timeout_seconds":10,"observe":{"paths":["marker"],"graph_plan":{"required_inputs":["marker"]}}}`, "", "approved"},
	} {
		for _, decision := range []string{"approve", "deny"} {
			t.Run(tc.name+"/"+decision, func(t *testing.T) {
				input := request(t)
				input.AllowWrite, input.AllowExec, input.ApprovalPolicy = true, true, "ask"
				path := filepath.Join(input.Workspace, "marker")
				if tc.initial != "" {
					if err := os.WriteFile(path, []byte(tc.initial), 0600); err != nil {
						t.Fatal(err)
					}
				}
				var calls atomic.Int32
				result := make(chan provider.Message, 1)
				action := provider.ToolCall{ID: "action", Name: tc.tool, Arguments: json.RawMessage(tc.args)}
				engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
					if calls.Add(1) == 1 {
						return provider.Turn{ToolCalls: []provider.ToolCall{action}}, nil
					}
					for _, message := range in.Messages {
						if message.ToolCallID == "action" {
							result <- message
						}
					}
					return provider.Turn{Text: "done"}, nil
				}})
				run, err := engine.Submit(t.Context(), input)
				if err != nil {
					t.Fatal(err)
				}
				queued := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Kind == "approval_requested" })
				before, readErr := os.ReadFile(path)
				if tc.initial == "" && !errors.Is(readErr, os.ErrNotExist) ||
					tc.initial != "" && (readErr != nil || string(before) != tc.initial) {
					t.Fatalf("effect ran before decision: %q %v", before, readErr)
				}
				if queued.Approval == nil || queued.Approval.Workspace != input.Workspace {
					t.Fatalf("approval changed action: %+v", queued)
				}
				wantAction, err := json.Marshal(action)
				if err != nil {
					t.Fatal(err)
				}
				gotAction, err := json.Marshal(queued.Approval.ToolCall)
				if err != nil || string(gotAction) != string(wantAction) {
					t.Fatalf("approval changed durable action: got %s want %s: %v", gotAction, wantAction, err)
				}
				change := approvalInput(queued, decision)
				wrong := change
				wrong.SHA256 = strings.Repeat("0", 64)
				if _, err := engine.DecideApproval(t.Context(), run.ID, wrong); !errors.Is(err, core.ErrConflict) {
					t.Fatalf("wrong action digest accepted: %v", err)
				}
				receipt, err := engine.DecideApproval(t.Context(), run.ID, change)
				if err != nil || receipt.Kind != "approval_decided" || receipt.ApprovalDecision == nil ||
					*receipt.ApprovalDecision != change {
					t.Fatalf("decision receipt: %+v %v", receipt, err)
				}
				retry, err := engine.DecideApproval(t.Context(), run.ID, change)
				if err != nil || retry.Sequence != receipt.Sequence {
					t.Fatalf("decision retry: %+v %v", retry, err)
				}
				conflict := change
				conflict.Decision = "approve"
				if decision == "approve" {
					conflict.Decision = "deny"
				}
				if _, err := engine.DecideApproval(t.Context(), run.ID, conflict); !errors.Is(err, core.ErrConflict) {
					t.Fatalf("decision ID was reused: %v", err)
				}
				if final := completed(t, engine, run.ID); final.State != core.Completed {
					t.Fatalf("run: %+v", final)
				}
				select {
				case outcome := <-result:
					if outcome.IsError != (decision == "deny") {
						t.Fatalf("tool outcome: %+v", outcome)
					}
				default:
					t.Fatal("tool result was not delivered to the model")
				}
				after, readErr := os.ReadFile(path)
				want := tc.initial
				if decision == "approve" {
					want = tc.expected
				}
				if want == "" && !errors.Is(readErr, os.ErrNotExist) ||
					want != "" && (readErr != nil || string(after) != want) {
					t.Fatalf("wrong effect or duplicate execution: %q want %q err %v", after, want, readErr)
				}
				if tc.name == "observed command" {
					_, events, _, err := engine.Snapshot(run.ID, 0)
					if err != nil {
						t.Fatal(err)
					}
					starts := 0
					for _, event := range events {
						if event.Kind == "workspace_baseline" {
							t.Fatal("per-command observation created a whole-run baseline")
						}
						if event.Kind == "command_started" {
							starts++
							if event.Command == nil || !event.Command.Before.Complete ||
								len(event.Command.Before.Scope.Paths) != 1 || event.Command.Before.Scope.Paths[0] != "marker" {
								t.Fatalf("command lost its exact declared observation: %+v", event)
							}
						}
					}
					if decision == "approve" && starts != 1 || decision == "deny" && starts != 0 {
						t.Fatalf("observation bypassed the original approval: starts=%d", starts)
					}
				}
			})
		}
	}
}

func TestCancelledApprovalExpiresAndSurvivesRestartWithoutExecution(t *testing.T) {
	input := request(t)
	input.AllowWrite, input.ApprovalPolicy = true, "ask"
	directory := t.TempDir()
	adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file",
			Arguments: []byte(`{"path":"forbidden","content":"no"}`)}}}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if engine != nil {
			if err := engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	queued := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Kind == "approval_requested" })
	if err := engine.Cancel(run.ID); err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Cancelled {
		t.Fatalf("cancelled approval run: %+v", final)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	reopened, err := newTestEngine(t, t.Context(), core.Config{Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	}()
	views, err := reopened.Approvals(run.ID)
	if err != nil || len(views) != 1 || views[0].State != "expired" ||
		views[0].Requested.Sequence != queued.Sequence || views[0].Decided != nil {
		t.Fatalf("reopened approval: %+v %v", views, err)
	}
	if _, err := reopened.DecideApproval(t.Context(), run.ID, approvalInput(queued, "approve")); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("expired approval was resurrected: %v", err)
	}
	if _, err := os.Stat(filepath.Join(input.Workspace, "forbidden")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cancelled action ran", err)
	}
}

func TestApprovalCannotGrantAnOtherwiseForbiddenWrite(t *testing.T) {
	input := request(t)
	input.Mode, input.ApprovalPolicy = "plan", "ask"
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file",
				Arguments: []byte(`{"path":"forbidden","content":"no"}`)}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	run, err := engine.Submit(t.Context(), input)
	if err != nil || completed(t, engine, run.ID).State != core.Completed {
		t.Fatal("run failed", err)
	}
	views, err := engine.Approvals(run.ID)
	if err != nil || len(views) != 0 {
		t.Fatalf("forbidden effect requested an approval: %+v %v", views, err)
	}
	event := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Message != nil && e.Message.ToolCallID == "write" })
	if !event.Message.IsError {
		t.Fatal("forbidden write succeeded")
	}
}
