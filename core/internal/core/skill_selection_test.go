package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func autoSkillFixture(t *testing.T, workspace, id, body string) skills.Document {
	t.Helper()
	directory := filepath.Join(workspace, ".agents", "skills", id)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "ref.txt"), []byte("reference-"+id), 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := allowedCatalog(t, workspace).Get(t.Context(), workspace, "workspace", id)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func allowedCatalog(t *testing.T, workspace string) skills.Catalog {
	t.Helper()
	catalog, err := skills.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.DecideFolderSkills(t.Context(), workspace, skills.FolderAllowed); err != nil {
		t.Fatal(err)
	}
	return catalog
}

func allowFolderSkills(t *testing.T, engine *core.Engine, workspace string) {
	t.Helper()
	if _, err := engine.Skills.DecideFolderSkills(t.Context(), workspace, skills.FolderAllowed); err != nil {
		t.Fatal(err)
	}
}

func autoSkillRef(doc skills.Document) skills.Ref {
	return skills.Ref{Scope: doc.Scope, ID: doc.ID, SHA256: doc.SHA256}
}

func autoSkillBody(id string) string {
	return "---\nname: " + id + "\ndescription: Guidance for " + id + "\nallowed-tools: write_file run_command\nmodel: some-other-provider\nmetadata:\n  opaque: advisory\n---\nBODY-SECRET-" + id
}

func selectionCall(id, arguments string) provider.ToolCall {
	return provider.ToolCall{ID: id, Name: "skill_select", Arguments: json.RawMessage(arguments)}
}

func selectionEvents(t *testing.T, engine *core.Engine, id core.RunID) ([]core.SkillSelection, []core.Event) {
	t.Helper()
	_, events, _, err := engine.Snapshot(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var receipts []core.SkillSelection
	for _, event := range events {
		if event.Kind == "skill_selection" {
			if event.SkillSelection == nil {
				t.Fatal("selection event missing structured receipt")
			}
			receipts = append(receipts, *event.SkillSelection)
		}
	}
	return receipts, events
}

func TestAutoSkillSelectionAdmission(t *testing.T) {
	base := request(t)
	ref := skills.Ref{Scope: "workspace", ID: "a", SHA256: strings.Repeat("a", 64)}
	base.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{ref}, MaxCalls: 1, MaxBytes: 1}
	for name, mutate := range map[string]func(*core.Request){
		"empty": func(r *core.Request) { r.AutoSkills.Candidates = nil },
		"sixty-five": func(r *core.Request) {
			for i := 0; i < 64; i++ {
				r.AutoSkills.Candidates = append(r.AutoSkills.Candidates, skills.Ref{Scope: "user", ID: fmt.Sprint("s", i), SHA256: ref.SHA256})
			}
		},
		"duplicate":     func(r *core.Request) { r.AutoSkills.Candidates = append(r.AutoSkills.Candidates, ref) },
		"overlap":       func(r *core.Request) { r.Skills = []skills.Ref{ref} },
		"invalid-hash":  func(r *core.Request) { r.AutoSkills.Candidates[0].SHA256 = "abc" },
		"invalid-scope": func(r *core.Request) { r.AutoSkills.Candidates[0].Scope = "all" },
		"invalid-id":    func(r *core.Request) { r.AutoSkills.Candidates[0].ID = "../a" },
		"zero-calls":    func(r *core.Request) { r.AutoSkills.MaxCalls = 0 },
		"nine-calls":    func(r *core.Request) { r.AutoSkills.MaxCalls = 9 },
		"zero-bytes":    func(r *core.Request) { r.AutoSkills.MaxBytes = 0 },
		"large-bytes":   func(r *core.Request) { r.AutoSkills.MaxBytes = 524289 },
		"full-explicit": func(r *core.Request) {
			for i := 0; i < 8; i++ {
				r.Skills = append(r.Skills, skills.Ref{Scope: "user", ID: fmt.Sprint("s", i), SHA256: ref.SHA256})
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			input, err := core.ParseRequest(base)
			if err != nil {
				t.Fatal(err)
			}
			mutate(&input)
			if _, err := core.ParseRequest(input); !errors.Is(err, core.ErrInvalid) {
				t.Fatalf("invalid policy admitted: %v", err)
			}
		})
	}
	parsed, err := core.ParseRequest(base)
	if err != nil {
		t.Fatal(err)
	}
	base.AutoSkills.MaxCalls = 8
	base.AutoSkills.Candidates[0].ID = "changed"
	if parsed.AutoSkills.MaxCalls != 1 || parsed.AutoSkills.Candidates[0].ID != "a" {
		t.Fatal("ParseRequest retained caller-owned policy")
	}
	parsed.AutoSkills.MaxCalls, parsed.AutoSkills.MaxBytes = 8, 524288
	for i := 0; i < 63; i++ {
		parsed.AutoSkills.Candidates = append(parsed.AutoSkills.Candidates, skills.Ref{Scope: "pack", ID: fmt.Sprint("p", i), SHA256: ref.SHA256})
	}
	if _, err := core.ParseRequest(parsed); err != nil {
		t.Fatal("inclusive upper boundaries rejected", err)
	}
}

