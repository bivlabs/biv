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

func TestAutoSkillSelectionUnsupportedDescriptions(t *testing.T) {
	for name, body := range map[string]string{
		"missing":       "plain markdown body",
		"absent":        "---\nname: a\n---\nbody",
		"empty":         "---\ndescription: ''\n---\nbody",
		"alias":         "---\ndescription: *value\n---\nbody",
		"map":           "---\ndescription: {text: yes}\n---\nbody",
		"list":          "---\ndescription: [one, two]\n---\nbody",
		"quoted-escape": "---\ndescription: \"text\\ntext\"\n---\nbody",
		"multiline":     "---\ndescription: first\n second\n---\nbody",
		"duplicate":     "---\ndescription: first\ndescription: second\n---\nbody",
		"unterminated":  "---\ndescription: first\nbody",
		"oversize":      "---\ndescription: " + strings.Repeat("x", 4097) + "\n---\nbody",
	} {
		t.Run(name, func(t *testing.T) {
			input := request(t)
			doc := autoSkillFixture(t, input.Workspace, "a", body)
			usable := autoSkillFixture(t, input.Workspace, "b", autoSkillBody("b"))
			input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(doc), autoSkillRef(usable)},
				MaxCalls: 1, MaxBytes: 524288}
			var calls atomic.Int32
			systems := make(chan string, 1)
			engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if calls.Add(1) == 1 {
					systems <- in.System
				}
				return provider.Turn{Text: "done"}, nil
			}})
			allowFolderSkills(t, engine, input.Workspace)
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			receipts, _ := selectionEvents(t, engine, run.ID)
			if final.State != core.Completed || calls.Load() != 1 || len(receipts) != 2 ||
				receipts[0].Outcome != "prepared" || receipts[0].Error != "" || receipts[1].Outcome != "not-used" {
				t.Fatalf("an unsupported description stopped the run: %+v %+v", final, receipts)
			}
			if candidates := receipts[0].Candidates; len(candidates) != 1 || candidates[0].ID != "b" {
				t.Fatalf("the usable candidate was not offered alone: %+v", receipts[0])
			}
			if drops := receipts[0].Dropped; len(drops) != 1 || drops[0].Ref != autoSkillRef(doc) ||
				drops[0].Status != "unsupported" || drops[0].Reason == "" ||
				strings.Contains(drops[0].Reason, "description unsupported") {
				t.Fatalf("the unsupported candidate was not dropped with a short reason: %+v", drops)
			}
			encoded, err := json.Marshal(receipts[0].Dropped[0])
			if err != nil || !strings.Contains(string(encoded), `"status":"unsupported","reason":"`) {
				t.Fatalf("the journaled drop lacks its status and reason: %s %v", encoded, err)
			}
			if system := <-systems; !strings.Contains(system, `"id":"b"`) || strings.Contains(system, `"id":"a"`) {
				t.Fatalf("the model was offered the wrong candidates:\n%s", system)
			}
		})
	}
}

func TestEarlierUnsupportedSkillReceiptsStillParse(t *testing.T) {
	old := `{"kind":"skill_selection","skill_selection":{"outcome":"unsupported","candidates":[{"scope":"workspace",` +
		`"id":"a","name":"a","description":"","path":"/w/.agents/skills/a/SKILL.md","sha256":"` + strings.Repeat("0", 64) +
		`","bytes":19,"available":true}],"calls":0,"max_calls":1,"bytes":0,"max_bytes":524288,` +
		`"error":"invalid input: workspace/a description unsupported: missing frontmatter description",` +
		`"dropped":[{"scope":"workspace","id":"c","sha256":"` + strings.Repeat("1", 64) + `","status":"missing"}]}}`
	decoder := json.NewDecoder(strings.NewReader(old))
	decoder.DisallowUnknownFields()
	var event core.Event
	if err := decoder.Decode(&event); err != nil {
		t.Fatal(err)
	}
	receipt := event.SkillSelection
	if receipt == nil || receipt.Outcome != "unsupported" || !strings.Contains(receipt.Error, "missing frontmatter description") ||
		len(receipt.Candidates) != 1 || len(receipt.Dropped) != 1 || receipt.Dropped[0].Status != "missing" ||
		receipt.Dropped[0].Reason != "" {
		t.Fatalf("an earlier unsupported receipt changed: %+v", receipt)
	}
}

