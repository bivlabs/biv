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

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
)

func packSkill(t *testing.T, engine *core.Engine, workspace, root, id, body string) skills.Document {
	t.Helper()
	directory := filepath.Join(root, id)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "ref.txt"), []byte("pack-reference-"+id), 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := engine.Skills.Get(t.Context(), workspace, "pack", id)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func preparedReceipt(t *testing.T, engine *core.Engine, id core.RunID) core.SkillSelection {
	t.Helper()
	receipts, _ := selectionEvents(t, engine, id)
	if len(receipts) == 0 || receipts[0].Outcome != "prepared" {
		t.Fatalf("missing prepared receipt: %+v", receipts)
	}
	return receipts[0]
}

func TestSkillPackReferencesWorkExplicitlyAndAutomatically(t *testing.T) {
	input := request(t)
	input.Mode, input.MaxTurns = "plan", 3
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inputs := make(chan provider.Input, 3)
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		inputs <- in
		switch calls.Add(1) {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{
				selectionCall("select", `{"skills":[{"scope":"pack","id":"chosen"}],"reason":"pack guidance"}`)}}, nil
		case 2:
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "chosen-ref", Name: "skill_read", Arguments: json.RawMessage(`{"scope":"pack","id":"chosen","path":"ref.txt"}`)},
				{ID: "pinned-ref", Name: "skill_read", Arguments: json.RawMessage(`{"scope":"pack","id":"pinned","path":"ref.txt"}`)}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	if _, err := engine.Skills.AddPackRoot(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	pinned := packSkill(t, engine, input.Workspace, root, "pinned", "PINNED-PACK-BODY")
	chosen := packSkill(t, engine, input.Workspace, root, "chosen", "---\nname: \"chosen\"\ndescription: \"Pick when the pack applies\"\n---\nCHOSEN-PACK-BODY")
	input.Skills = []skills.Ref{autoSkillRef(pinned)}
	input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(chosen)}, MaxCalls: 1, MaxBytes: len(chosen.Content)}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatal(final.Error)
	}
	first, _, third := <-inputs, <-inputs, <-inputs
	if !strings.Contains(first.System, "PINNED-PACK-BODY") || !strings.Contains(first.System, "Pick when the pack applies") ||
		strings.Contains(first.System, "CHOSEN-PACK-BODY") {
		t.Fatal("pack pin or candidate metadata did not reach the model", first.System)
	}
	for _, tool := range first.Tools {
		if (tool.Name == "skill_select" || tool.Name == "skill_read") && !strings.Contains(string(tool.Parameters), `"pack"`) {
			t.Fatalf("%s does not accept the pack scope: %s", tool.Name, tool.Parameters)
		}
	}
	results := map[string]provider.Message{}
	for _, message := range third.Messages {
		if message.Role == provider.ToolRole {
			results[message.ToolCallID] = message
		}
	}
	for _, id := range []string{"select", "chosen-ref", "pinned-ref"} {
		if results[id].IsError || !strings.Contains(results[id].Content, "pack") {
			t.Fatalf("%s failed: %+v", id, results[id])
		}
	}
	receipts, _ := selectionEvents(t, engine, run.ID)
	if len(receipts) != 2 || receipts[1].Outcome != "selected" || receipts[1].Selected[0].Scope != "pack" {
		t.Fatalf("pack selection receipts: %+v", receipts)
	}
}

func TestAutoSkillCandidatesPastTheBudgetAreLeftOutAndRecorded(t *testing.T) {
	input := request(t)
	input.Mode = "plan"
	var refs []skills.Ref
	for i := 0; i < 64; i++ {
		id := fmt.Sprintf("c%02d", i)
		doc := autoSkillFixture(t, input.Workspace, id, "---\nname: "+id+strings.Repeat("n", 200)+
			"\ndescription: "+strings.Repeat("Pick when the task needs this guidance ", 6)+"\n---\nbody "+id)
		refs = append(refs, autoSkillRef(doc))
	}
	input.AutoSkills = &core.AutoSkillPolicy{Candidates: refs, MaxCalls: 1, MaxBytes: 65536}
	systems := make(chan string, 1)
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		systems <- in.System
		return provider.Turn{Text: "done"}, nil
	}})
	allowFolderSkills(t, engine, input.Workspace)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatal(final.Error)
	}
	prepared := preparedReceipt(t, engine, run.ID)
	kept := len(prepared.Candidates)
	if kept == 0 || len(prepared.Omitted) == 0 || kept+len(prepared.Omitted) != 64 {
		t.Fatalf("omitted candidates not recorded: %d kept, %d omitted", kept, len(prepared.Omitted))
	}
	for i, ref := range prepared.Omitted {
		if ref != refs[kept+i] {
			t.Fatalf("omitted candidates are not the trailing ones in order: %+v", prepared.Omitted)
		}
	}
	system := <-systems
	if !strings.Contains(system, `"id":"c00"`) || strings.Contains(system, `"id":"c63"`) || !strings.Contains(system, "\u2026") {
		t.Fatal("model saw candidates past the budget or full descriptions")
	}
}

