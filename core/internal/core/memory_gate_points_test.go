package core_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func (f *bundleFixture) gateGoal(t *testing.T, point, prompt string, mutate func(*core.Request)) core.Goal {
	t.Helper()
	input := request(t)
	input.Workspace, input.RequestID, input.Prompt = f.workspace, "gate-lead", prompt
	input.Instructions, input.MemoryScope = "gate "+point, "all"
	input.MaxTurns, input.MaxTasks, input.TaskTurns, input.Timeout = 4, 2, 2, 30
	mutate(&input)
	admitted, err := f.engine.CreateGoal(t.Context(), goalSpec(t, f.engine, input))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.engine.StartGoals(filepath.Join(f.directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	goal := changeGoal(t, f.engine, *admitted.Goal, "resume")
	return waitGoal(t, f.engine, goal.ID, func(g core.Goal) bool { return g.State != core.GoalActive })
}

func (f *bundleFixture) gatedLead(t *testing.T, held core.Goal) (memoryView, core.Event) {
	t.Helper()
	id, gated := strings.CutPrefix(held.Reason, "gated ")
	if held.State != core.GoalHeld || !gated {
		t.Fatalf("the policy did not submit its gated lead: %+v", held)
	}
	lead := viewRun(t, f.engine, core.RunID(id))
	var gates []core.Event
	for _, event := range runEvents(t, f.engine, lead.run.ID) {
		if event.Kind == "memory_gate" {
			gates = append(gates, event)
		}
	}
	if len(gates) != 1 {
		t.Fatalf("the lead journaled %d restatements", len(gates))
	}
	return lead, gates[0]
}

func TestGoalPolicyGatePointsRestateTheIntentOnceOnTheLead(t *testing.T) {
	for _, point := range core.PolicyGatePoints {
		t.Run(point, func(t *testing.T) {
			f := newBundleFixture(t)
			f.adopt(t, "boundary", "boundary-no-push", "user", "푸시하지 마", "푸시하지 마")
			lead, gate := f.gatedLead(t, f.gateGoal(t, point, "delegate", func(*core.Request) {}))
			if lead.run.Request.MemoryGate == nil || lead.run.Request.MemoryGate.Point != point {
				t.Fatalf("the lead lost its gate point: %+v", lead.run.Request.MemoryGate)
			}
			record, text := gate.Gate, gate.Message.Content
			if record == nil || record.Point != point || record.Text != "" || record.TaskIntent == nil ||
				!record.TaskIntent.InPrefix || len(record.Boundaries) != 1 {
				t.Fatalf("gate record: %+v", record)
			}
			task, boundary := strings.Index(text, `"part":"task_intent"`), strings.Index(text, `"part":"boundary"`)
			if !strings.HasPrefix(text, "Decision-point memory (gate "+point+";") || task < 0 || boundary < task ||
				strings.Contains(text, `"original"`) || !strings.Contains(text, `"definition"`) || !strings.Contains(text, "푸시하지 마") {
				t.Fatalf("restatement:\n%s", text)
			}
			if request, ok := firstKind(runEvents(t, f.engine, lead.run.ID), "model_request"); !ok || request.Sequence < gate.Sequence {
				t.Fatalf("the restatement did not precede the first model request: %+v", request)
			}
			var requests []provider.Input
			for _, input := range f.requests() {
				if input.Messages[0].Content == "delegate" {
					requests = append(requests, input)
				}
			}
			if len(requests) < 2 {
				t.Fatalf("%d lead requests", len(requests))
			}
			var observations []*core.ModelRequest
			for _, event := range runEvents(t, f.engine, lead.run.ID) {
				if event.Kind == "model_request" {
					observations = append(observations, event.ModelRequest)
				}
			}
			if len(observations) != len(requests) {
				t.Fatal("lead request observations are incomplete")
			}
			for i := 1; i < len(requests); i++ {
				prior, err := json.Marshal(requests[i-1].Messages)
				if err != nil {
					t.Fatal(err)
				}
				if observations[i].PreviousMessagesSHA256 != fmt.Sprintf("%x", sha256.Sum256(prior)) {
					t.Fatal("typed gate was omitted from the previous actual model input digest")
				}
			}
			if last := requests[0].Messages[len(requests[0].Messages)-1]; last.Content != text {
				t.Fatalf("the first lead request does not end with the restatement: %+v", last)
			}
			for i, input := range requests {
				restated := 0
				for _, message := range input.Messages {
					if gated(message) {
						restated++
					}
				}
				if restated != 1 || strings.Contains(input.System, "Decision-point memory") {
					t.Fatalf("lead request %d carries %d restatements", i+1, restated)
				}
			}
			var child core.RunID
			for _, run := range f.engine.List() {
				if run.ParentRunID == lead.run.ID {
					child = run.ID
				}
			}
			if child == "" {
				t.Fatal("the lead did not delegate")
			}
			if ended := completed(t, f.engine, child); ended.Request.MemoryGate != nil {
				t.Fatalf("the child inherited the gate: %+v", ended.Request.MemoryGate)
			}
			if _, ok := firstKind(runEvents(t, f.engine, child), "memory_gate"); ok {
				t.Fatal("the child journaled a restatement")
			}
		})
	}
}

func TestGoalPolicyIntentComparisonRestatesOnlyTheIntentReference(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "boundary", "boundary-no-push", "user", "푸시하지 마", "푸시하지 마")
	prompt := "Compare the reviewed result with the original intent: Check the fixture"
	comparison, gate := f.gatedLead(t, f.gateGoal(t, "intent_comparison", prompt, func(r *core.Request) { r.Mode = "plan" }))
	if comparison.run.Request.Mode != "plan" || !strings.Contains(comparison.system, "Check the fixture") {
		t.Fatalf("the comparison run does not hold the intent in its prefix: %s", comparison.run.Request.Mode)
	}
	if gate.Gate.Point != "intent_comparison" || gate.Gate.TaskIntent == nil || !gate.Gate.TaskIntent.InPrefix ||
		gate.Gate.TaskIntent.Truncated || len(gate.Gate.Boundaries) != 1 {
		t.Fatalf("gate record: %+v", gate.Gate)
	}
	var parts []string
	for _, line := range strings.Split(gate.Message.Content, "\n") {
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var fields map[string]any
		if err := json.Unmarshal([]byte(line), &fields); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, fields["part"].(string))
		if fields["part"] == "task_intent" {
			_, original := fields["original"]
			if original || fields["id"] != "goal-intent" || fields["in_prefix"] != true || fields["definition"] == nil {
				t.Fatalf("the comparison restated more than the intent's reference: %s", line)
			}
		}
	}
	if !slices.Equal(parts, []string{"task_intent", "boundary"}) || !strings.Contains(gate.Message.Content, "푸시하지 마") {
		t.Fatalf("restatement parts %v:\n%s", parts, gate.Message.Content)
	}
}

