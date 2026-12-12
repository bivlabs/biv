package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
)

func TestAutoSkillSelectionInterruptedRunPreservesProvenance(t *testing.T) {
	input := request(t)
	doc := autoSkillFixture(t, input.Workspace, "a", autoSkillBody("a"))
	input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(doc)}, MaxCalls: 1, MaxBytes: len(doc.Content)}
	run := core.Run{ID: "crashed", SessionID: "session", SessionIndex: 1, State: core.Running, Request: input, CreatedAt: time.Unix(1, 0)}
	call := selectionCall("selected", `{"skills":[{"scope":"workspace","id":"a"}],"reason":"needed"}`)
	selected := core.SkillSelection{Outcome: "selected", Selected: []skills.Document{doc}, Reason: "needed",
		ToolCallID: call.ID, Calls: 1, MaxCalls: 1, Bytes: len(doc.Content), MaxBytes: len(doc.Content)}
	events := []core.Event{
		{Kind: "state", Run: &run},
		{Kind: "skill_selection", SkillSelection: &core.SkillSelection{Outcome: "prepared", Candidates: []skills.Descriptor{doc.Descriptor}, MaxCalls: 1, MaxBytes: len(doc.Content)}},
		{Kind: "message", Message: &provider.Message{Role: provider.Assistant, ToolCalls: []provider.ToolCall{call}}},
		{Kind: "tool_started", ToolCall: &call},
		{Kind: "skill_selection", SkillSelection: &selected},
	}
	var data bytes.Buffer
	for i, event := range events {
		event.Sequence, event.RunID = uint64(i+1), run.ID
		if err := json.NewEncoder(&data).Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, "runs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "runs", "crashed.jsonl"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			calls.Add(1)
			return provider.Turn{}, nil
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	recovered, replayed, _, err := engine.Snapshot(run.ID, 0)
	if err != nil || recovered.State != core.Interrupted || len(replayed) != 6 || calls.Load() != 0 {
		t.Fatal("interrupted selection was mislabeled or executed", recovered, err)
	}
	if replayed[4].SkillSelection == nil || replayed[4].SkillSelection.Selected[0].Path != doc.Path ||
		replayed[4].SkillSelection.Selected[0].Content != doc.Content || replayed[5].Kind != "state" {
		t.Fatal("interrupted selection provenance changed")
	}
}
