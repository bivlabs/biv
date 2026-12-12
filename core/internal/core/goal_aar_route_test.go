package core

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestAARReflectionRouteResolution(t *testing.T) {
	for _, tc := range []struct {
		name, slot, model, candidate, reason string
		primaryUsed, templateUsed            float64
		fallback                             bool
		wantErr                              error
		signedOut                            bool
	}{
		{"primary", "review", "claude-sonnet-5-5", "primary", "primary", -1, -1, false, nil, false},
		{"fallback", "review", "gpt-6.1-sol", "fallback", "primary_stopped", 99, -1, true, nil, false},
		{"switch", "review", "gpt-6.1-sol", "fallback", "primary_low", 90, 50, true, nil, false},
		{"template", "review", "fixture", "template", "reflection_fallback", 99, -1, false, nil, false},
		{"template-above-line", "review", "fixture", "template", "reflection_fallback", 99, 79, false, nil, false},
		{"unknown", "unknown", "fixture", "template", "reflection_fallback", -1, -1, false, nil, false},
		{"invalid", "bad slot", "", "", "", -1, -1, false, ErrInvalid, false},
		{"limit", "review", "", "", "", 99, 80, false, errAARLimit, false},
		{"signed-out", "review", "fixture", "template", "reflection_fallback", -1, -1, false, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			goal := goalJournalFixture(t).goal
			goal.Grants.MemoryWrite, goal.Spec.Template.MemoryScope = true, "workspace"
			goal.Spec.Template.MaxTokens, goal.Spec.Template.Timeout = 0, 1
			goal.Spec.ModelSlots = []string{"review"}
			roster, err := modelroster.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
			if err != nil {
				t.Fatal(err)
			}
			plans, err := quota.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
			if err != nil {
				t.Fatal(err)
			}
			slot := modelroster.Slot{Name: "review", Primary: modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5"}, SwitchAt: 20, StopAt: 3}
			if tc.fallback {
				slot.Fallback = &modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"}
			}
			if _, err := roster.SetSlots(t.Context(), []modelroster.Slot{slot}); err != nil {
				t.Fatal(err)
			}
			now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
			for name, used := range map[string]float64{"anthropic": tc.primaryUsed, "openai": tc.templateUsed} {
				if used < 0 {
					continue
				}
				if err := plans.Record(quota.Status{Provider: name, Auth: "oauth", ObservedAt: now, Source: "query",
					Windows: []quota.Window{{Name: "five_hour", UsedPercent: used}}}); err != nil {
					t.Fatal(err)
				}
			}
			request, err := normalizeGoalReflection(goal, GoalOperation{ID: "reflect", RequestID: "reflect"},
				Request{ModelSlot: "review", Workspace: goal.Spec.Template.Workspace, Mode: "plan", Prompt: "Reflect"}, true)
			if err != nil {
				t.Fatal(err)
			}
			request.ModelSlot = tc.slot
			engine := &Engine{Roster: roster, Quota: plans, config: Config{Clock: func() time.Time { return now }}}
			engine.routes = routes.New(nil, nil, engine.now, func(name provider.Name, _ provider.AuthMode) string {
				if tc.signedOut && name == provider.Anthropic {
					return "claude_code_signed_out"
				}
				return ""
			})
			engine.routes.CheckSlotSignIns(t.Context(), roster, slot.Name)
			resolved, err := resolveReflectionRoute(engine.Roster, engine.Quota, engine.resolveModelSlot, engine.now, goal, GoalReflectOperation{Request: request, AAR: true})
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("route error=%v, want %v", err, tc.wantErr)
				}
				return
			}
			wantProvider := provider.OpenAI
			if tc.candidate == "primary" {
				wantProvider = provider.Anthropic
			}
			if err != nil || resolved.Model != tc.model || resolved.Provider != wantProvider || resolved.Auth != provider.OAuth ||
				resolved.ModelSlot != tc.slot || resolved.ModelChoice == nil || resolved.ModelChoice.Candidate != tc.candidate ||
				resolved.ModelChoice.Reason != tc.reason || resolved.MaxTokens != 4096 || resolved.Timeout != 90 ||
				resolved.MaxTurns != 1 || resolved.MaxTasks != 0 || resolved.MaxRetries != 0 {
				t.Fatalf("resolved reflection = %+v, error=%v", resolved, err)
			}
			if !sameAdmissionRequest(resolved, request) {
				t.Fatal("the chosen route no longer matches its frozen retry")
			}
		})
	}
}