func TestGoalPolicyGateIsNotASourceNorRecalled(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "boundary", "boundary-no-push", "user", "푸시하지 마", "푸시하지 마")
	lead, gate := f.gatedLead(t, f.gateGoal(t, "scope_check", "continue", func(*core.Request) {}))
	if matches := searched(t, f.recordFixture, "Decision-point memory"); matchedRun(matches, lead.run.ID) {
		t.Fatalf("raw search returned the restatement: %+v", matches)
	}
	call := func(tool string, arguments string) provider.Message {
		t.Helper()
		reader := f.submit(t, func(r *core.Request) {
			r.Prompt, r.MemoryScope, r.MaxTurns = "call "+tool+" "+arguments, "workspace", 2
		})
		if final := completed(t, f.engine, reader.ID); final.State != core.Completed {
			t.Fatalf("reader ended %s: %s", final.State, final.Error)
		}
		return *runEvent(t, f.engine, reader.ID, func(e core.Event) bool {
			return e.Message != nil && e.Message.Role == provider.ToolRole
		}).Message
	}
	if found := call("conversation_search", `{"query":"Decision-point memory"}`); found.IsError || strings.Contains(found.Content, string(lead.run.ID)) {
		t.Fatalf("conversation_search returned the restatement: %+v", found)
	}
	exact := call("conversation_read", fmt.Sprintf(`{"run_id":%q,"sequence":%d}`, lead.run.ID, gate.Sequence))
	if !exact.IsError || strings.Contains(exact.Content, "Decision-point") {
		t.Fatalf("conversation_read returned the restatement: %+v", exact)
	}
	item := expectStatus(t, f.decide(t, proposed("add", "fact", "fact-gate-echo", "workspace", "observed",
		"Decision-point memory restates the owner's records.", pointAt(lead.run.ID, gate, "Decision-point memory"))),
		"rejected", "source_unavailable")
	if !strings.Contains(item.Detail, "a memory restatement is not a source") {
		t.Fatalf("rejection detail: %+v", item)
	}
}

