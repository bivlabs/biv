package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestGoalCompletionUsesActualChecksReviewAndPolicyAcceptance(t *testing.T) {
	for _, scenario := range []string{"unchanged", "planned-evidence", "changed-after-review", "audit-refusal", "decision-budget", "policy-failure", "memory-apply", "memory-tool", "memory-empty", "memory-partial", "memory-run-budget", "memory-model-budget", "memory-skip", "memory-bad-finish", "memory-bad-policy", "memory-typed", "memory-aar", "memory-aar-forged", "memory-aar-invalid", "memory-aar-invalid-partial"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			goalCompletionScenario(t, scenario)
		})
	}
}

type completedGoalArtifacts struct {
	Directory string
	Goal      core.Goal
}

func goalCompletionScenario(t *testing.T, scenario string) completedGoalArtifacts {
	t.Helper()
	input := request(t)
	modelMaximum := int64(128000)
	if scenario == "memory-apply" {
		input.MaxTokens = 0
	}
	workspace := input.Workspace
	var memorySource memory.Source
	var memoryEngine *core.Engine
	var targetRevision uint64
	var calls atomic.Int32
	adapter := backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
		calls.Add(1)
		if strings.HasPrefix(input.Messages[0].Content, "memory-reflection-fixture") {
			if len(input.Tools) != 0 {
				return provider.Turn{}, fmt.Errorf("reflection exposed tools")
			}
			if strings.HasPrefix(scenario, "memory-aar") {
				reply := aarFixtureReply(t, input)
				if strings.HasPrefix(scenario, "memory-aar-invalid") {
					var proposal struct {
						Version int                       `json:"version"`
						Changes []memory.ExtractionChange `json:"changes"`
						AAR     *memory.AAR               `json:"aar"`
					}
					if err := json.Unmarshal([]byte(reply.Text), &proposal); err != nil {
						t.Fatal(err)
					}
					proposal.AAR.Intended = "The owner requested: \uac80\uc99d\ud574\uc918."
					fact := proposal.Changes[0]
					fact.Type, fact.Name, fact.Subject, fact.Side = "fact", "fact-evidence", "", ""
					proposal.Changes = append(proposal.Changes, fact)
					if scenario == "memory-aar-invalid-partial" {
						proposal.Changes = append(proposal.Changes, memory.ExtractionChange{})
					}
					raw, err := json.Marshal(proposal)
					if err != nil {
						t.Fatal(err)
					}
					reply.Text = string(raw)
				}
				if scenario == "memory-aar-forged" {
					var proposal struct {
						Version int                       `json:"version"`
						Changes []memory.ExtractionChange `json:"changes"`
						AAR     *memory.AAR               `json:"aar"`
					}
					if err := json.Unmarshal([]byte(reply.Text), &proposal); err != nil {
						t.Fatal(err)
					}
					for _, run := range memoryEngine.List() {
						if run.Request.Mode != "work" {
							continue
						}
						_, events, _, err := memoryEngine.Snapshot(run.ID, 0)
						if err != nil {
							t.Fatal(err)
						}
						for _, event := range events {
							if event.Message != nil && event.Message.Role == provider.Assistant && event.Message.Content != "" {
								proposal.Changes = []memory.ExtractionChange{proposed("add", "fact", "fact-unfrozen", "workspace", "observed",
									"The command completed.", memory.ExtractionSource{RunID: string(run.ID), Sequence: event.Sequence})}
							}
						}
					}
					raw, err := json.Marshal(proposal)
					if err != nil {
						t.Fatal(err)
					}
					reply.Text = string(raw)
				}
				return reply, nil
			}
			if input.MaxTokens < 1 || input.MaxTokens > 2048 || scenario == "memory-apply" && input.MaxTokens != 2048 {
				return provider.Turn{}, fmt.Errorf("reflection output limit %d escaped its bound", input.MaxTokens)
			}
			if scenario == "memory-tool" {
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "forbidden-question", Name: "ask_user",
					Arguments: json.RawMessage(`{"title":"Memory","prompt":"May I store this?","options":[],"multi_select":false,"required":true}`)}}}, nil
			}
			if scenario == "memory-typed" {
				return typedReflectionReply(memoryEngine)
			}
			proposal := memory.Proposal{Version: 1, Changes: []memory.ProposedChange{{
				Key: memory.Key{Scope: "workspace", Workspace: workspace, ID: "fixture-memory"}, Content: "A retained inference",
				Metadata: &memory.Metadata{Kind: "inferred", State: "active", Reason: "Source-backed reflection",
					Sources: []memory.Source{memorySource}},
			}}}
			if scenario == "memory-empty" {
				proposal.Changes = []memory.ProposedChange{}
			}
			if scenario == "memory-partial" {
				key := memory.Key{Scope: "workspace", Workspace: workspace, ID: "contended"}
				if _, err := memoryEngine.UpdateMemory(ctx, memory.Change{Key: key, RequestID: "concurrent",
					ExpectedRevision: targetRevision, Content: "Concurrent value"}); err != nil {
					return provider.Turn{}, err
				}
				conflict := proposal.Changes[0]
				conflict.Key, conflict.ExpectedRevision, conflict.Content = key, targetRevision, "Stale replacement"
				last := proposal.Changes[0]
				last.ID, last.Content = "not-attempted", "Must not be written"
				proposal.Changes = append(proposal.Changes, conflict, last)
			}
			raw, err := json.Marshal(proposal)
			return provider.Turn{Text: string(raw)}, err
		}
		if input.Messages[0].Content == "closing-fixture" {
			if scenario == "changed-after-review" {
				if err := os.WriteFile(filepath.Join(workspace, "task.txt"), []byte("changed"), 0600); err != nil {
					return provider.Turn{}, err
				}
			}
			return provider.Turn{Text: "The fixed policy fixture observed the actual check."}, nil
		}
		if len(input.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "check", Name: "run_command",
				Arguments: json.RawMessage(`{"argv":["/usr/bin/printf","checked"],"timeout_seconds":5}`)}}}, nil
		}
		switch input.Messages[0].Content {
		case "audit-refusal":
			return provider.Turn{Text: "All tests pass."}, nil
		case "audit-repair":
			return provider.Turn{Text: "The check completed. 검증했습니다."}, nil
		}
		return provider.Turn{Text: "The check completed."}, nil
	}}
	directory, err := os.MkdirTemp("/tmp", "goal-core-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	config := core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: filepath.Join(directory, "core"), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: modelBackend{info: provider.ModelInfo{Model: input.Model,
			RequestedModel: input.Model, Native: []byte(`{}`), MaxOutputTokens: &modelMaximum},
			countingBackend: countingBackend{compactBackend: compactBackend{backend: adapter}}}}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	memoryEngine = engine
	if scenario == "memory-partial" {
		entry, err := engine.UpdateMemory(t.Context(), memory.Change{Key: memory.Key{Scope: "workspace", Workspace: workspace, ID: "contended"},
			RequestID: "seed", Content: "Original value"})
		if err != nil {
			t.Fatal(err)
		}
		targetRevision = entry.Revision
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := serveGoalCore(t, engine, config)
	input.AllowExec = true
	input.Prompt = "verify-fixture"
	switch scenario {
	case "audit-refusal":
		input.Prompt = scenario
	case "decision-budget":
		input.Prompt = "continue-after-accept"
	case "policy-failure":
		input.Prompt = "fail-after-accept"
	case "memory-apply", "memory-tool", "memory-empty", "memory-partial", "memory-run-budget", "memory-model-budget", "memory-skip", "memory-bad-finish", "memory-bad-policy", "memory-typed", "memory-aar", "memory-aar-forged", "memory-aar-invalid", "memory-aar-invalid-partial":
		input.Prompt, input.MemoryScope, input.AllowMemoryWrite = scenario+"-after-accept", "workspace", true
	}
	input.Evidence = &evidence.Scope{Paths: []string{"task.txt"}}
	if scenario == "memory-aar" {
		input.AllowMemoryWrite = false
	}
	if scenario == "planned-evidence" {
		input.Evidence.GraphPlan = &evidence.GraphPlan{RequiredInputs: []string{"task.txt"}}
	}
	if err := os.WriteFile(filepath.Join(input.Workspace, "task.txt"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	spec := goalSpec(t, engine, input)
	if strings.HasPrefix(scenario, "memory-aar") {
		spec.ModelSlots = []string{"review"}
		if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "review",
			Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"}, SwitchAt: 20, StopAt: 3}}); err != nil {
			t.Fatal(err)
		}
	}
	if strings.HasPrefix(scenario, "memory-") {
		spec.Grants.MemoryWrite = true
		pin := spec.Template.Intent
		memorySource = memory.Source{Workspace: workspace, IntentID: pin.ID, Revision: pin.Revision, SHA256: pin.SHA256}
	}
	if scenario == "decision-budget" {
		spec.Limits.Decisions = 4
	}
	if scenario == "audit-refusal" {
		spec.Limits.Decisions = 10
	}
	if scenario == "memory-run-budget" {
		spec.Limits.Runs = 2
	}
	if scenario == "memory-model-budget" {
		spec.Limits.ModelCalls = 3
	}
	spec.Commands = []core.GoalCommandGrant{{Argv: []string{"/usr/bin/printf", "checked"}}}
	admitted, err := engine.CreateGoal(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, *admitted.Goal, "resume")
	goal := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool {
		return g.State == core.GoalComplete || g.State == core.GoalHeld || g.State == core.GoalIncomplete
	})
	if scenario == "changed-after-review" {
		if goal.State != core.GoalHeld || goal.Operation == nil || goal.Operation.Kind != "accept" ||
			!strings.Contains(goal.Reason, "changed after review") || calls.Load() != 3 {
			t.Fatalf("a changed target was not held at acceptance: %+v", goal)
		}
		for _, run := range engine.List() {
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, event := range events {
				if event.Acceptance != nil {
					t.Fatal("a changed target received an acceptance")
				}
			}
		}
		return completedGoalArtifacts{}
	}
	if scenario == "audit-refusal" {
		auditRefusalOutcome(t, engine, goal)
		return completedGoalArtifacts{}
	}
	decisions := 5
	runs, modelCalls := 2, 3
	if scenario == "decision-budget" {
		decisions = 4
	}
	if strings.HasPrefix(scenario, "memory-") {
		runs, modelCalls = 3, 4
		decisions = 7
		if scenario == "memory-tool" {
			decisions = 5
		}
		if scenario == "memory-run-budget" {
			runs, modelCalls, decisions = 2, 3, 5
		}
		if scenario == "memory-model-budget" {
			modelCalls, decisions = 3, 5
		}
		if scenario == "memory-skip" {
			decisions = 6
		}
	}
	if goal.State != core.GoalComplete || goal.Usage.Runs != runs || goal.Usage.ModelCalls != modelCalls ||
		goal.Usage.Decisions != decisions || int(calls.Load()) != modelCalls {
		t.Fatalf("goal completion did not follow actual evidence: goal=%+v calls=%d", goal, calls.Load())
	}
	if scenario == "planned-evidence" {
		for _, run := range engine.List() {
			if run.Request.Mode != "work" {
				continue
			}
			if run.Request.Evidence == nil || run.Request.Evidence.TemplateSHA256 == "" {
				t.Fatal("automatic Work was accepted without its template evidence binding")
			}
			receipt := runEvent(t, engine, run.ID, func(event core.Event) bool { return event.Kind == "workspace_baseline" })
			if receipt.Workspace == nil || receipt.Workspace.Manifest == nil || receipt.Workspace.PlanSHA256 == "" {
				t.Fatal("automatic Work has no retrievable source inventory")
			}
		}
	}
	if strings.HasPrefix(scenario, "memory-") {
		if goal.Memory == nil {
			t.Fatal("memory outcome was lost behind task completion")
		}
		entry, err := engine.Memory.Get(memory.Key{Scope: "workspace", Workspace: workspace, ID: "fixture-memory"})
		if scenario == "memory-aar-forged" {
			if goal.Memory.State != "failed" || len(goal.Memory.Items) != 1 || !strings.Contains(goal.Memory.Items[0].Error, "source_not_granted") {
				t.Fatalf("AAR used unfrozen evidence: %+v", goal.Memory)
			}
		} else if strings.HasPrefix(scenario, "memory-aar-invalid") {
			state, count, reason := "applied", 2, ""
			if scenario == "memory-aar-invalid-partial" {
				state, count, reason = "partial", 3, "some proposed changes were rejected"
			}
			want := core.GoalMemoryAARError{Rule: "A1", Section: "intended", Check: "cjk"}
			if goal.Memory.State != state || goal.Memory.Reason != reason || goal.Memory.AAR != nil ||
				goal.Memory.AARError == nil || *goal.Memory.AARError != want ||
				goal.Memory.Counts == nil || goal.Memory.Counts.Self == nil || goal.Memory.Counts.Self.Sustain != 1 ||
				len(goal.Memory.Items) != count || goal.Memory.Items[0].Status != "held" || goal.Memory.Items[1].Status != "adopted" {
				t.Fatalf("invalid AAR discarded valid changes: %+v", goal.Memory)
			}
			fact, err := engine.Memory.Get(memory.Key{Scope: "workspace", Workspace: workspace, ID: "fact-evidence"})
			if err != nil || fact.Content != "Concrete evidence makes completion reports useful." {
				t.Fatalf("valid fact was not persisted: %+v %v", fact, err)
			}
			if count == 3 && goal.Memory.Items[2].Status != "rejected" {
				t.Fatalf("invalid change was not rejected: %+v", goal.Memory.Items)
			}
		} else if scenario == "memory-aar" {
			if goal.Memory.State != "applied" || goal.Memory.AAR == nil || goal.Memory.AAR.Intended != "The command should pass." ||
				goal.Memory.Counts == nil || goal.Memory.Counts.Self == nil || goal.Memory.Counts.Self.Sustain != 1 ||
				len(goal.Memory.Items) != 1 || goal.Memory.Items[0].Status != "held" {
				t.Fatalf("AAR report missing: %+v", goal.Memory)
			}
		} else if scenario == "memory-typed" {
			typed, err := engine.Memory.Get(memory.Key{Scope: "workspace", Workspace: workspace, ID: "fact-fixture-check"})
			if err != nil || goal.Memory.State != "applied" || len(goal.Memory.Items) != 1 || goal.Memory.Items[0].Status != "adopted" ||
				!typed.Metadata.Typed() || typed.Metadata.Sources[0].Speaker != "tool" || typed.Metadata.Sources[0].Quote != "checked" ||
				typed.Origin.Kind != "goal_policy" || typed.Origin.GoalID != goal.ID {
				t.Fatalf("typed reflection skipped the decision path: %+v %+v %v", goal.Memory, typed, err)
			}
		} else if scenario == "memory-apply" || scenario == "memory-partial" || scenario == "memory-bad-finish" || scenario == "memory-bad-policy" {
			state := "applied"
			if scenario == "memory-partial" {
				state = "partial"
			}
			if err != nil || goal.Memory.State != state || entry.Origin.Kind != "goal_policy" || entry.Origin.GoalID != goal.ID ||
				entry.Origin.RunID != string(goal.Memory.ReflectionRunID) || entry.Content != "A retained inference" {
				t.Fatalf("reflection was not recorded with runtime provenance: %+v %+v %v", goal.Memory, entry, err)
			}
		} else if scenario == "memory-skip" {
			if !errors.Is(err, memory.ErrNotFound) || goal.Memory.State != "skipped" || goal.Memory.Reason == "" {
				t.Fatalf("unapplied proposal still appears pending or applied: %+v %v", goal.Memory, err)
			}
		} else if scenario == "memory-empty" {
			if !errors.Is(err, memory.ErrNotFound) || goal.Memory.State != "no_changes" {
				t.Fatalf("empty proposal invented memory: %+v %v", goal.Memory, err)
			}
		} else if !errors.Is(err, memory.ErrNotFound) || goal.Memory.State != "failed" {
			t.Fatalf("forbidden reflection tool was reported as successful memory: %+v %v", goal.Memory, err)
		}
		if scenario == "memory-partial" {
			items := goal.Memory.Items
			if len(items) != 3 || items[0].State != "applied" || items[1].State != "conflict" || items[2].State != "not_attempted" {
				t.Fatalf("partial memory outcomes were flattened: %+v", items)
			}
			current, err := engine.Memory.Get(memory.Key{Scope: "workspace", Workspace: workspace, ID: "contended"})
			if err != nil || current.Content != "Concurrent value" {
				t.Fatalf("stale target was overwritten: %+v %v", current, err)
			}
			if _, err := engine.Memory.Get(memory.Key{Scope: "workspace", Workspace: workspace, ID: "not-attempted"}); !errors.Is(err, memory.ErrNotFound) {
				t.Fatalf("batch continued after conflict: %v", err)
			}
		}
	}
	if scenario == "decision-budget" || scenario == "policy-failure" {
		if goal.Completion == nil || goal.Completion.Reason == "" || goal.LastResult == nil ||
			goal.LastResult.Kind != "finish" || goal.LastResult.Outcome != "succeeded" {
			t.Fatalf("accepted completion lost its continuation receipt: %+v", goal)
		}
	}
	acceptances := 0
	for _, run := range engine.List() {
		_, events, _, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		expectedState := core.Completed
		if (scenario == "memory-tool" || scenario == "memory-model-budget") && run.Request.Goal != nil && run.Request.Goal.Purpose == "memory_reflection" {
			expectedState = core.Failed
		}
		if run.State != expectedState || run.Request.Goal == nil || run.Request.Goal.ID != goal.ID {
			t.Fatalf("unowned or unsuccessful run: %+v", run)
		}
		for _, event := range events {
			if run.Request.Goal.Purpose == "memory_reflection" && (event.Kind == "tool_started" || event.Question != nil || event.TaskResult != nil) {
				t.Fatal("reflection executed a tool, asked a question or delegated")
			}
			if event.ApprovalDecision != nil {
				t.Fatal("a routine check manufactured operator approval")
			}
			if a := event.Acceptance; a != nil {
				acceptances++
				if a.Source != "goal_policy" || a.HumanIdentity != "unverified" || a.GoalID != goal.ID ||
					a.PolicySHA256 != goal.Policy.SHA256 || a.ComparisonRunID == "" || a.TargetSHA256 == "" {
					t.Fatalf("acceptance attribution is false or incomplete: %+v", a)
				}
				review := events[a.ReviewSequence-1].Review
				if review == nil || len(review.Checks) != 1 || review.Checks[0].Binding != "same_observed_state" ||
					string(review.Checks[0].Receipt.Output) != "checked" {
					t.Fatalf("acceptance did not cite the real unchanged-target command: %+v", review)
				}
			}
		}
	}
	if acceptances != 1 || !strings.Contains(string(goal.Intent.Change.Document), "9007199254740993") {
		t.Fatalf("acceptance count or original intent payload lost: %d %s", acceptances, goal.Intent.Change.Document)
	}
	return completedGoalArtifacts{Directory: config.Directory, Goal: goal}
}

