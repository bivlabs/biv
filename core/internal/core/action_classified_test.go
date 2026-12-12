package core_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func classifiedGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.com",
		"-c", "commit.gpgsign=false"}, args...)...)
	command.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, output)
	}
}

func TestActionsAreClassifiedAndJournaledBeforeTheyRun(t *testing.T) {
	for _, policy := range []string{"granted", "ask", "no exec"} {
		t.Run(policy, func(t *testing.T) {
			input := request(t)
			input.AllowExec = policy != "no exec"
			if policy == "ask" {
				input.ApprovalPolicy = "ask"
			}
			remote := filepath.Join(t.TempDir(), "remote.git")
			classifiedGit(t, input.Workspace, "init", "-q", "--bare", "-b", "main", remote)
			classifiedGit(t, input.Workspace, "init", "-q", "-b", "main")
			for i, name := range []string{"a.txt", "b.txt"} {
				if err := os.WriteFile(filepath.Join(input.Workspace, name), []byte(name), 0o600); err != nil {
					t.Fatal(err)
				}
				classifiedGit(t, input.Workspace, "add", name)
				classifiedGit(t, input.Workspace, "commit", "-q", "-m", name)
				if i == 0 {
					classifiedGit(t, input.Workspace, "remote", "add", "origin", remote)
					classifiedGit(t, input.Workspace, "push", "-q", "-u", "origin", "main")
				}
			}
			calls := []provider.ToolCall{{ID: "push", Name: "run_command", Arguments: json.RawMessage(`{"argv":["git","push","-q"],"timeout_seconds":30}`)}}
			if policy == "granted" {
				calls = append(calls,
					provider.ToolCall{ID: "script", Name: "run_command", Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","exit 0; make build"],"timeout_seconds":10}`)},
					provider.ToolCall{ID: "force", Name: "run_command", Arguments: json.RawMessage(`{"argv":["git","push","--force"],"timeout_seconds":10}`)})
			}
			var turns atomic.Int32
			engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				if turns.Add(1) == 1 {
					return provider.Turn{ToolCalls: calls}, nil
				}
				return provider.Turn{Text: "done"}, nil
			}})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if policy == "ask" {
				queued := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Kind == "approval_requested" })
				if _, err := engine.DecideApproval(t.Context(), run.ID, approvalInput(queued, "deny")); err != nil {
					t.Fatal(err)
				}
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("run: %+v", final)
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			at := func(match func(core.Event) bool) uint64 {
				for _, event := range events {
					if match(event) {
						return event.Sequence
					}
				}
				return 0
			}
			classified := func(id string) *core.ActionRecord {
				for _, event := range events {
					if event.Kind == "action_classified" && event.Action != nil && event.Action.ToolCallID == id {
						return event.Action
					}
				}
				return nil
			}
			push := classified("push")
			if policy == "no exec" {
				if push != nil {
					t.Fatalf("a call the grants refuse was classified: %+v", push)
				}
				return
			}
			want := map[string]string{"granted": "run", "ask": "ask"}[policy]
			if push == nil || push.Class != "git_push" || push.Handling != want ||
				!slices.Contains(push.Targets, tools.ActionTarget{Kind: "commits", Value: "1", Count: 1}) {
				t.Fatalf("the push was classified as %+v", push)
			}
			started := at(func(e core.Event) bool {
				return e.Kind == "tool_started" && e.ToolCall != nil && e.ToolCall.ID == "push"
			})
			recorded := at(func(e core.Event) bool { return e.Kind == "action_classified" })
			result := at(func(e core.Event) bool { return e.Message != nil && e.Message.ToolCallID == "push" })
			asked := at(func(e core.Event) bool { return e.Kind == "approval_requested" })
			if started == 0 || !(started < recorded && recorded < result) || policy == "ask" && !(recorded < asked && asked < result) {
				t.Fatalf("action_classified is not between the call's start and its result: %d %d %d %d", started, recorded, asked, result)
			}
			if policy == "granted" {
				if script := classified("script"); script == nil || script.Class != "opaque" || script.Handling != "run" {
					t.Fatalf("the make run was classified as %+v", script)
				}
				if force := classified("force"); force != nil {
					t.Fatalf("a call the guard refuses was classified: %+v", force)
				}
			}
		})
	}
}

func TestGoalRecoveryReadsActionClassifiedAsAnObservation(t *testing.T) {
	f := newGoalRecoveryFixtureCase(t, nil, func(input *core.Request) { input.AllowExec = true },
		[]provider.ToolCall{{ID: "write", Name: "write_file", Arguments: json.RawMessage(`{"path":"recovery-private.txt","content":"applied\n"}`)},
			{ID: "script", Name: "run_command", Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","exit 0; make build"],"timeout_seconds":5}`)}})
	_, events, _, err := f.engine.Snapshot(f.goal.UncertainRun, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(events, func(event core.Event) bool { return event.Kind == "action_classified" }) {
		t.Fatal("the fixture did not classify the command")
	}
	review := f.review(t, "classified")
	if slices.ContainsFunc(review.Unconfirmed, func(limit core.GoalRecoveryLimit) bool { return limit.Kind == "unsupported_effect" }) {
		t.Fatalf("a classification counted as an unsupported effect: %+v", review)
	}
}
