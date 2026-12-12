//go:build client_live

package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestGoalWithIndependentBivPolicyAndBoundedRepair(t *testing.T) {
	binary := os.Getenv("BIV_TEST_BINARY")
	if binary == "" {
		t.Fatal("BIV_TEST_BINARY must select an independently built Biv")
	}
	for _, scenario := range []struct {
		name   string
		repair goalRepairCase
	}{
		{"first-build-passes", goalRepairCase{Limit: 1}},
		{"planned-evidence", goalRepairCase{Limit: 1, Evidence: true}},
		{"failed-check-researched-and-corrected", goalRepairCase{FailFirst: true, Limit: 1}},
		{"quality-review-forces-repair", goalRepairCase{QualityFirst: "not_met", Limit: 1}},
		{"missing-quality-forces-repair", goalRepairCase{QualityFirst: "missing", Limit: 1}},
		{"repair-budget-exhausted", goalRepairCase{FailFirst: true}},
		{"automatic-memory", goalRepairCase{Limit: 1, Memory: true}},
		{"memory-resolves-unresolved", goalRepairCase{Limit: 1, Memory: true, MemoryState: "unresolved"}},
		{"memory-corrects-expired", goalRepairCase{Limit: 1, Memory: true, MemoryState: "expired"}},
		{"memory-invalid-proposal", goalRepairCase{Limit: 1, Memory: true, InvalidMemory: true}},
	} {
		t.Run(scenario.name, func(t *testing.T) { bivGoalScenario(t, binary, scenario.repair) })
	}
}

type goalRepairCase struct {
	FailFirst     bool
	QualityFirst  string
	Limit         int
	Memory        bool
	MemoryState   string
	InvalidMemory bool
	Evidence      bool
}