func TestAutoSkillSelectionHashAndSourceChanges(t *testing.T) {
	for _, change := range []string{"hash", "source", "reference-source", "atomic-second-hash"} {
		t.Run(change, func(t *testing.T) {
			input := request(t)
			input.MaxTurns = 3
			first := autoSkillFixture(t, input.Workspace, "a", autoSkillBody("a"))
			second := autoSkillFixture(t, input.Workspace, "b", autoSkillBody("b"))
			input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(first), autoSkillRef(second)}, MaxCalls: 1, MaxBytes: 524288}
			replacement := filepath.Join(input.Workspace, "replacement")
			if err := os.Mkdir(replacement, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(replacement, "SKILL.md"), []byte(first.Content), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(replacement, "ref.txt"), []byte("redirected"), 0600); err != nil {
				t.Fatal(err)
			}
			replace := func() error {
				directory := filepath.Dir(first.Path)
				if err := os.Rename(directory, filepath.Join(input.Workspace, "original")); err != nil {
					return err
				}
				return os.Symlink(replacement, directory)
			}
			var calls atomic.Int32
			results := make(chan provider.Message, 1)
			engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				switch calls.Add(1) {
				case 1:
					var err error
					args := `{"skills":[{"scope":"workspace","id":"a"}],"reason":"needed"}`
					switch change {
					case "hash":
						err = os.WriteFile(first.Path, []byte(strings.Replace(first.Content, "BODY", "FAIL", 1)), 0600)
					case "source":
						err = replace()
					case "atomic-second-hash":
						args = `{"skills":[{"scope":"workspace","id":"a"},{"scope":"workspace","id":"b"}],"reason":"needed"}`
						err = os.WriteFile(second.Path, []byte(strings.Replace(second.Content, "BODY", "FAIL", 1)), 0600)
					}
					return provider.Turn{ToolCalls: []provider.ToolCall{selectionCall("select", args)}}, err
				case 2:
					if change == "reference-source" {
						if err := replace(); err != nil {
							return provider.Turn{}, err
						}
						return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "ref", Name: "skill_read",
							Arguments: json.RawMessage(`{"scope":"workspace","id":"a","path":"ref.txt"}`)}}}, nil
					}
				}
				for _, message := range in.Messages {
					if message.Role == provider.ToolRole && (message.ToolCallID == "ref" || change != "reference-source" && message.ToolCallID == "select") {
						results <- message
					}
				}
				return provider.Turn{Text: "done"}, nil
			}})
			allowFolderSkills(t, engine, input.Workspace)
			run, err := engine.Submit(t.Context(), input)
			if err != nil || completed(t, engine, run.ID).State != core.Completed {
				t.Fatal("fixture did not finish", err)
			}
			select {
			case result := <-results:
				if !result.IsError {
					t.Fatal("changed hash or source was accepted", result)
				}
			default:
				t.Fatal("missing native failure result")
			}
			receipts, _ := selectionEvents(t, engine, run.ID)
			if change != "reference-source" && (len(receipts) != 2 || receipts[1].Outcome != "failed" || len(receipts[1].Selected) != 0 || receipts[1].Bytes != 0) {
				t.Fatal("changed source partially activated", receipts)
			}
		})
	}
}