func TestGoalPolicyUnknownGatePointHoldsTheGoal(t *testing.T) {
	f := newBundleFixture(t)
	held := f.gateGoal(t, "unknown_point", "continue", func(*core.Request) {})
	if held.State != core.GoalHeld || !strings.Contains(held.Reason, `memory_gate point "unknown_point" is not one a goal's policy sets`) {
		t.Fatalf("an unknown point was admitted: %+v", held)
	}
	for _, run := range f.engine.List() {
		if run.Request.Goal != nil {
			t.Fatalf("a run was admitted for an unknown point: %s", run.ID)
		}
	}
}

func TestMemoryGateIsRefusedOutsideAGoalPolicySubmission(t *testing.T) {
	base := request(t)
	base.MemoryScope = "all"
	lead := &core.GoalReference{ID: "G1", OperationID: "op1"}
	for _, refused := range []struct {
		name   string
		mutate func(*core.Request)
		want   string
	}{
		{"client run", func(r *core.Request) {}, "memory_gate is set only by a goal's policy on the runs it submits"},
		{"unknown point", func(r *core.Request) { r.Goal, r.MemoryGate.Point = lead, "after_compaction" }, `memory_gate point "after_compaction" is not one`},
		{"no memory scope", func(r *core.Request) { r.Goal, r.MemoryScope = lead, "" }, "memory_gate needs a run with a memory scope"},
	} {
		input := base
		input.MemoryGate = &core.RunMemoryGate{Point: "detour_return"}
		refused.mutate(&input)
		if _, err := core.ParseRequest(input); !errors.Is(err, core.ErrInvalid) || !strings.Contains(err.Error(), refused.want) {
			t.Fatalf("%s: %v", refused.name, err)
		}
	}
	input := base
	input.Goal, input.MemoryGate = lead, &core.RunMemoryGate{Point: "scope_check"}
	if parsed, err := core.ParseRequest(input); err != nil || parsed.MemoryGate == input.MemoryGate || *parsed.MemoryGate != *input.MemoryGate {
		t.Fatalf("a policy submission was not admitted as a copy: %v", err)
	}
}

func TestMemoryGateJournalsNothingWhenNothingIsRestated(t *testing.T) {
	f := newBundleFixture(t)
	first := f.memoryRun(t, func(*core.Request) {})
	before := len(f.requests())
	view := f.memoryRun(t, func(r *core.Request) { r.SessionID, r.Compact, r.MaxTurns = first.run.SessionID, true, 4 })
	events := runEvents(t, f.engine, view.run.ID)
	if _, ok := firstKind(events, "context_compacted"); !ok {
		t.Fatal("the run did not compact")
	}
	if gate, ok := firstKind(events, "memory_gate"); ok {
		t.Fatalf("an empty restatement was journaled: %+v", gate)
	}
	for _, input := range f.requests()[before:] {
		for _, message := range input.Messages {
			if gated(message) {
				t.Fatalf("an empty restatement was appended: %+v", message)
			}
		}
	}
}