func TestAutoSkillStaleCandidatesAreDroppedAndRecorded(t *testing.T) {
	input := request(t)
	input.Mode, input.MaxTurns = "plan", 3
	changed := autoSkillFixture(t, input.Workspace, "changed", autoSkillBody("changed"))
	missing := autoSkillFixture(t, input.Workspace, "missing", autoSkillBody("missing"))
	kept := autoSkillFixture(t, input.Workspace, "kept", autoSkillBody("kept"))
	if err := os.WriteFile(changed.Path, []byte(autoSkillBody("changed")+" edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Dir(missing.Path)); err != nil {
		t.Fatal(err)
	}
	current, err := allowedCatalog(t, input.Workspace).Get(t.Context(), input.Workspace, "workspace", "changed")
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan provider.Message, 1)
	systems := make(chan string, 2)
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			systems <- in.System
			return provider.Turn{ToolCalls: []provider.ToolCall{
				selectionCall("select", `{"skills":[{"scope":"workspace","id":"changed"}],"reason":"stale"}`)}}, nil
		}
		for _, message := range in.Messages {
			if message.Role == provider.ToolRole && message.ToolCallID == "select" {
				results <- message
			}
		}
		return provider.Turn{Text: "done"}, nil
	}})
	input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(changed), autoSkillRef(missing), autoSkillRef(kept)},
		MaxCalls: 1, MaxBytes: 65536}
	allowFolderSkills(t, engine, input.Workspace)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatal("a stale candidate stopped the run:", final.Error)
	}
	prepared := preparedReceipt(t, engine, run.ID)
	want := []core.SkillCandidateDrop{
		{Ref: autoSkillRef(changed), Status: "changed", ObservedSHA256: current.SHA256},
		{Ref: autoSkillRef(missing), Status: "missing"},
	}
	if len(prepared.Candidates) != 1 || prepared.Candidates[0].ID != "kept" || fmt.Sprint(prepared.Dropped) != fmt.Sprint(want) {
		t.Fatalf("stale candidates not dropped and recorded: %+v", prepared)
	}
	if system := <-systems; strings.Contains(system, changed.Description) || !strings.Contains(system, kept.Description) {
		t.Fatal("model saw a stale candidate")
	}
	if result := <-results; !result.IsError {
		t.Fatal("a dropped candidate was selectable", result)
	}

	none := input
	none.RequestID = "none-left"
	none.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(missing)}, MaxCalls: 1, MaxBytes: 65536}
	calls.Store(0)
	empty, err := engine.Submit(t.Context(), none)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, empty.ID); final.State != core.Completed {
		t.Fatal("a run with every candidate dropped stopped:", final.Error)
	}
	if system := <-systems; strings.Contains(system, "automatic skill candidates") {
		t.Fatal("a run with no candidates left was offered candidate metadata")
	}
	<-results

	explicit := input
	explicit.RequestID, explicit.AutoSkills = "explicit", nil
	explicit.Skills = []skills.Ref{autoSkillRef(changed)}
	pinned, err := engine.Submit(t.Context(), explicit)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, pinned.ID); final.State != core.Failed || !strings.Contains(final.Error, "select its new hash") {
		t.Fatal("a stale explicit pin did not keep failing the run:", final.Error)
	}
}

func TestAutoSkillTasksOptInGivesEachDescendantItsOwnBudget(t *testing.T) {
	input := request(t)
	input.MaxTasks, input.TaskTurns, input.MaxTurns = 1, 2, 4
	a := autoSkillFixture(t, input.Workspace, "a", autoSkillBody("a"))
	input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(a)}, MaxCalls: 1, MaxBytes: len(a.Content), Tasks: true}
	childInputs := make(chan provider.Input, 2)
	var rootCalls, childCalls atomic.Int32
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "child task" {
			childInputs <- in
			if childCalls.Add(1) == 1 {
				return provider.Turn{ToolCalls: []provider.ToolCall{
					selectionCall("child-select", `{"skills":[{"scope":"workspace","id":"a"}],"reason":"child needs it"}`)}}, nil
			}
			return provider.Turn{Text: "child done"}, nil
		}
		switch rootCalls.Add(1) {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{
				selectionCall("select", `{"skills":[{"scope":"workspace","id":"a"}],"reason":"root needs it"}`),
				{ID: "spawn", Name: "task_spawn", Arguments: json.RawMessage(`{"request_id":"child","prompt":"child task","mode":"plan","max_turns":2,"max_tokens":100,"timeout_seconds":5}`)},
			}}, nil
		case 2:
			for _, message := range in.Messages {
				if message.Role == provider.ToolRole && message.ToolCallID == "spawn" {
					var child core.Run
					if err := json.Unmarshal([]byte(message.Content), &child); err != nil {
						return provider.Turn{}, err
					}
					args, err := json.Marshal(map[string]core.RunID{"id": child.ID})
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "wait", Name: "task_wait", Arguments: args}}}, err
				}
			}
			return provider.Turn{}, errors.New("missing child admission result")
		}
		return provider.Turn{Text: "root done"}, nil
	}})
	allowFolderSkills(t, engine, input.Workspace)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatal(final.Error)
	}
	first := <-childInputs
	if !strings.Contains(first.System, a.Description) {
		t.Fatal("child did not see the inherited candidates")
	}
	var child core.Run
	for _, candidate := range engine.List() {
		if candidate.ParentRunID == run.ID {
			child = candidate
		}
	}
	if child.ID == "" || child.Request.AutoSkills == nil || !child.Request.AutoSkills.Tasks ||
		child.Request.AutoSkills.MaxCalls != 1 || len(child.Request.AutoSkills.Candidates) != 1 {
		t.Fatalf("child policy: %+v", child.Request.AutoSkills)
	}
	if final := completed(t, engine, child.ID); final.State != core.Completed {
		t.Fatal(final.Error)
	}
	for _, id := range []core.RunID{run.ID, child.ID} {
		receipts, _ := selectionEvents(t, engine, id)
		if len(receipts) != 2 || receipts[0].Outcome != "prepared" || receipts[1].Outcome != "selected" || receipts[1].Calls != 1 {
			t.Fatalf("run %s did not spend its own budget: %+v", id, receipts)
		}
	}
}