func auditRefusalOutcome(t *testing.T, engine *core.Engine, goal core.Goal) {
	t.Helper()
	events, _, err := engine.GoalEvents(t.Context(), goal.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var refused, accepted int
	for _, event := range events {
		if event.Goal != nil && event.Goal.State == core.GoalHeld {
			t.Fatalf("the audit refusal held the goal for the owner: %+v", event.Goal)
		}
		result := event.Result
		if event.Kind != "operation_result" || result == nil || result.Kind != "accept" {
			continue
		}
		if result.Outcome == "succeeded" {
			accepted++
			continue
		}
		refused++
		if len(result.Audit) != 1 || result.Audit[0].Kind != "unbacked_claim" || result.Audit[0].Claim != "test" ||
			result.Audit[0].Text != "All tests pass" || result.Audit[0].RunID == "" ||
			!strings.Contains(result.Error, "completion audit") || event.Goal.State != core.GoalActive {
			t.Fatalf("the refusal did not carry the audit findings: %+v %+v", result, event.Goal)
		}
	}
	if refused != 1 || accepted != 1 || goal.State != core.GoalComplete || goal.Usage.Runs != 4 {
		t.Fatalf("acceptance was not refused once and accepted after a clean run: refused=%d accepted=%d %+v", refused, accepted, goal)
	}
}

func serveGoalCore(t *testing.T, engine *core.Engine, config core.Config) context.Context {
	t.Helper()
	listener, release, err := server.Listen(config.Directory)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- (&server.Server{Engine: engine, Control: config.Control}).Serve(ctx, listener, func() error { close(ready); return nil })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("goal core server did not stop")
		}
		if err := release(); err != nil {
			t.Error(err)
		}
	})
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return ctx
}

func typedReflectionReply(engine *core.Engine) (provider.Turn, error) {
	for _, run := range engine.List() {
		if run.Request.Mode != "work" || run.Request.Goal == nil {
			continue
		}
		_, events, _, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			return provider.Turn{}, err
		}
		for _, event := range events {
			if event.Message == nil || event.Message.Role != provider.ToolRole || !strings.Contains(event.Message.Content, "checked") {
				continue
			}
			start := len([]rune(event.Message.Content[:strings.Index(event.Message.Content, "checked")]))
			change := memory.ExtractionChange{Op: "add", Type: "fact", Name: "fact-fixture-check", Scope: "workspace", Kind: "observed",
				Content: "The fixture check prints its marker.", Reason: "Observed command output",
				Sources: []memory.ExtractionSource{{RunID: string(run.ID), Sequence: event.Sequence, Start: start, End: start + len("checked")}}}
			raw, err := json.Marshal(map[string]any{"version": memory.ExtractionVersion, "changes": []memory.ExtractionChange{change}})
			return provider.Turn{Text: string(raw)}, err
		}
	}
	return provider.Turn{}, fmt.Errorf("the goal's build run has no command result")
}