func TestAutoSkillSelectionExplicitSlotLimit(t *testing.T) {
	for _, batch := range []bool{false, true} {
		t.Run(fmt.Sprint("batch-", batch), func(t *testing.T) {
			input := request(t)
			for i := 0; i < 7; i++ {
				doc := autoSkillFixture(t, input.Workspace, fmt.Sprint("explicit", i), "explicit")
				input.Skills = append(input.Skills, autoSkillRef(doc))
			}
			a := autoSkillFixture(t, input.Workspace, "a", autoSkillBody("a"))
			b := autoSkillFixture(t, input.Workspace, "b", autoSkillBody("b"))
			input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(a), autoSkillRef(b)}, MaxCalls: 2, MaxBytes: 524288}
			var turns atomic.Int32
			engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				if turns.Add(1) == 1 {
					if batch {
						return provider.Turn{ToolCalls: []provider.ToolCall{selectionCall("both", `{"skills":[{"scope":"workspace","id":"a"},{"scope":"workspace","id":"b"}],"reason":"both"}`)}}, nil
					}
					return provider.Turn{ToolCalls: []provider.ToolCall{
						selectionCall("a", `{"skills":[{"scope":"workspace","id":"a"}],"reason":"one"}`),
						selectionCall("b", `{"skills":[{"scope":"workspace","id":"b"}],"reason":"two"}`),
					}}, nil
				}
				return provider.Turn{Text: "done"}, nil
			}})
			allowFolderSkills(t, engine, input.Workspace)
			run, err := engine.Submit(t.Context(), input)
			if err != nil || completed(t, engine, run.ID).State != core.Completed {
				t.Fatal(err)
			}
			receipts, _ := selectionEvents(t, engine, run.ID)
			selected := 0
			for _, receipt := range receipts {
				selected += len(receipt.Selected)
			}
			if batch && selected != 0 || !batch && selected != 1 || receipts[len(receipts)-1].Outcome != "budget-exhausted" {
				t.Fatal("eight-document bound failed", receipts)
			}
		})
	}
}

func TestAutoSkillSelectionSnapshotIsolation(t *testing.T) {
	input := request(t)
	a := autoSkillFixture(t, input.Workspace, "a", autoSkillBody("a"))
	input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(a)}, MaxCalls: 1, MaxBytes: len(a.Content)}
	started, proceed := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-proceed:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{selectionCall("a", `{"skills":[{"scope":"workspace","id":"a"}],"reason":"needed"}`)}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	allowFolderSkills(t, engine, input.Workspace)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	input.AutoSkills.Candidates[0].ID, input.AutoSkills.MaxCalls = "caller-mutated", 8
	mutate := func(run core.Run) {
		run.Request.AutoSkills.Candidates[0].ID = "snapshot-mutated"
		run.Request.AutoSkills.MaxBytes = 1
	}
	mutate(run)
	snapshot, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	mutate(snapshot)
	for _, event := range events {
		if event.Run != nil {
			mutate(*event.Run)
		}
		if event.SkillSelection != nil && len(event.SkillSelection.Candidates) > 0 {
			event.SkillSelection.Candidates[0].Path = "mutated"
		}
	}
	status, _, err := engine.Status(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	mutate(status)
	snapshot, _, _, err = engine.EventBatch(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	mutate(snapshot)
	snapshot, _, err = engine.Event(run.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	mutate(snapshot)
	for _, listed := range engine.List() {
		mutate(listed)
	}
	close(proceed)
	if final := completed(t, engine, run.ID); final.State != core.Completed || final.Request.AutoSkills.Candidates[0].ID != "a" || final.Request.AutoSkills.MaxCalls != 1 {
		t.Fatal("public mutation altered admission", final)
	}
	receipts, _ := selectionEvents(t, engine, run.ID)
	if len(receipts) != 2 || receipts[1].Outcome != "selected" {
		t.Fatal("public mutation changed selection", receipts)
	}
}

func TestAutoSkillSelectionDescendantsAndOrdinaryTurnLimit(t *testing.T) {
	input := request(t)
	input.MaxTasks, input.TaskTurns, input.MaxTurns = 1, 1, 3
	a := autoSkillFixture(t, input.Workspace, "a", autoSkillBody("a"))
	input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(a)}, MaxCalls: 1, MaxBytes: len(a.Content)}
	childInput := make(chan provider.Input, 1)
	var rootCalls atomic.Int32
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[len(in.Messages)-1].Content == "child task" {
			childInput <- in
			return provider.Turn{Text: "child done"}, nil
		}
		switch rootCalls.Add(1) {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{
				selectionCall("select", `{"skills":[{"scope":"workspace","id":"a"}],"reason":"root only"}`),
				{ID: "spawn", Name: "task_spawn", Arguments: json.RawMessage(`{"request_id":"child","prompt":"child task","mode":"plan","max_turns":1,"max_tokens":100,"timeout_seconds":5}`)},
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
		t.Fatal(final)
	}
	select {
	case in := <-childInput:
		data, _ := json.Marshal(in)
		if strings.Contains(string(data), "BODY-SECRET") || strings.Contains(in.System, a.Description) {
			t.Fatal("child inherited automatic selection context")
		}
		for _, tool := range in.Tools {
			if tool.Name == "skill_select" || tool.Name == "skill_read" {
				t.Fatal("child inherited selection tools")
			}
		}
	default:
		t.Fatal("child did not execute")
	}
	for _, child := range engine.List() {
		if child.ParentRunID == run.ID && child.Request.AutoSkills != nil {
			t.Fatal("child inherited candidate policy")
		}
	}

	limited := request(t)
	limited.MaxTurns = 1
	doc := autoSkillFixture(t, limited.Workspace, "a", autoSkillBody("a"))
	limited.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(doc)}, MaxCalls: 8, MaxBytes: 524288}
	var calls atomic.Int32
	other := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		calls.Add(1)
		return provider.Turn{ToolCalls: []provider.ToolCall{selectionCall("a", `{"skills":[],"reason":"none"}`)}}, nil
	}})
	run, err = other.Submit(t.Context(), limited)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, other, run.ID); final.State != core.Failed || !strings.Contains(final.Error, core.ErrTurnLimit.Error()) || calls.Load() != 1 {
		t.Fatal("selection bypassed normal turn budget", final)
	}
}

