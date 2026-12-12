package core_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
)

func TestSelectedSkillReachesModelAndCannotWidenGrants(t *testing.T) {
	input := request(t)
	input.Mode = "plan"
	content := "---\nname: opaque-fixture\nallowed-tools: write_file\n---\nopaque-skill-body-42"
	directory := filepath.Join(input.Workspace, ".agents", "skills", "example")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "reference.txt"), []byte("reference-sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	inputs := make(chan provider.Input, 2)
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		inputs <- in
		if calls.Add(1) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "allowed", Name: "skill_read", Arguments: json.RawMessage(`{"scope":"workspace","id":"example","path":"reference.txt"}`)},
				{ID: "unselected", Name: "skill_read", Arguments: json.RawMessage(`{"scope":"user","id":"example","path":"SKILL.md"}`)},
				{ID: "write", Name: "write_file", Arguments: json.RawMessage(`{"path":"unauthorized.txt","content":"no"}`)},
			}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}}
	engine := budgetEngine(t, adapter)
	allowFolderSkills(t, engine, input.Workspace)
	doc, err := engine.Skills.Get(t.Context(), input.Workspace, "workspace", "example")
	if err != nil {
		t.Fatal(err)
	}
	input.Skills = []skills.Ref{{Scope: doc.Scope, ID: doc.ID, SHA256: doc.SHA256}}
	run, err := engine.Submit(t.Context(), input)
	if err != nil || completed(t, engine, run.ID).State != core.Completed {
		t.Fatal("skill run failed", err)
	}
	first, second := <-inputs, <-inputs
	encoded, err := json.Marshal([]skills.Document{doc})
	if err != nil || !strings.Contains(first.System, string(encoded)) {
		t.Fatal("exact selected document did not reach model")
	}
	results := map[string]provider.Message{}
	for _, message := range second.Messages {
		if message.Role == provider.ToolRole {
			results[message.ToolCallID] = message
		}
	}
	var reference skills.Reference
	if err := json.Unmarshal([]byte(results["allowed"].Content), &reference); err != nil ||
		reference.Content != "reference-sentinel" || results["allowed"].IsError {
		t.Fatalf("selected reference: %+v %v", results["allowed"], err)
	}
	if !results["unselected"].IsError || !results["write"].IsError {
		t.Fatalf("skill widened scope or grants: %+v", results)
	}
	if _, err := os.Stat(filepath.Join(input.Workspace, "unauthorized.txt")); !os.IsNotExist(err) {
		t.Fatal("skill granted a file write", err)
	}
	event := runEvent(t, engine, run.ID, func(event core.Event) bool { return event.Kind == "skills_projection" })
	if len(event.Skills) != 1 || event.Skills[0].Content != content || event.Skills[0].SHA256 != doc.SHA256 {
		t.Fatalf("projection: %+v", event)
	}
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	input.RequestID = "changed-skill"
	stale, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if completed(t, engine, stale.ID).State != core.Failed || calls.Load() != 2 {
		t.Fatal("changed skill reached the provider")
	}
}

func TestUndecidedFolderSkillsNeverReachARun(t *testing.T) {
	input := request(t)
	input.Mode = "plan"
	doc := autoSkillFixture(t, input.Workspace, "review", "folder-skill-body")
	var calls atomic.Int32
	inputs := make(chan provider.Input, 1)
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		inputs <- in
		return provider.Turn{Text: "done"}, nil
	}})
	input.Skills = []skills.Ref{autoSkillRef(doc)}
	if run, err := engine.Submit(t.Context(), input); err == nil {
		if final := completed(t, engine, run.ID); final.State == core.Completed {
			t.Fatalf("a run used an undecided folder's skill: %+v", final)
		}
	}
	if _, err := engine.Skills.DecideFolderSkills(t.Context(), input.Workspace, skills.FolderDeclined); err != nil {
		t.Fatal(err)
	}
	input.RequestID = "declined"
	if run, err := engine.Submit(t.Context(), input); err == nil {
		if final := completed(t, engine, run.ID); final.State == core.Completed {
			t.Fatalf("a run used a declined folder's skill: %+v", final)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("a refused folder skill reached the model")
	}
	allowFolderSkills(t, engine, input.Workspace)
	input.RequestID = "allowed"
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("an allowed folder's skill did not run: %+v", final)
	}
	if in := <-inputs; !strings.Contains(in.System, "folder-skill-body") {
		t.Fatal("the allowed skill did not reach the model")
	}
}