func TestAutoSkillSelectionNativeProjectionAndReplay(t *testing.T) {
	input := request(t)
	input.Mode, input.MaxTurns = "plan", 3
	explicit := autoSkillFixture(t, input.Workspace, "explicit", "explicit guidance")
	chosen := autoSkillFixture(t, input.Workspace, "chosen", autoSkillBody("chosen"))
	hidden := autoSkillFixture(t, input.Workspace, "hidden", autoSkillBody("hidden"))
	input.Skills = []skills.Ref{autoSkillRef(explicit)}
	input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(chosen), autoSkillRef(hidden)}, MaxCalls: 2, MaxBytes: len(chosen.Content)}
	var calls atomic.Int32
	inputs := make(chan provider.Input, 4)
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		inputs <- in
		switch calls.Add(1) {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "before", Name: "skill_read", Arguments: json.RawMessage(`{"scope":"workspace","id":"chosen","path":"ref.txt"}`)},
				selectionCall("select", `{"skills":[{"scope":"workspace","id":"chosen"}],"reason":"needed for the task"}`),
			}}, nil
		case 2:
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "after", Name: "skill_read", Arguments: json.RawMessage(`{"scope":"workspace","id":"chosen","path":"ref.txt"}`)},
				{ID: "explicit", Name: "skill_read", Arguments: json.RawMessage(`{"scope":"workspace","id":"explicit","path":"ref.txt"}`)},
				{ID: "hidden", Name: "skill_read", Arguments: json.RawMessage(`{"scope":"workspace","id":"hidden","path":"SKILL.md"}`)},
				{ID: "write", Name: "write_file", Arguments: json.RawMessage(`{"path":"unauthorized","content":"no"}`)},
				{ID: "exec", Name: "run_command", Arguments: json.RawMessage(`{"argv":["false"],"timeout_seconds":1}`)},
			}}, nil
		default:
			return provider.Turn{Text: "done"}, nil
		}
	}}
	engine, _, _ := boundEngine(t, adapter)
	allowFolderSkills(t, engine, input.Workspace)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	if final.State != core.Completed {
		t.Fatal(final.Error)
	}
	first, second, third := <-inputs, <-inputs, <-inputs
	for _, in := range []provider.Input{first, second, third} {
		if in.Credential.AccessToken != "fixture-before" || in.Model != input.Model || in.MaxTokens != input.MaxTokens {
			t.Fatal("selection changed provider/account/model budget")
		}
		if !reflect.DeepEqual(in.Tools, first.Tools) || in.System != first.System {
			t.Fatal("tool definitions or system changed within run")
		}
	}
	initial, _ := json.Marshal(first)
	if strings.Contains(string(initial), "BODY-SECRET") || strings.Contains(first.System, chosen.Path) ||
		!strings.Contains(first.System, chosen.Description) || !strings.Contains(first.System, hidden.Description) {
		t.Fatalf("initial input was not metadata-only: %s", initial)
	}
	next, _ := json.Marshal(second.Messages)
	if strings.Count(string(next), "BODY-SECRET-chosen") != 1 || strings.Contains(string(next), "BODY-SECRET-hidden") {
		t.Fatal("selection body entered conversation incorrectly", string(next))
	}
	results := map[string]provider.Message{}
	for _, message := range third.Messages {
		if message.Role == provider.ToolRole {
			results[message.ToolCallID] = message
		}
	}
	for _, id := range []string{"before", "hidden", "write", "exec"} {
		if !results[id].IsError {
			t.Errorf("%s widened grants or exposed an unselected candidate", id)
		}
	}
	for _, id := range []string{"after", "explicit", "select"} {
		if results[id].IsError || results[id].Content == "" {
			t.Errorf("%s failed: %+v", id, results[id])
		}
	}
	receipts, events := selectionEvents(t, engine, run.ID)
	if len(receipts) != 2 || receipts[0].Outcome != "prepared" || receipts[1].Outcome != "selected" ||
		receipts[1].Calls != 1 || receipts[1].Bytes != len(chosen.Content) || len(receipts[1].Selected) != 1 ||
		receipts[1].Selected[0].Path != chosen.Path || receipts[1].Reason != "needed for the task" {
		t.Fatalf("selection provenance: %+v", receipts)
	}
	for _, event := range events {
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		var replay core.Event
		if err := json.Unmarshal(raw, &replay); err != nil {
			t.Fatal(err)
		}
		reencoded, _ := json.Marshal(replay)
		if string(raw) != string(reencoded) {
			t.Fatal("native event replay changed bytes")
		}
		if strings.Contains(string(raw), "BODY-SECRET-hidden") {
			t.Fatal("unselected body persisted")
		}
	}
	continuation := input
	continuation.RequestID, continuation.SessionID = "continue", run.SessionID
	continuation.Skills, continuation.AutoSkills = nil, nil
	continued, err := engine.Submit(t.Context(), continuation)
	if err != nil || completed(t, engine, continued.ID).State != core.Completed {
		t.Fatal("continuation failed", err)
	}
	replayed := <-inputs
	data, _ := json.Marshal(replayed.Messages)
	if strings.Count(string(data), "BODY-SECRET-chosen") != 1 {
		t.Fatal("native history duplicated or dropped selected result")
	}
	for _, tool := range replayed.Tools {
		if tool.Name == "skill_select" || tool.Name == "skill_read" {
			t.Fatal("continuation inherited selection authority")
		}
	}
}

