package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func guardedRepo(t *testing.T, workspace string) string {
	t.Helper()
	remote := filepath.Join(t.TempDir(), "remote.git")
	classifiedGit(t, workspace, "init", "-q", "--bare", "-b", "main", remote)
	classifiedGit(t, workspace, "init", "-q", "-b", "main")
	for i, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(workspace, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		classifiedGit(t, workspace, "add", name)
		classifiedGit(t, workspace, "commit", "-q", "-m", name)
		if i == 0 {
			classifiedGit(t, workspace, "remote", "add", "origin", remote)
			classifiedGit(t, workspace, "push", "-q", "-u", "origin", "main")
		}
	}
	return remote
}

func gitHead(t *testing.T, dir, ref string) string {
	t.Helper()
	output, err := exec.Command("git", "-C", dir, "rev-parse", ref).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}

func pushCall(id string) provider.ToolCall {
	return provider.ToolCall{ID: id, Name: "run_command", Arguments: json.RawMessage(`{"argv":["git","push","-q"],"timeout_seconds":30}`)}
}

func scriptedEngine(t *testing.T, calls []provider.ToolCall) *core.Engine {
	t.Helper()
	var turns atomic.Int32
	return budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		if turns.Add(1) == 1 {
			return provider.Turn{ToolCalls: calls}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
}

type guardedRefusal struct {
	Refused   string               `json:"refused"`
	Class     string               `json:"class"`
	Summary   string               `json:"summary"`
	Targets   []tools.ActionTarget `json:"targets"`
	ToolError string               `json:"tool_error"`
}

func TestGuardedAsksOnceForTheDangerousCall(t *testing.T) {
	for _, decision := range []string{"approve", "deny"} {
		t.Run(decision, func(t *testing.T) {
			input := request(t)
			input.AllowWrite, input.AllowExec, input.ApprovalPolicy = true, true, "guarded"
			remote := guardedRepo(t, input.Workspace)
			engine := scriptedEngine(t, []provider.ToolCall{
				{ID: "edit", Name: "write_file", Arguments: json.RawMessage(`{"path":"notes.txt","content":"x"}`)},
				{ID: "test", Name: "run_command", Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","true"],"timeout_seconds":10}`)},
				pushCall("push"),
			})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			queued := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Kind == "approval_requested" })
			danger := queued.Approval.Danger
			if queued.Approval.ToolCall.ID != "push" || danger == nil || danger.Class != "git_push" || danger.More != 0 ||
				!slices.Contains(danger.Targets, tools.ActionTarget{Kind: "commits", Value: "1", Count: 1}) {
				t.Fatalf("the first approval is %+v", queued.Approval)
			}
			if views, err := engine.Approvals(run.ID); err != nil || len(views) != 1 || views[0].Requested.Approval.Danger == nil {
				t.Fatalf("the approvals view lost the danger: %+v %v", views, err)
			}
			if _, err := engine.DecideApproval(t.Context(), run.ID, approvalInput(queued, decision)); err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("run: %+v", final)
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			asked := 0
			for _, event := range events {
				if event.Kind == "approval_requested" {
					asked++
				}
			}
			if data, err := os.ReadFile(filepath.Join(input.Workspace, "notes.txt")); asked != 1 || err != nil || string(data) != "x" {
				t.Fatalf("guarded asked %d times; the ordinary edit wrote %q %v", asked, data, err)
			}
			pushed := gitHead(t, remote, "main") == gitHead(t, input.Workspace, "HEAD")
			if result := toolResult(t, engine, run.ID, "push").Message; pushed != (decision == "approve") || result.IsError != (decision == "deny") {
				t.Fatalf("after %s the push ran=%t with %+v", decision, pushed, result)
			}
		})
	}
}

func TestGuardedRefusesATargetThatChangedAfterTheDecision(t *testing.T) {
	input := request(t)
	input.AllowExec, input.ApprovalPolicy = true, "guarded"
	remote := guardedRepo(t, input.Workspace)
	before := gitHead(t, remote, "main")
	engine := scriptedEngine(t, []provider.ToolCall{pushCall("push")})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	queued := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Kind == "approval_requested" })
	if err := os.WriteFile(filepath.Join(input.Workspace, "c.txt"), []byte("c"), 0o600); err != nil {
		t.Fatal(err)
	}
	classifiedGit(t, input.Workspace, "add", "c.txt")
	classifiedGit(t, input.Workspace, "commit", "-q", "-m", "c")
	if _, err := engine.DecideApproval(t.Context(), run.ID, approvalInput(queued, "approve")); err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("run: %+v", final)
	}
	result := toolResult(t, engine, run.ID, "push").Message
	var refusal guardedRefusal
	if !result.IsError || json.Unmarshal([]byte(result.Content), &refusal) != nil || refusal.Refused != "approval_target_changed" ||
		refusal.Class != "git_push" || refusal.ToolError == "" ||
		!slices.Contains(refusal.Targets, tools.ActionTarget{Kind: "commits", Value: "2", Count: 2}) {
		t.Fatalf("the changed push came back as %+v", result)
	}
	if gitHead(t, remote, "main") != before {
		t.Fatal("the push ran after what it pushes changed")
	}
}

