package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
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
	"github.com/bivlabs/biv/core/internal/provider"
)

func auditedRun(t *testing.T, input core.Request, calls []provider.ToolCall, answer string) []core.Event {
	t.Helper()
	turns := 0
	adapter := backend{func(_ context.Context, _ provider.Input) (provider.Turn, error) {
		turns++
		if turns == 1 {
			return provider.Turn{ToolCalls: calls}, nil
		}
		return provider.Turn{Text: answer}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("the audit kept the run from completing: %+v", final)
	}
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func fakeTool(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func toolCall(t *testing.T, id, name string, arguments any) provider.ToolCall {
	t.Helper()
	raw, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	return provider.ToolCall{ID: id, Name: name, Arguments: raw}
}

func auditFindings(t *testing.T, events []core.Event) []string {
	t.Helper()
	var audit *core.CompletionAudit
	for i, event := range events {
		if event.Kind != "completion_audit" {
			continue
		}
		if audit != nil || event.Audit == nil || i+1 >= len(events) || events[i+1].Run == nil || events[i+1].Run.State != core.Completed {
			t.Fatalf("the audit is not one event right before the run's end: %+v", event)
		}
		audit = event.Audit
	}
	if audit == nil || len(audit.Problems) != 0 {
		t.Fatalf("no clean completion audit was journaled: %+v", audit)
	}
	findings := []string{}
	for _, finding := range audit.Findings {
		findings = append(findings, fmt.Sprintf("%s %s %s:%d %s", finding.Kind, finding.Claim, finding.File, finding.Line, finding.Text))
	}
	slices.Sort(findings)
	return findings
}

func TestCompletionAuditEventRecordsUnbackedClaimsAndNewMarkers(t *testing.T) {
	input := request(t)
	input.AllowWrite, input.AllowExec = true, true
	input.Evidence = &evidence.Scope{Paths: []string{"new_test.py", "notes.txt", "restore.txt", "task.go"}}
	if err := os.WriteFile(filepath.Join(input.Workspace, "task.go"), []byte("package task\n// TODO keep\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"notes.txt": "// TODO old\n", "restore.txt": "// TODO here\n"} {
		if err := os.WriteFile(filepath.Join(input.Workspace, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	events := auditedRun(t, input, []provider.ToolCall{
		toolCall(t, "edit", "edit_file", map[string]string{"path": "task.go", "old": "// TODO keep\n", "new": "// TODO keep\n// FIXME added\n"}),
		toolCall(t, "write", "write_file", map[string]string{"path": "new_test.py",
			"content": "import pytest\n\n@pytest.mark.skip\ndef test_x():\n    pass\n"}),
		toolCall(t, "rewrite", "write_file", map[string]string{"path": "notes.txt", "content": "// TODO old\nmore\n"}),
		toolCall(t, "remove", "edit_file", map[string]string{"path": "restore.txt", "old": "// TODO here\n", "new": "gone\n"}),
		toolCall(t, "restore", "edit_file", map[string]string{"path": "restore.txt", "old": "gone\n", "new": "// TODO here\n"}),
		toolCall(t, "build", "run_command", map[string]any{"argv": []string{fakeTool(t, "go"), "build", "./..."}, "timeout_seconds": 5}),
	}, "The build succeeded and all tests pass. 검증 완료.")
	want := []string{
		"placeholder  task.go:3 // FIXME added",
		"skipped_test  new_test.py:3 @pytest.mark.skip",
		"unbacked_claim test :0 The build succeeded and all tests pass",
	}
	if got := auditFindings(t, events); !slices.Equal(got, want) {
		t.Fatalf("findings %q, want %q", got, want)
	}
}

func TestCompletionAuditCountsAProcessThatExitedZero(t *testing.T) {
	vet := fakeTool(t, "go")
	var calls atomic.Int32
	engine := lifetimeEngine(t, func(_ context.Context, in provider.Input) (provider.Turn, error) {
		switch calls.Add(1) {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{toolCall(t, "start", "process_start",
				map[string]any{"request_id": "vet", "argv": []string{vet, "vet", "./..."}, "timeout_seconds": 10})}}, nil
		case 2:
			var started struct {
				ID        string `json:"id"`
				ProcessID string `json:"process_id"`
			}
			if err := json.Unmarshal([]byte(in.Messages[len(in.Messages)-1].Content), &started); err != nil {
				return provider.Turn{}, err
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{toolCall(t, "wait", "process_wait",
				map[string]any{"id": started.ID + started.ProcessID, "after": 0})}}, nil
		}
		return provider.Turn{Text: "Lint passes."}, nil
	})
	input := request(t)
	input.AllowExec, input.MaxTurns = true, 3
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("run failed: %+v", final)
	}
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := auditFindings(t, events); len(got) != 0 {
		t.Fatalf("a lint claim backed by a passing process was flagged: %q", got)
	}
}

func TestRelayAcceptanceIsRefusedForAFindingInTheLeadRun(t *testing.T) {
	lead := func(in provider.Input) provider.Turn {
		var results []string
		for _, message := range in.Messages {
			if message.Role == provider.ToolRole {
				results = append(results, message.Content)
			}
		}
		switch len(results) {
		case 0:
			args, _ := json.Marshal(core.TaskRequest{RequestID: "a", Prompt: "a", Mode: "work", AllowWrite: true, MaxTurns: 2, Timeout: 60})
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "spawn-a", Name: "task_spawn", Arguments: args}}}
		case 1:
			var child core.Run
			if json.Unmarshal([]byte(results[0]), &child) != nil {
				return provider.Turn{Text: "unreadable spawn"}
			}
			args, _ := json.Marshal(map[string]core.RunID{"id": child.ID})
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "wait-a", Name: "task_wait", Arguments: args}}}
		}
		return provider.Turn{Text: "All tests pass."}
	}
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		switch name, _, _ := strings.Cut(in.Messages[0].Content, "\n"); name {
		case "audit-relay":
			return lead(in), nil
		case "closing-fixture":
			return provider.Turn{Text: "compared"}, nil
		default:
			return writeOnce(ctx, name, in)
		}
	}}
	directory, err := os.MkdirTemp("/tmp", "audit-relay-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	config := core.Config{Directory: filepath.Join(directory, "core"), PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Credentials: credentials{},
		Backends:         map[provider.Name]provider.Backend{provider.OpenAI: adapter},
		ModelConcurrency: core.ModelConcurrency{Total: 16, PerWorkspace: 16, PerAuthRoute: 16}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := serveGoalCore(t, engine, config)
	input := request(t)
	input.Prompt, input.Mode, input.Timeout = "audit-relay", "plan", 600
	input.MaxTurns, input.MaxTasks, input.TaskTurns = 8, 8, 16
	input.Evidence = &evidence.Scope{Paths: []string{"."}}
	spec := goalSpec(t, engine, input)
	spec.Grants.Write, spec.Grants.Exec = true, true
	spec.Limits.Runs, spec.Limits.ModelCalls = 16, 64
	spec.Commands = []core.GoalCommandGrant{{Argv: []string{"/usr/bin/printf", "checked"}}}
	admitted, err := engine.CreateGoal(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, *admitted.Goal, "resume")
	goal := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
	var leadID, childID core.RunID
	for _, run := range engine.List() {
		switch {
		case run.Request.Prompt == "audit-relay":
			leadID = run.ID
		case run.TaskRequest != nil && run.TaskRequest.RequestID == "a":
			childID = run.ID
		}
	}
	events, _, err := engine.GoalEvents(ctx, goal.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var refusal *core.GoalOperationResult
	for _, event := range events {
		if event.Kind == "operation_result" && event.Result != nil && event.Result.Kind == "accept" {
			refusal = event.Result
		}
	}
	if goal.Reason != "the audit refused the relay" || refusal == nil || refusal.Outcome != "failed" || len(refusal.Audit) != 1 ||
		refusal.Audit[0].RunID != leadID || refusal.Audit[0].Claim != "test" || leadID == "" || childID == "" {
		t.Fatalf("the lead's finding did not refuse the child's acceptance: lead=%s child=%s %+v %+v", leadID, childID, refusal, goal)
	}
}

func TestCompletionAuditWithoutBaselineUsesTheRunsOwnWrites(t *testing.T) {
	input := request(t)
	input.AllowWrite, input.AllowExec = true, true
	if err := os.WriteFile(filepath.Join(input.Workspace, "a.txt"), []byte("x\n// TODO keep\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(input.Workspace, "b.txt"), []byte("// TODO old\ny\n"), 0600); err != nil {
		t.Fatal(err)
	}
	appended := []byte("// TODO old\n// ")
	if err := os.WriteFile(filepath.Join(input.Workspace, "c.txt"), appended, 0600); err != nil {
		t.Fatal(err)
	}
	events := auditedRun(t, input, []provider.ToolCall{
		toolCall(t, "edit", "edit_file", map[string]string{"path": "a.txt", "old": "x\n", "new": "x\n// XXX new\n"}),
		toolCall(t, "rewrite", "write_file", map[string]string{"path": "b.txt", "content": "// TODO old\ny\n// TODO new\n"}),
		toolCall(t, "append", "append_file", map[string]string{"path": "c.txt", "content": "TODO appended\n",
			"expected_sha256": fmt.Sprintf("%x", sha256.Sum256(appended))}),
		toolCall(t, "test", "run_command", map[string]any{"argv": []string{fakeTool(t, "go"), "test", "./..."}, "timeout_seconds": 5}),
	}, "All tests pass.")
	if got, want := auditFindings(t, events), []string{"placeholder  a.txt:2 // XXX new", "placeholder  b.txt:3 // TODO new", "placeholder  c.txt:2 // TODO appended"}; !slices.Equal(got, want) {
		t.Fatalf("findings %q, want %q", got, want)
	}
}
