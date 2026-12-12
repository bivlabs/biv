package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
)

func TestAutoSkillSelectionJournalReopenCountsAttemptsAndPinsFirstSource(t *testing.T) {
	ref := skills.Ref{Scope: "workspace", ID: "a", SHA256: strings.Repeat("a", 64)}
	doc := skills.Document{Descriptor: skills.Descriptor{Scope: ref.Scope, ID: ref.ID, SHA256: ref.SHA256, Path: "/original/SKILL.md", Bytes: 4}, Content: "body"}
	run := Run{State: Running, Request: Request{AutoSkills: &AutoSkillPolicy{Candidates: []skills.Ref{ref}, MaxCalls: 2, MaxBytes: 4}}}
	prepared := &SkillSelection{Outcome: "prepared", Candidates: []skills.Descriptor{doc.Descriptor}, MaxCalls: 2, MaxBytes: 4}
	selected := &SkillSelection{Outcome: "selected", Selected: []skills.Document{doc}, Calls: 1, MaxCalls: 2, Bytes: 4, MaxBytes: 4, Reason: "needed", ToolCallID: "one"}
	call := provider.ToolCall{ID: "one", Name: "skill_select", Arguments: json.RawMessage(`{"skills":[{"scope":"workspace","id":"a"}],"reason":"needed"}`)}
	j, path := indexFixture(t, []Event{
		{Kind: "state", Run: &run},
		{Kind: "skills_projection", Skills: []skills.Document{{Descriptor: skills.Descriptor{Scope: "workspace", ID: "explicit"}}}},
		{Kind: "skill_selection", SkillSelection: prepared},
		{Kind: "tool_started", ToolCall: &call},
		{Kind: "skill_selection", SkillSelection: selected},
		{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "malformed", Name: "skill_select", Arguments: json.RawMessage(`{}`)}},
		{Kind: "skill_selection", SkillSelection: &SkillSelection{Outcome: "failed", Calls: 2, MaxCalls: 2, Bytes: 4, MaxBytes: 4}},
	})
	if err := j.close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.close()
	state, selectedDocs, err := reopened.skillSelectionState()
	if err != nil || state.Calls != 2 || state.Bytes != 4 || len(selectedDocs) != 1 || selectedDocs[0].Path != doc.Path {
		t.Fatal("durable attempts/bytes/source lost", state, selectedDocs, err)
	}
	redirect := doc
	redirect.Path = "/redirect/SKILL.md"
	if err := reopened.append(Event{Kind: "skills_projection", Skills: []skills.Document{redirect}}); err != nil {
		t.Fatal(err)
	}
	current, _ := reopened.state()
	engine := &Engine{runs: map[RunID]*activeRun{current.ID: {journal: reopened}}}
	runtime := runTools{engine: engine, run: current}
	projection, err := runtime.projectedSkill(ref)
	if err != nil || projection.Path != doc.Path {
		t.Fatal("later projection redirected selected source", projection, err)
	}
	unknown := ref
	unknown.ID = "unselected"
	if _, err := runtime.projectedSkill(unknown); err == nil {
		t.Fatal("unselected candidate obtained projection")
	}
	call.ID, call.Arguments = "third", json.RawMessage(`{"skills":[],"reason":"none"}`)
	if err := reopened.append(Event{Kind: "tool_started", ToolCall: &call}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.selectSkills(context.Background(), call); err == nil || !strings.Contains(err.Error(), "call budget exhausted") {
		t.Fatal("replayed failed attempt did not consume budget", err)
	}
	state, _, err = reopened.skillSelectionState()
	if err != nil || state.Calls != 3 || state.Bytes != 4 {
		t.Fatal("denial changed selected bytes", state, err)
	}
	if current.State != Running {
		t.Fatal("selection receipt claimed terminal success")
	}
}