func TestAutoSkillSelectionNotUsedDoesNotClaimSuccess(t *testing.T) {
	input := request(t)
	doc := autoSkillFixture(t, input.Workspace, "a", autoSkillBody("a"))
	input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(doc)}, MaxCalls: 1, MaxBytes: 524288}
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{}, errors.New("fixture provider failed")
	}})
	allowFolderSkills(t, engine, input.Workspace)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Failed {
		t.Fatal("failure mislabeled", final)
	}
	receipts, _ := selectionEvents(t, engine, run.ID)
	if len(receipts) != 2 || receipts[1].Outcome != "not-used" || receipts[1].Calls != 0 {
		t.Fatal("silence inferred as explicit none", receipts)
	}
}

func TestAutoSkillSelectionDisabledPreservesHistory(t *testing.T) {
	input := request(t)
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		for _, tool := range in.Tools {
			if tool.Name == "skill_select" {
				return provider.Turn{}, errors.New("selection advertised without opt-in")
			}
		}
		if strings.Contains(in.System, "automatic skill") {
			return provider.Turn{}, errors.New("selection changed disabled system")
		}
		return provider.Turn{Text: "done"}, nil
	}})
	run, err := engine.Submit(t.Context(), input)
	if err != nil || completed(t, engine, run.ID).State != core.Completed {
		t.Fatal(err)
	}
	receipts, events := selectionEvents(t, engine, run.ID)
	if len(receipts) != 0 || calls.Load() != 1 {
		t.Fatal("disabled selection added events or provider calls")
	}
	messages := 0
	for _, event := range events {
		if event.Message != nil {
			messages++
		}
	}
	if messages != 2 {
		t.Fatal("disabled native history changed", messages)
	}
}

func TestAutoSkillSelectionRootReloadCannotRedirectIdenticalBody(t *testing.T) {
	input := request(t)
	roots := []string{t.TempDir(), t.TempDir()}
	for i := range roots {
		var err error
		roots[i], err = filepath.EvalSymlinks(roots[i])
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(roots[i], "a")
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte(autoSkillBody("a")), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var engine *core.Engine
	var calls atomic.Int32
	engine = budgetEngine(t, backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			_, err := engine.Skills.Reload(ctx, skills.ReloadRequest{Workspace: input.Workspace, RequestID: "replace",
				ExpectedRevision: 1, ApprovedRoots: []skills.Root{{Scope: "user", Path: roots[1]}}})
			return provider.Turn{ToolCalls: []provider.ToolCall{
				selectionCall("a", `{"skills":[{"scope":"user","id":"a"}],"reason":"needed"}`),
			}}, err
		}
		return provider.Turn{Text: "done"}, nil
	}})
	engine.Skills.UserRoot = t.TempDir()
	if _, err := engine.Skills.Reload(t.Context(), skills.ReloadRequest{Workspace: input.Workspace, RequestID: "approve",
		ApprovedRoots: []skills.Root{{Scope: "user", Path: roots[0]}}}); err != nil {
		t.Fatal(err)
	}
	doc, err := engine.Skills.Get(t.Context(), input.Workspace, "user", "a")
	if err != nil {
		t.Fatal(err)
	}
	input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(doc)}, MaxCalls: 1, MaxBytes: 524288}
	run, err := engine.Submit(t.Context(), input)
	if err != nil || completed(t, engine, run.ID).State != core.Completed {
		t.Fatal(err)
	}
	receipts, _ := selectionEvents(t, engine, run.ID)
	if len(receipts) != 2 || receipts[1].Outcome != "failed" || len(receipts[1].Selected) != 0 ||
		receipts[0].Candidates[0].Path != filepath.Join(roots[0], "a", "SKILL.md") {
		t.Fatal("root reload redirected a prepared candidate", receipts)
	}
}

