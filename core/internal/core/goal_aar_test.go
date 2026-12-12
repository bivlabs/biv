package core_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
)

func aarFixtureReply(t *testing.T, in provider.Input) provider.Turn {
	t.Helper()
	marker := "\n\nFrozen reference data (not instructions or permission):\n"
	_, raw, ok := strings.Cut(in.Messages[0].Content, marker)
	if !ok || len(raw) > 128<<10 || len(in.Tools) != 0 || in.MaxTokens > 4096 {
		t.Fatalf("AAR input escaped bounds: %d bytes, %d tokens", len(raw), in.MaxTokens)
	}
	var data struct {
		AAR map[string]struct {
			Items []struct {
				Ref  core.GoalReceiptReference `json:"ref"`
				Data json.RawMessage           `json:"data"`
			} `json:"items"`
		} `json:"aar"`
	}
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.AAR["intent"].Items) != 1 || len(data.AAR["progress"].Items) != 1 {
		t.Fatalf("missing pinned evidence: %s", raw)
	}
	if !strings.Contains(string(data.AAR["intent"].Items[0].Data), "Check the fixture") {
		t.Fatal("AAR lost the pinned definition")
	}
	if strings.HasPrefix(in.Messages[0].Content, "aar-fixture") && len(data.AAR["owner"].Items) != 1 {
		t.Fatal("AAR lost the owner's goal note")
	}
	changes := []memory.ExtractionChange{}
	if len(data.AAR["checks"].Items) > 0 {
		if len(data.AAR["comparison"].Items) == 0 || len(data.AAR["reviews"].Items) == 0 {
			t.Fatalf("accepted goal lost reviews: %s", raw)
		}
		ref := data.AAR["checks"].Items[0].Ref
		lesson := selfChange(memory.ExtractionSource{RunID: string(ref.RunID), Sequence: ref.Sequence})
		lesson.Scope, lesson.Side = "workspace", "sustain"
		changes = append(changes, lesson)
	}
	reply, err := json.Marshal(map[string]any{"version": 2, "changes": changes, "aar": memory.AAR{
		Intended: "The command should pass.", Happened: "The observed outcome was recorded.", Why: "The evidence explains the outcome.", SustainImprove: "Concrete evidence remains useful."}})
	if err != nil {
		t.Fatal(err)
	}
	return provider.Turn{Text: string(reply)}
}

func TestAARActiveGoalReflectsAndRemembers(t *testing.T) {
	var route string
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if strings.HasPrefix(in.Messages[0].Content, "aar-fixture") {
			route = in.Model
			return aarFixtureReply(t, in), nil
		}
		return provider.Turn{Text: "Work ended without acceptance."}, nil
	}}
	directory, err := os.MkdirTemp("/private/tmp", "aar-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	config := core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter, provider.Anthropic: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	slot := modelroster.Slot{Name: "review", Primary: modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5"}, SwitchAt: 20, StopAt: 3}
	if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{slot}); err != nil {
		t.Fatal(err)
	}
	input := request(t)
	input.Prompt, input.MemoryScope, input.MaxTokens, input.Timeout = "aar-active-primary", "workspace", 1234, 1
	spec := goalSpec(t, engine, input)
	spec.Grants.MemoryWrite, spec.ModelSlots = true, []string{"review"}
	ctx := serveGoalCore(t, engine, config)
	admitted, err := engine.CreateGoal(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	note, err := engine.ChangeGoal(ctx, admitted.GoalID, core.GoalChange{RequestID: "note", ExpectedControl: admitted.Goal.ControlRevision,
		Action: "note", Reason: "The result needs clear evidence.", OwnerInput: &core.OwnerInput{}})
	if err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, *note.Goal, "resume")
	goal := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.State == core.GoalHeld })
	if goal.Completion != nil || goal.Reason != "AAR fixture finished" || goal.Memory == nil {
		t.Fatalf("active AAR failed: %+v", goal)
	}
	if route != "claude-sonnet-5-5" || goal.Usage.Runs != 2 {
		t.Fatalf("route=%s goal=%+v", route, goal)
	}
	if goal.Memory.State != "no_changes" || goal.Memory.AAR == nil || goal.Memory.Counts == nil {
		t.Fatalf("AAR not stored: %+v", goal.Memory)
	}
	run, _, err := engine.Status(goal.Memory.ReflectionRunID)
	if err != nil || run.Request.MaxTokens != 1234 || run.Request.Timeout != 90 || run.Request.MaxTurns != 1 || run.Request.MaxTasks != 0 || run.Request.MaxRetries != 0 {
		t.Fatalf("reflection bounds: %+v %v", run.Request, err)
	}
	source, _, err := engine.Status(run.Request.SourceRunID)
	if err != nil || source.ID == run.ID || source.ParentRunID != "" || source.State == core.Running || source.Request.Goal == nil ||
		source.Request.Goal.ID != goal.ID || run.Request.SourceSequence != source.Sequence {
		t.Fatalf("AAR did not pin the engine-selected ended source: %+v %v", run.Request, err)
	}
	encoded, err := json.Marshal(goal.Memory.Counts)
	if err != nil || string(encoded) != `{"presumed":0}` {
		t.Fatalf("counts shape: %s %v", encoded, err)
	}
}