func TestGuardedRefusesWorkNoOneAttends(t *testing.T) {
	for _, c := range []struct {
		name              string
		unattended, agent bool
		child             bool
	}{
		{"unattended", true, false, false},
		{"agent client saying unattended false", false, true, false},
		{"child of unattended work", true, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			input := request(t)
			input.AllowExec, input.ApprovalPolicy, input.Unattended, input.AgentClient = true, "guarded", c.unattended, c.agent
			if c.child {
				input.MaxTasks, input.TaskTurns, input.MaxTurns = 1, 4, 8
			}
			remote := guardedRepo(t, input.Workspace)
			before := gitHead(t, remote, "main")
			var offered atomic.Bool
			var leadTurns, childTurns atomic.Int32
			spawned := make(chan core.RunID, 1)
			engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if slices.ContainsFunc(in.Tools, func(tool provider.Tool) bool { return tool.Name == "ask_user" }) {
					offered.Store(true)
				}
				if len(in.Messages) > 0 && strings.HasPrefix(in.Messages[0].Content, "child-push") {
					if childTurns.Add(1) == 1 {
						return provider.Turn{ToolCalls: []provider.ToolCall{pushCall("push")}}, nil
					}
					return provider.Turn{Text: "done"}, nil
				}
				switch leadTurns.Add(1) {
				case 1:
					if c.child {
						return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "spawn", Name: "task_spawn",
							Arguments: json.RawMessage(`{"request_id":"child","prompt":"child-push","mode":"work","allow_exec":true,"max_turns":3}`)}}}, nil
					}
					return provider.Turn{ToolCalls: []provider.ToolCall{pushCall("push")}}, nil
				case 2:
					if c.child {
						var child core.Run
						last := in.Messages[len(in.Messages)-1]
						if last.IsError || json.Unmarshal([]byte(last.Content), &child) != nil || child.ID == "" {
							return provider.Turn{}, fmt.Errorf("the child was not admitted: %s", last.Content)
						}
						spawned <- child.ID
						args, err := json.Marshal(map[string]core.RunID{"id": child.ID})
						return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "wait", Name: "task_wait", Arguments: args}}}, err
					}
				}
				return provider.Turn{Text: "done"}, nil
			}})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			watched := run.ID
			if c.child {
				select {
				case watched = <-spawned:
				case <-time.After(10 * time.Second):
					t.Fatal("the child was not spawned")
				}
			}
			first := runEvent(t, engine, watched, func(e core.Event) bool {
				return e.Kind == "approval_requested" || e.Message != nil && e.Message.ToolCallID == "push"
			})
			if first.Kind == "approval_requested" {
				t.Fatalf("work no one attends waits for a decision: %+v", first.Approval)
			}
			var refusal guardedRefusal
			if !first.Message.IsError || json.Unmarshal([]byte(first.Message.Content), &refusal) != nil || refusal.Refused != "needs_owner" ||
				refusal.Class != "git_push" || refusal.Summary == "" || refusal.ToolError == "" {
				t.Fatalf("the push came back as %+v", first.Message)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("run: %+v", final)
			}
			_, events, _, err := engine.Snapshot(watched, 0)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(events, func(e core.Event) bool {
				return e.Kind == "action_classified" && e.Action != nil && e.Action.ToolCallID == "push" && e.Action.Handling == "refuse"
			}) {
				t.Fatal("the refused push was not journaled as refused")
			}
			if gitHead(t, remote, "main") != before || !offered.Load() {
				t.Fatalf("the refused push ran, or ask_user was not offered (offered=%t)", offered.Load())
			}
		})
	}
}

func TestAskWorkCannotBeUnattended(t *testing.T) {
	input := request(t)
	input.ApprovalPolicy, input.Unattended = "ask", true
	if _, err := core.ParseRequest(input); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("ask work was admitted unattended: %v", err)
	}
	input.ApprovalPolicy = "guarded"
	if _, err := core.ParseRequest(input); err != nil {
		t.Fatalf("guarded work was refused unattended: %v", err)
	}
}