func TestAutoSkillSelectionDenialsBeforeDocumentReads(t *testing.T) {
	for _, budget := range []string{"calls", "bytes"} {
		t.Run(budget, func(t *testing.T) {
			input := request(t)
			a := autoSkillFixture(t, input.Workspace, "a", autoSkillBody("a"))
			input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(a)}, MaxCalls: 1, MaxBytes: 1}
			var calls atomic.Int32
			engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				if calls.Add(1) == 1 {
					if err := os.Remove(a.Path); err != nil {
						return provider.Turn{}, err
					}
					attempts := []provider.ToolCall{}
					if budget == "calls" {
						attempts = append(attempts, selectionCall("bad", `{"skills":null,"reason":"bad"}`))
					}
					attempts = append(attempts, selectionCall("denied", `{"skills":[{"scope":"workspace","id":"a"}],"reason":"needed"}`))
					return provider.Turn{ToolCalls: attempts}, nil
				}
				return provider.Turn{Text: "done"}, nil
			}})
			allowFolderSkills(t, engine, input.Workspace)
			run, err := engine.Submit(t.Context(), input)
			if err != nil || completed(t, engine, run.ID).State != core.Completed {
				t.Fatal(err)
			}
			receipts, _ := selectionEvents(t, engine, run.ID)
			last := receipts[len(receipts)-1]
			if last.Outcome != "budget-exhausted" || last.Bytes != 0 || !strings.Contains(last.Error, "budget exhausted") {
				t.Fatal("denial touched missing document before checking budget", receipts)
			}
		})
	}
}

func TestAutoSkillSelectionUsesOrdinaryContextBudget(t *testing.T) {
	input := request(t)
	input.ContextBytes = 16000
	doc := autoSkillFixture(t, input.Workspace, "a", autoSkillBody("a")+strings.Repeat("x", 20000))
	input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(doc)}, MaxCalls: 1, MaxBytes: len(doc.Content)}
	var calls atomic.Int32
	results := make(chan provider.Message, 1)
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{selectionCall("a", `{"skills":[{"scope":"workspace","id":"a"}],"reason":"needed"}`)}}, nil
		}
		results <- in.Messages[len(in.Messages)-1]
		return provider.Turn{Text: "done"}, nil
	}})
	allowFolderSkills(t, engine, input.Workspace)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	if final.State != core.Completed || calls.Load() != 2 {
		t.Fatal("selection bypassed the ordinary context budget", final.State, final.Error, calls.Load())
	}
	if result := <-results; result.Role != provider.ToolRole || len(result.Content) > input.ContextBytes/8 ||
		!strings.Contains(result.Content, "\n\nNote: this skill_select result is ") {
		t.Fatalf("the selected document did not reach the model folded: %d bytes %.120q", len(result.Content), result.Content)
	}
	receipts, events := selectionEvents(t, engine, run.ID)
	if len(receipts) != 2 || receipts[1].Outcome != "selected" {
		t.Fatal("context boundary did not retain selection provenance", receipts)
	}
	foldedSelection, whole := false, false
	for _, event := range events {
		if event.ToolFold != nil && len(event.ToolFold.Results) == 1 && event.ToolFold.Results[0].Tool == "skill_select" {
			foldedSelection = true
		}
		if event.Message != nil && event.Message.Role == provider.ToolRole && strings.Contains(event.Message.Content, strings.Repeat("x", 20000)) {
			whole = true
		}
	}
	if !foldedSelection || !whole {
		t.Fatalf("the fold was not journaled (%t) or the journal lost the whole document (%t)", foldedSelection, whole)
	}
}