func TestAARInvalidReplyRecordsErrorWithoutAcceptance(t *testing.T) {
	for _, tc := range []struct {
		name, changes, state, outcome, reason string
		items                                 int
	}{
		{"empty", `[]`, "no_changes", "succeeded", "", 0},
		{"rejected", `[{"uid":"forged"}]`, "failed", "failed", "every proposed change was rejected", 1},
		{"invalid-envelope", `null`, "", "", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := goalJournalFixture(t)
			pin := j.goal.Intent.Reference()
			run := Run{ID: "reflection", State: Completed, Request: Request{Workspace: j.goal.Spec.Template.Workspace, Mode: "plan", MaxTurns: 1,
				Intent: &pin, Goal: &GoalReference{ID: j.goal.ID, OperationID: "reflect", Purpose: memoryReflectionPurpose}}}
			source := aarJournal(t, run, Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant,
				Content: `{"version":2,"changes":` + tc.changes + `,"aar":{"intended":"","happened":"x","why":"x","sustain_improve":"x"}}`}})
			next, err := j.snapshot()
			if err != nil {
				t.Fatal(err)
			}
			next.Memory = &GoalMemoryReport{State: "proposed", ReflectionRunID: run.ID, ReflectionOperationID: "reflect"}
			next.Operation = &GoalOperation{ID: "reflect", Kind: "reflect", Payload: json.RawMessage(`{"request":{},"targets":[],"sources":[]}`)}
			if _, err := j.append(GoalEvent{Kind: "decision", Goal: &next}); err != nil {
				t.Fatal(err)
			}
			next.Operation = &GoalOperation{ID: "remember", Kind: "remember", RequestID: "remember", PolicySHA: next.Policy.SHA256}
			if _, err := j.append(GoalEvent{Kind: "decision", Goal: &next}); err != nil {
				t.Fatal(err)
			}
			source.mu.Lock()
			reply, err := source.eventLocked(2)
			source.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			raw, err := goalEventReceipt(reply)
			if err != nil {
				t.Fatal(err)
			}
			var ref GoalReceiptReference
			if err := json.Unmarshal(raw, &ref); err != nil {
				t.Fatal(err)
			}
			engine := &Engine{ctx: t.Context(), goals: map[string]*goalJournal{j.goal.ID: j}, runs: map[RunID]*activeRun{run.ID: {journal: source}}}
			result, err := engine.rememberGoalLocked(j, GoalRememberOperation{ReflectionRunID: run.ID, Source: ref})
			if tc.name == "invalid-envelope" {
				if err == nil || j.goal.Memory.State != "proposed" || j.goal.Memory.AARError != nil {
					t.Fatalf("invalid envelope was treated as an AAR error: %+v %v", j.goal.Memory, err)
				}
				return
			}
			want := GoalMemoryAARError{Rule: "A1", Section: "intended", Check: "empty"}
			if err != nil || result.Outcome != tc.outcome || j.goal.Completion != nil || j.goal.Memory.State != tc.state ||
				j.goal.Memory.Reason != tc.reason || j.goal.Memory.Rule != "" || j.goal.Memory.AAR != nil ||
				j.goal.Memory.AARError == nil || *j.goal.Memory.AARError != want || len(j.goal.Memory.Items) != tc.items ||
				j.goal.Memory.Counts == nil || j.goal.Memory.Counts.Presumed != 0 {
				t.Fatalf("invalid AAR changed item outcomes: %+v %+v %v", result, j.goal.Memory, err)
			}
			if tc.items == 1 && (j.goal.Memory.Items[0].Status != "rejected" || j.goal.Memory.Items[0].Rule != "C14") {
				t.Fatalf("item rejection was lost: %+v", j.goal.Memory.Items)
			}
			var receipt map[string]json.RawMessage
			if err := json.Unmarshal(result.Receipt, &receipt); err != nil {
				t.Fatal(err)
			}
			if _, found := receipt["aar"]; found || string(receipt["aar_error"]) != `{"rule":"A1","section":"intended","check":"empty"}` {
				t.Fatalf("AAR wire shape changed: %s", result.Receipt)
			}
			if event := j.events[len(j.events)-1]; event.Kind != "memory_result" || event.Goal.Memory.AARError == nil || *event.Goal.Memory.AARError != want {
				t.Fatal("A1 was not persisted")
			}
		})
	}
}

func TestAARLegacyFailureRecordRemainsReadable(t *testing.T) {
	j := goalJournalFixture(t)
	next, err := j.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"state":"failed","reason":"aar_invalid","rule":"A1"}`), &next.Memory); err != nil {
		t.Fatal(err)
	}
	if _, err := j.append(GoalEvent{Kind: "memory_result", Goal: &next}); err != nil {
		t.Fatal(err)
	}
	if err := j.file.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openGoalJournal(j.file.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reopened.file.Close(); err != nil {
			t.Error(err)
		}
	}()
	engine := &Engine{}
	if err := engine.recoverGoalMemory(reopened); err != nil {
		t.Fatal(err)
	}
	report := reopened.goal.Memory
	if report == nil || report.State != "failed" || report.Reason != "aar_invalid" || report.Rule != "A1" ||
		report.AAR != nil || report.AARError != nil {
		t.Fatalf("old A1 record changed: %+v", report)
	}
}