func TestAutoSkillSelectionOutcomesAndLimits(t *testing.T) {
	for _, test := range []struct {
		name  string
		args  []string
		calls int
		bytes int
		want  []string
	}{
		{"none", []string{`{"skills":[],"reason":"nothing relevant"}`}, 1, 0, []string{"prepared", "none"}},
		{"not-used", nil, 1, 0, []string{"prepared", "not-used"}},
		{"malformed-counted", []string{`{"skills":null,"reason":"x"}`, `{"skills":[],"reason":"none"}`}, 1, 0, []string{"prepared", "failed", "budget-exhausted"}},
		{"unknown", []string{`{"skills":[{"scope":"workspace","id":"unknown"}],"reason":"x"}`}, 1, 0, []string{"prepared", "failed"}},
		{"model-hash", []string{`{"skills":[{"scope":"workspace","id":"a","sha256":"bad"}],"reason":"x"}`}, 1, 0, []string{"prepared", "failed"}},
		{"missing-array", []string{`{"reason":"x"}`}, 1, 0, []string{"prepared", "failed"}},
		{"blank-reason", []string{`{"skills":[],"reason":"  "}`}, 1, 0, []string{"prepared", "failed"}},
		{"long-reason", []string{`{"skills":[],"reason":"` + strings.Repeat("x", 2049) + `"}`}, 1, 0, []string{"prepared", "failed"}},
		{"exact-reason", []string{`{"skills":[],"reason":"` + strings.Repeat("x", 2048) + `"}`}, 1, 0, []string{"prepared", "none"}},
		{"duplicate-batch", []string{`{"skills":[{"scope":"workspace","id":"a"},{"scope":"workspace","id":"a"}],"reason":"x"}`}, 1, 0, []string{"prepared", "failed"}},
		{"duplicate-selected", []string{`{"skills":[{"scope":"workspace","id":"a"}],"reason":"x"}`, `{"skills":[{"scope":"workspace","id":"a"}],"reason":"x"}`}, 2, 0, []string{"prepared", "selected", "failed"}},
		{"exact-bytes", []string{`{"skills":[{"scope":"workspace","id":"a"}],"reason":"x"}`}, 1, -1, []string{"prepared", "selected"}},
		{"over-bytes", []string{`{"skills":[{"scope":"workspace","id":"a"}],"reason":"x"}`}, 1, -2, []string{"prepared", "budget-exhausted"}},
		{"atomic-batch", []string{`{"skills":[{"scope":"workspace","id":"a"},{"scope":"workspace","id":"b"}],"reason":"x"}`}, 1, -1, []string{"prepared", "budget-exhausted"}},
		{"cumulative", []string{`{"skills":[{"scope":"workspace","id":"a"}],"reason":"x"}`, `{"skills":[{"scope":"workspace","id":"b"}],"reason":"x"}`}, 2, -1, []string{"prepared", "selected", "budget-exhausted"}},
		{"failure-then-select", []string{`{"skills":[{"scope":"workspace","id":"unknown"}],"reason":"x"}`, `{"skills":[{"scope":"workspace","id":"a"}],"reason":"x"}`}, 2, -1, []string{"prepared", "failed", "selected"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			a := autoSkillFixture(t, input.Workspace, "a", autoSkillBody("a"))
			b := autoSkillFixture(t, input.Workspace, "b", autoSkillBody("b"))
			limit := 524288
			if test.bytes < 0 {
				limit = len(a.Content) + test.bytes + 1
			}
			input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(a), autoSkillRef(b)}, MaxCalls: test.calls, MaxBytes: limit}
			var turns atomic.Int32
			adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if turns.Add(1) == 1 && len(test.args) != 0 {
					var calls []provider.ToolCall
					for i, args := range test.args {
						calls = append(calls, selectionCall(fmt.Sprint(i), args))
					}
					return provider.Turn{ToolCalls: calls}, nil
				}
				return provider.Turn{Text: "done"}, nil
			}}
			engine := budgetEngine(t, adapter)
			allowFolderSkills(t, engine, input.Workspace)
			run, err := engine.Submit(t.Context(), input)
			if err != nil || completed(t, engine, run.ID).State != core.Completed {
				t.Fatal("fixture failed", err)
			}
			receipts, events := selectionEvents(t, engine, run.ID)
			var outcomes []string
			bytes, selected := 0, 0
			for i, receipt := range receipts {
				outcomes = append(outcomes, receipt.Outcome)
				if receipt.Outcome == "selected" {
					bytes += len(a.Content)
					selected++
				}
				if i > 0 && len(test.args) != 0 && receipt.Calls != i {
					t.Fatal("attempt counter excludes a malformed or failed call", receipts)
				}
				if receipt.Bytes != bytes || receipt.MaxCalls != test.calls || receipt.MaxBytes != limit {
					t.Fatal("receipt budgets incorrect", receipts)
				}
			}
			if !reflect.DeepEqual(outcomes, test.want) {
				t.Fatalf("outcomes %v, want %v", outcomes, test.want)
			}
			bodyCount := 0
			for _, event := range events {
				if event.Message != nil && event.Message.Role == provider.ToolRole {
					bodyCount += strings.Count(event.Message.Content, "BODY-SECRET-")
				}
			}
			if bodyCount != selected {
				t.Fatal("failed batch partially activated a document")
			}
		})
	}
}