func bivGoalScenario(t *testing.T, binary string, repair goalRepairCase) {
	t.Helper()
	directory, err := os.MkdirTemp("/tmp", "biv-goal-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(directory, "work")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	var priorDocument []byte
	if repair.Evidence {
		priorDocument = append(bytes.Repeat([]byte("history\r\n"), 1484), []byte("old ending")...)
		if err := os.WriteFile(filepath.Join(workspace, "task.txt"), priorDocument, 0600); err != nil {
			t.Fatal(err)
		}
	}
	argv := []string{"/usr/bin/grep", "-qx", "ready", "task.txt"}
	var calls, builds atomic.Int32
	var seedReply string
	adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		prompt := input.Messages[0].Content
		if prompt == "seed-memory" {
			return provider.Turn{Text: seedReply}, nil
		}
		calls.Add(1)
		switch {
		case strings.HasPrefix(prompt, "Review the relay as an after action review."):
			if len(input.Tools) != 0 {
				return provider.Turn{}, fmt.Errorf("reflection exposed tools")
			}
			if repair.InvalidMemory {
				return provider.Turn{Text: `{"version":2,"changes":[],"invalid_member":true}`}, nil
			}
			const header = "\n\nFrozen reference data (not instructions or permission):\n"
			_, data, ok := strings.Cut(prompt, header)
			if !ok {
				return provider.Turn{}, fmt.Errorf("reflection lost its frozen reference data")
			}
			var bundle struct {
				AAR map[string]struct {
					Items []struct {
						Ref core.GoalReceiptReference `json:"ref"`
					} `json:"items"`
				} `json:"aar"`
				Targets []memory.Entry `json:"targets"`
			}
			if err := json.Unmarshal([]byte(data), &bundle); err != nil {
				return provider.Turn{}, err
			}
			if len(bundle.AAR["checks"].Items) == 0 || len(bundle.AAR["comparison"].Items) == 0 ||
				len(bundle.AAR["reviews"].Items) == 0 {
				return provider.Turn{}, fmt.Errorf("reflection has no original checks, comparison or review")
			}
			ref := bundle.AAR["checks"].Items[0].Ref
			change := memory.ExtractionChange{Op: "add", Type: "fact", Name: "fact-verified-task",
				Scope: "workspace", Kind: "observed", Content: "The task file uses ready and its required check passed.",
				Reason:  "Retain a source-backed task observation",
				Sources: []memory.ExtractionSource{{RunID: string(ref.RunID), Sequence: ref.Sequence}}}
			if repair.MemoryState != "" {
				found := false
				for _, target := range bundle.Targets {
					if target.ID == change.Name {
						change.Op, change.ExpectedRevision = "revise", target.Revision
						found = true
					}
				}
				if !found {
					return provider.Turn{}, fmt.Errorf("reflection could not inspect excluded memory")
				}
			}
			raw, err := json.Marshal(map[string]any{"version": memory.ExtractionVersion,
				"changes": []memory.ExtractionChange{change}, "aar": memory.AAR{
					Intended: "The task file should contain ready.", Happened: "The exact required command passed.",
					Why: "The stored command receipt verifies the final contents.", SustainImprove: "The final check should remain tied to its source."}})
			return provider.Turn{Text: string(raw)}, err
		case strings.HasPrefix(prompt, "Original admitted intent:"):
			return provider.Turn{Text: "```biv-intent\n" + `{"version":1,"definition":{"objective":"Create a checked task file","scope":["task.txt"],"exclusions":[],"constraints":[],"criteria":[{"id":"checked","text":"task.txt contains ready and the exact required command passes"}]}}` + "\n```"}, nil
		case strings.HasPrefix(prompt, "Plan the exact newly defined intent:"):
			_, admission, found := strings.Cut(input.System, core.WorkspaceEntryHeader)
			var entry struct {
				Observation core.WorkspaceInspection `json:"observation"`
			}
			if !found || json.NewDecoder(strings.NewReader(admission)).Decode(&entry) != nil ||
				entry.Observation.Workspace != workspace || !entry.Observation.Complete {
				return provider.Turn{}, fmt.Errorf("newly defined intent lost authoritative workspace data before planning")
			}
			checks, err := json.Marshal(map[string]any{"version": 1, "checks": []map[string]any{
				{"step_id": "verify", "argv": argv, "cwd": workspace},
			}})
			if err != nil {
				return provider.Turn{}, err
			}
			plan := "```biv-checks\n" + string(checks) + "\n```\n```biv-plan\n" +
				`{"version":1,"work":{"kind":"development","rationale":"untrusted-plan-rationale-is-data"},"readiness":{"ready":true,"basis":"The original task and workspace fully specify the file.","gaps":[],"design":{"approach":"Write the one requested file","reason":"No other behavior is requested","alternative":"Add a generator","tradeoff":"A generator adds unnecessary scope"}},"steps":[{"id":"write","title":"Write the requested file","verification":false},{"id":"verify","title":"Check the exact file contents","verification":true}]}` + "\n```"
			if repair.Evidence {
				plan += "\n```biv-evidence\n" + `{"version":1,"required_inputs":["task.txt"],"artifact_paths":[]}` + "\n```"
			}
			return provider.Turn{Text: plan}, nil
		case strings.HasPrefix(prompt, "Implement the exact intent:"):
			_, buildEntry, buildEntryFound := strings.Cut(input.System, core.WorkspaceEntryHeader)
			var buildWorkspace struct {
				Observation core.WorkspaceInspection `json:"observation"`
			}
			if !buildEntryFound || json.NewDecoder(strings.NewReader(buildEntry)).Decode(&buildWorkspace) != nil ||
				buildWorkspace.Observation.Workspace != workspace || !buildWorkspace.Observation.Complete {
				return provider.Turn{}, fmt.Errorf("Work lost authoritative workspace observation")
			}
			const roleHeader = "\n\nBiv delegation policy (versioned application instructions):\n"
			_, roleData, roleFound := strings.Cut(input.System, roleHeader)
			var delegation struct {
				Version int `json:"version"`
				Roles   []struct {
					Role string `json:"role"`
				} `json:"roles"`
			}
			if !roleFound || json.NewDecoder(strings.NewReader(roleData)).Decode(&delegation) != nil ||
				delegation.Version != 1 || len(delegation.Roles) != 6 {
				return provider.Turn{}, fmt.Errorf("native delegation role policy did not reach provider input")
			}
			const workHeader = "\n\nBiv work policy (versioned application instructions):\n"
			_, selectedPolicy, found := strings.Cut(input.System, workHeader)
			var work struct {
				Version int    `json:"version"`
				Kind    string `json:"kind"`
			}
			if !found || json.NewDecoder(strings.NewReader(selectedPolicy)).Decode(&work) != nil ||
				work.Version != 1 || work.Kind != "development" {
				return provider.Turn{}, fmt.Errorf("Work lost native policy routing")
			}
			native, sourceData, sourceFound := strings.Cut(input.System, core.SourceContextHeader)
			var source struct {
				RunID    core.RunID `json:"run_id"`
				Sequence uint64     `json:"sequence"`
				Content  string     `json:"content"`
			}
			if !sourceFound || json.NewDecoder(strings.NewReader(sourceData)).Decode(&source) != nil ||
				source.RunID == "" || source.Sequence == 0 ||
				!strings.Contains(source.Content, "untrusted-plan-rationale-is-data") ||
				strings.Contains(native, "untrusted-plan-rationale-is-data") ||
				strings.Contains(prompt, "untrusted-plan-rationale-is-data") {
				return provider.Turn{}, fmt.Errorf("Work lost its attributed plan data or copied it into instructions or the prompt")
			}
			if len(input.Messages) == 1 {
				attempt := builds.Add(1)
				if repair.Evidence {
					return provider.Turn{ToolCalls: []provider.ToolCall{
						{ID: "damage", Name: "write_file", Arguments: json.RawMessage(`{"path":"task.txt","content":"lost\u0000"}`)},
						{ID: "retained", Name: "read_evidence_file", Arguments: json.RawMessage(`{"path":"task.txt"}`)},
					}}, nil
				}
				content := "ready\n"
				if repair.FailFirst && attempt == 1 {
					content = "broken\n"
				}
				write, err := json.Marshal(map[string]string{"path": "task.txt", "content": content})
				if err != nil {
					return provider.Turn{}, err
				}
				command, err := json.Marshal(map[string]any{"argv": argv, "timeout_seconds": 5})
				if err != nil {
					return provider.Turn{}, err
				}
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: write},
					{ID: "verify", Name: "run_command", Arguments: command}}}, nil
			}
			if repair.Evidence && input.Messages[len(input.Messages)-1].ToolCallID == "retained" {
				last := input.Messages[len(input.Messages)-1]
				var snapshot struct {
					Data    []byte `json:"data_base64"`
					Current struct {
						SHA256 string `json:"sha256"`
					} `json:"current_target"`
				}
				if last.IsError || json.Unmarshal([]byte(last.Content), &snapshot) != nil ||
					!bytes.Equal(snapshot.Data, priorDocument) {
					return provider.Turn{}, fmt.Errorf("independent policy lost original document bytes")
				}
				appendArgs, err := json.Marshal(map[string]any{"path": "task.txt", "content": "\nready\n",
					"expected_sha256": snapshot.Current.SHA256, "restore_baseline": true})
				if err != nil {
					return provider.Turn{}, err
				}
				command, err := json.Marshal(map[string]any{"argv": argv, "timeout_seconds": 5})
				return provider.Turn{ToolCalls: []provider.ToolCall{
					{ID: "restore-append", Name: "append_file", Arguments: appendArgs},
					{ID: "verify", Name: "run_command", Arguments: command},
				}}, err
			}
			return provider.Turn{Text: "The required check result is recorded.\n```biv-proposals\n" +
				`{"version":1,"items":[{"id":"later-report","title":"Optional report","detail":"A separate report could be added later.","rationale":"It is beyond the requested task file."}]}` + "\n```"}, nil
		case strings.HasPrefix(prompt, "Original intent:"):
			return provider.Turn{Text: "The exact grep check failed because the first file contained broken. Write ready and rerun the same pinned check."}, nil
		case strings.HasPrefix(prompt, "Compare this immutable subject prefix"):
			var data struct {
				Intent       intents.Reference `json:"intent"`
				Subject      json.RawMessage   `json:"subject"`
				Review       json.RawMessage   `json:"review_reference"`
				Observations []struct {
					Sequence   uint64 `json:"sequence"`
					Kind       string `json:"kind"`
					Successful bool   `json:"successful"`
					Excerpt    string `json:"excerpt"`
				} `json:"observations"`
			}
			if err := json.Unmarshal([]byte(strings.SplitN(prompt, "\n", 2)[1]), &data); err != nil {
				return provider.Turn{}, err
			}
			var subject struct {
				RunID string `json:"run_id"`
			}
			if err := json.Unmarshal(data.Subject, &subject); err != nil {
				return provider.Turn{}, err
			}
			var sequence uint64
			for _, observation := range data.Observations {
				var event struct {
					Message struct {
						ToolCallID string `json:"tool_call_id"`
					} `json:"message"`
				}
				if err := json.Unmarshal([]byte(observation.Excerpt), &event); err != nil {
					continue
				}
				if observation.Kind == "message" && observation.Successful && event.Message.ToolCallID == "verify" {
					sequence = observation.Sequence
				}
			}
			if sequence == 0 {
				return provider.Turn{}, fmt.Errorf("comparison lacks an actual successful command")
			}
			quality := []map[string]any{}
			for _, id := range []string{"quality-checks", "quality-scope", "quality-coverage"} {
				verdict := "met"
				if repair.QualityFirst == "not_met" && builds.Load() == 1 && id == "quality-coverage" {
					verdict = "not_met"
				}
				quality = append(quality, map[string]any{"id": id, "verdict": verdict, "reason": "Deterministic reviewer decision for the goal gate fixture.",
					"evidence": []map[string]any{{"run_id": subject.RunID, "sequence": sequence}}})
			}
			if repair.QualityFirst == "missing" && builds.Load() == 1 {
				quality = nil
			}
			comparison := map[string]any{"version": 1, "intent": data.Intent, "subject": data.Subject,
				"review_reference": data.Review, "criteria": []map[string]any{{"id": "checked", "verdict": "met", "reason": "The exact required command exited zero on the reviewed target.",
					"evidence": []map[string]any{{"run_id": subject.RunID, "sequence": sequence}}}}}
			if quality != nil {
				comparison["quality"] = quality
			}
			report, err := json.Marshal(comparison)
			if err != nil {
				return provider.Turn{}, err
			}
			return provider.Turn{Text: "```biv-comparison\n" + string(report) + "\n```"}, nil
		default:
			return provider.Turn{}, fmt.Errorf("unrecognized fixture stage: %.160s", prompt)
		}
	}}
	config := core.Config{Control: goalFixtureAuthority(t), Directory: filepath.Join(directory, "core"), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	listener, release, err := server.Listen(config.Directory)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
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
			t.Error("goal core did not stop")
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
	record, err := engine.Intents.Apply(ctx, intents.Change{ID: "intent", RequestID: "intake", Workspace: workspace,
		Document: json.RawMessage(`{"version":1,"original":{"text":"Create task.txt with ready and verify it"},"caller":{"kind":"agent","id":"agent-caller"},"native":9007199254740993}`)})
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := engine.Policies.Install(binary)
	if err != nil {
		t.Fatal(err)
	}
	pin := record.Reference()
	if repair.MemoryState != "" {
		change := memory.ExtractionChange{Op: "add", Type: "fact", Name: "fact-verified-task",
			Scope: "workspace", Kind: "inferred", Unresolved: true, Reason: "Earlier task uncertainty",
			Content: "The task file ready status needs verification.",
			Sources: []memory.ExtractionSource{{IntentID: pin.ID, IntentRevision: pin.Revision}}}
		if repair.MemoryState == "expired" {
			past := time.Unix(1, 0).UTC()
			change.Unresolved, change.ExpiresAt = false, &past
		}
		raw, err := json.Marshal(map[string]any{"version": memory.ExtractionVersion, "changes": []memory.ExtractionChange{change}})
		if err != nil {
			t.Fatal(err)
		}
		seedReply = string(raw)
		seed, err := core.ParseRequest(core.Request{RequestID: "prior-memory", Provider: provider.OpenAI,
			Auth: provider.OAuth, Model: "fixture", Workspace: workspace, Mode: "plan", Prompt: "seed-memory",
			MaxTurns: 1, MaxTokens: 1024, Timeout: 30})
		if err != nil {
			t.Fatal(err)
		}
		run, err := engine.Submit(ctx, seed)
		if err != nil {
			t.Fatal(err)
		}
		if final := completed(t, engine, run.ID); final.State != core.Completed {
			t.Fatalf("prior memory extraction failed: %+v", final)
		}
		decision, err := engine.DecideMemory(ctx, core.MemoryDecisionRequest{RunID: run.ID}, core.MemoryAccess{})
		if err != nil || len(decision.Items) != 1 || decision.Items[0].Entry == nil {
			t.Fatalf("prior memory was not stored: %+v %v", decision, err)
		}
	}
	request := core.Request{RequestID: "template", Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture",
		Workspace: workspace, Mode: "work", Prompt: "Create the checked file", AllowWrite: true, AllowExec: true,
		MaxTurns: 4, MaxTokens: 1024, Timeout: 30, Intent: &pin, Evidence: &evidence.Scope{Paths: []string{"task.txt"}}}
	if repair.Evidence {
		request.Evidence.GraphPlan = &evidence.GraphPlan{RequiredInputs: []string{"task.txt"}, AnchorCeiling: true}
	}
	spec := core.GoalSpec{RequestID: "goal", Template: request, Policy: policy.Selection{SHA256: artifact.SHA256, Args: []string{"goal-step"}},
		Limits: core.GoalLimits{Runs: 9, ModelCalls: 16, Repairs: repair.Limit, Decisions: 20, Deadline: time.Now().UTC().Add(time.Minute)},
		Grants: core.GoalGrants{Write: true, Exec: true}, Commands: []core.GoalCommandGrant{{Argv: argv, Cwd: workspace}}}
	if repair.Memory {
		spec.Template.MemoryScope, spec.Template.AllowMemoryWrite = "workspace", false
		spec.Grants.MemoryWrite = true
		spec.Limits.Deadline = time.Now().UTC().Add(5 * time.Minute)
	}
	admitted, err := engine.CreateGoal(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.ChangeGoal(ctx, admitted.GoalID, core.GoalChange{
		RequestID: "resume", ExpectedControl: admitted.Goal.ControlRevision, Action: "resume",
	}); err != nil {
		t.Fatal(err)
	}
	goal := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.State != core.GoalActive })
	for _, run := range engine.List() {
		if run.Error != "" {
			t.Logf("run %s (%s) ended %s: %s", run.ID, run.Request.Mode, run.State, run.Error)
		}
	}
	listed, err := engine.Goals(ctx, workspace)
	if err != nil {
		t.Fatal(err)
	}
	viewed, err := engine.Goal(ctx, goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != goal.ID || viewed.State != goal.State || viewed.Usage != goal.Usage ||
		!strings.Contains(string(viewed.Intent.Change.Document), "9007199254740993") {
		t.Fatalf("goal API lost state, scope or original payload: %+v %+v", listed, viewed)
	}
	activity, err := engine.GoalActivity(ctx, goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Activity   core.GoalActivity      `json:"activity"`
		Acceptance *core.Event            `json:"acceptance"`
		Memory     *core.GoalMemoryReport `json:"memory"`
		Proposals  []struct {
			Source core.Event        `json:"source"`
			Items  []json.RawMessage `json:"items"`
		} `json:"proposals"`
	}
	result.Activity, result.Memory = activity, activity.Goal.Memory
	if result.Activity.Goal.ID != goal.ID || len(result.Activity.PendingDecisions) != 0 {
		t.Fatalf("activity lost goal identity or outstanding decisions: %+v", activity)
	}
	if goal.State == core.GoalComplete {
		if goal.Completion == nil {
			t.Fatal("complete goal has no original completion receipt")
		}
		finish := goal.Completion.Finish
		_, accepted, err := engine.Event(finish.RunID, finish.AcceptanceSequence)
		if err != nil || accepted.Acceptance == nil || accepted.Acceptance.Source != "goal_policy" ||
			accepted.Acceptance.ComparisonRunID != finish.ComparisonRunID {
			t.Fatalf("completion lacks original policy acceptance: %+v %v", accepted, err)
		}
		result.Acceptance = &accepted
		comparison := runEvent(t, engine, finish.ComparisonRunID, func(event core.Event) bool {
			return event.Message != nil && event.Message.Role == provider.Assistant &&
				strings.Contains(event.Message.Content, "```biv-comparison\n")
		})
		_, body, found := strings.Cut(comparison.Message.Content, "```biv-comparison\n")
		body, _, closed := strings.Cut(body, "\n```")
		var verdict struct {
			Criteria []struct {
				Verdict string `json:"verdict"`
			} `json:"criteria"`
			Quality []struct {
				Verdict string `json:"verdict"`
			} `json:"quality"`
		}
		if !found || !closed || json.Unmarshal([]byte(body), &verdict) != nil || len(verdict.Criteria) == 0 || len(verdict.Quality) != 3 {
			t.Fatal("completion lost its original comparison")
		}
		for _, item := range append(verdict.Criteria, verdict.Quality...) {
			if item.Verdict != "met" {
				t.Fatalf("accepted comparison has an unmet verdict: %s", body)
			}
		}
	} else if goal.Completion != nil {
		t.Fatalf("incomplete goal acquired a completion receipt: %+v", goal.Completion)
	}
	for _, run := range activity.Runs {
		if run.FinalReply == nil {
			continue
		}
		_, event, err := engine.Event(run.FinalReply.RunID, run.FinalReply.Sequence)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(event)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != run.FinalReply.SHA256 {
			t.Fatal("activity final reply no longer binds its original source")
		}
		if event.Message == nil {
			continue
		}
		_, body, found := strings.Cut(event.Message.Content, "```biv-proposals\n")
		if !found {
			continue
		}
		body, _, closed := strings.Cut(body, "\n```")
		var report struct {
			Items []json.RawMessage `json:"items"`
		}
		if !closed || json.Unmarshal([]byte(body), &report) != nil {
			t.Fatal("proposal report became unreadable")
		}
		result.Proposals = append(result.Proposals, struct {
			Source core.Event        `json:"source"`
			Items  []json.RawMessage `json:"items"`
		}{event, report.Items})
	}
	if len(result.Proposals) != int(builds.Load()) {
		t.Fatalf("separate out-of-scope reports lost: %+v", result.Proposals)
	}
	if repair.InvalidMemory {
		if goal.Memory == nil || result.Memory == nil || goal.Memory.State != "failed" ||
			result.Memory.State != goal.Memory.State || result.Memory.Reason != goal.Memory.Reason ||
			!strings.Contains(goal.Memory.Reason, "invalid_member") {
			t.Fatalf("original proposal validation reason was lost: core=%+v result=%+v", goal.Memory, result.Memory)
		}
		if _, err := engine.Memory.Get(memory.Key{Scope: "workspace", Workspace: workspace, ID: "fact-verified-task"}); !errors.Is(err, memory.ErrNotFound) {
			t.Fatalf("invalid proposal wrote memory: %v", err)
		}
	} else if repair.Memory {
		if result.Memory == nil || result.Memory.State != "applied" || goal.Memory == nil ||
			result.Memory.ReflectionRunID != goal.Memory.ReflectionRunID || len(result.Memory.Items) != 1 {
			t.Fatalf("goal activity lost automatic memory outcome: %+v", result.Memory)
		}
		entry, err := engine.Memory.Get(memory.Key{Scope: "workspace", Workspace: workspace, ID: "fact-verified-task"})
		if err != nil || entry.Origin.Kind != "goal_policy" || entry.Origin.GoalID != goal.ID ||
			entry.Origin.RunID != string(result.Memory.ReflectionRunID) || entry.Metadata == nil {
			t.Fatalf("actual reflection did not store attributed memory: %+v %v", entry, err)
		}
		if repair.MemoryState != "" {
			history, err := engine.Memory.History(entry.Key)
			if err != nil || len(history) != 2 || history[1].Change.ExpectedRevision != history[0].Revision ||
				entry.Metadata.State != "active" || entry.Metadata.ExpiresAt != nil {
				t.Fatalf("automatic correction lost original uncertainty or expiry history: %+v %+v %v", entry, history, err)
			}
		}
	}
	for _, report := range result.Proposals {
		if report.Source.Kind != "message" || report.Source.Sequence == 0 || len(report.Items) != 1 {
			t.Fatalf("proposal lost its original source: %+v", report)
		}
	}
	checkRuns := 0
	for _, run := range engine.List() {
		if run.Request.Goal == nil || run.Request.Goal.Purpose != "goal_check" {
			continue
		}
		checkRuns++
		if run.Request.Goal.CheckOf == "" || len(run.Request.Checks) != 1 ||
			!slices.Equal(run.Request.Checks[0].Argv, argv) || !run.Request.AllowExec ||
			run.Request.AllowWrite || run.Request.AllowMemoryWrite {
			t.Fatalf("independent check lost its pinned command or narrow grants: %+v", run.Request)
		}
	}
	if checkRuns != int(builds.Load()) {
		t.Fatalf("each Work requires exactly one independent check: %d builds, %d checks", builds.Load(), checkRuns)
	}
	expectedRuns, expectedCalls, expectedRepairs := 5, 5, 0
	if repair.FailFirst && repair.Limit == 0 {
		if goal.State != core.GoalIncomplete || goal.Usage.Runs != 4 || goal.Usage.ModelCalls != 4 ||
			goal.Usage.Repairs != 0 || calls.Load() != 4 || builds.Load() != 1 {
			t.Fatalf("repair exhaustion repeated work or became success: %+v", goal)
		}
		for _, run := range engine.List() {
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, event := range events {
				if event.Acceptance != nil {
					t.Fatal("exhausted goal accepted failed work")
				}
			}
		}
		return
	}
	if repair.FailFirst {
		expectedRuns, expectedCalls, expectedRepairs = 8, 8, 1
	}
	if repair.QualityFirst != "" {
		expectedRuns, expectedCalls, expectedRepairs = 9, 9, 1
	}
	if repair.Memory {
		expectedRuns++
		expectedCalls++
	}
	if repair.Evidence {
		expectedCalls++
	}
	if goal.State != core.GoalComplete || goal.Usage.Runs != expectedRuns || goal.Usage.ModelCalls != expectedCalls ||
		goal.Usage.Repairs != expectedRepairs || int(calls.Load()) != expectedCalls {
		t.Fatalf("Biv goal stopped unexpectedly: state=%s reason=%s usage=%+v checkpoint=%s", goal.State, goal.Reason, goal.Usage, goal.Checkpoint)
	}
	if goal.Intent.Revision != 2 || !strings.Contains(string(goal.Intent.Change.Document), "9007199254740993") {
		t.Fatalf("intake replaced original intent extensions: %s", goal.Intent.Change.Document)
	}
	content, err := os.ReadFile(filepath.Join(workspace, "task.txt"))
	wantContent := []byte("ready\n")
	if repair.Evidence {
		wantContent = append(bytes.Clone(priorDocument), []byte("\nready\n")...)
	}
	if err != nil || !bytes.Equal(content, wantContent) {
		t.Fatalf("goal did not produce the requested file: %q %v", content, err)
	}
	var plan core.RunID
	for _, run := range engine.List() {
		if run.Request.Mode == "work" && run.Request.Goal != nil && run.Request.Goal.Purpose == "" {
			if repair.Evidence {
				if run.Request.Evidence == nil || run.Request.Evidence.GraphPlan == nil ||
					run.Request.Evidence.TemplateSHA256 == "" ||
					!slices.Equal(run.Request.Evidence.GraphPlan.RequiredInputs, []string{"task.txt"}) {
					t.Fatalf("client Work lost its pinned evidence plan: %+v", run.Request.Evidence)
				}
				baseline := runEvent(t, engine, run.ID, func(event core.Event) bool { return event.Kind == "workspace_baseline" })
				if baseline.Workspace == nil || !baseline.Workspace.Complete || baseline.Workspace.Manifest == nil ||
					baseline.Workspace.PlanSHA256 == "" {
					t.Fatalf("client Work has no complete source manifest: %+v", baseline)
				}
			}
			if plan != "" && run.Request.SourceRunID != plan {
				t.Fatal("repair replaced the agreed plan")
			}
			plan = run.Request.SourceRunID
		}
	}
	if plan == "" || int(builds.Load()) != expectedRepairs+1 {
		t.Fatal("goal skipped Work or repeated it unexpectedly")
	}
}
