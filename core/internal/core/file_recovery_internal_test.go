package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

func TestFixedEvidenceFileRefusesIncompleteOrUnrelatedSources(t *testing.T) {
	for _, scenario := range []string{"legacy", "empty", "missing-target", "goal-failed-writer", "wrong-goal", "wrong-intent",
		"wrong-hash", "wrong-size", "hash-only", "hash-only-empty", "incomplete", "redacted", "quarantined", "workspace"} {
		t.Run(scenario, func(t *testing.T) {
			e := quarantineEngine(t)
			source := quarantineRun(t, e, "original", t.TempDir())
			original := []byte("original repeated text\n")
			if scenario == "empty" || scenario == "hash-only-empty" {
				original = []byte{}
			}
			path := filepath.Join(source.Request.Workspace, "notes.md")
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			scope := evidence.Scope{Paths: []string{"notes.md"}}
			source.Request.Evidence = &scope
			observed, err := evidence.Capture(t.Context(), source.Request.Workspace, scope, true)
			if err != nil || !observed.Complete {
				t.Fatalf("source capture: %+v %v", observed, err)
			}
			switch scenario {
			case "wrong-hash":
				observed.Entries[0].SHA256 = strings.Repeat("0", 64)
			case "wrong-size":
				observed.Entries[0].Size++
			case "hash-only", "hash-only-empty":
				observed.Entries[0].Content, observed.Entries[0].ContentState = nil, "hash_only"
			case "incomplete":
				observed.Complete = false
			}
			reader := source
			if scenario == "goal-failed-writer" || scenario == "wrong-goal" || scenario == "wrong-intent" {
				pin := intents.Reference{ID: "intent", Revision: 1, SHA256: strings.Repeat("a", 64)}
				source.Request.Intent, source.Request.Goal = &pin, &GoalReference{ID: "goal"}
				source.State = Failed
				e.goals["goal"] = &goalJournal{goal: Goal{ID: "goal"}, events: []GoalEvent{
					{Kind: "reserved", Spend: &GoalSpend{Resource: "run", RunID: source.ID}},
				}}
				reader = quarantineRun(t, e, "fresh-lead", source.Request.Workspace)
				reader.Request.Mode, reader.Request.Intent, reader.Request.Goal = "plan", &pin, &GoalReference{ID: "goal"}
				if scenario == "wrong-goal" {
					reader.Request.Goal = &GoalReference{ID: "other"}
					e.goals["other"] = &goalJournal{goal: Goal{ID: "other"}, events: e.goals["goal"].events}
				}
				if scenario == "wrong-intent" {
					other := pin
					other.Revision++
					reader.Request.Intent = &other
				}
			}
			j := e.runs[source.ID].journal
			if err := j.append(Event{Kind: "state", Run: &source}); err != nil {
				t.Fatal(err)
			}
			if err := j.append(Event{Kind: "workspace_baseline", Workspace: &observed}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("live replacement\x00"), 0600); err != nil {
				t.Fatal(err)
			}
			if scenario == "missing-target" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			switch scenario {
			case "redacted":
				if err := j.append(Event{Kind: "redacted", Redaction: &EventRedaction{}}); err != nil {
					t.Fatal(err)
				}
			case "quarantined":
				e.noteProblem(recordlog.Problem{Kind: "run", ID: string(source.ID), Attributed: true, Workspace: source.Request.Workspace})
			case "workspace":
				reader.Request.Workspace = t.TempDir()
			}
			runtime := runTools{e, reader}
			result, err := runtime.readEvidenceFile(t.Context(), commandCall(t, "read_evidence_file", map[string]any{"path": "notes.md"}))
			allowed := scenario == "legacy" || scenario == "empty" || scenario == "missing-target" || scenario == "goal-failed-writer"
			if !allowed {
				if err == nil {
					t.Fatalf("reader crossed source boundary: %s", result)
				}
				return
			}
			var page struct {
				Data []byte `json:"data_base64"`
				EOF  bool   `json:"eof"`
				Ref  struct {
					RunID RunID `json:"run_id"`
				} `json:"source_ref"`
				Current struct {
					Exists bool `json:"exists"`
				} `json:"current_target"`
			}
			if err != nil || json.Unmarshal([]byte(result), &page) != nil || !page.EOF || !bytes.Equal(page.Data, original) ||
				page.Ref.RunID != source.ID || page.Current.Exists != (scenario != "missing-target") ||
				strings.Contains(result, `"data_base64":null`) {
				t.Fatalf("fixed original was replaced by live/reader data: %s %v", result, err)
			}
			if _, err := runtime.readEvidenceFile(t.Context(), commandCall(t, "read_evidence_file",
				map[string]any{"path": "notes.md", "run_id": "someone-else"})); err == nil {
				t.Fatal("reader accepted an arbitrary source selector")
			}
		})
	}
}

func TestStructuredToolErrorsPreserveExactJSONAndLegacyText(t *testing.T) {
	original := `{"sequence":9007199254740993,"output_ref":{"sequence":9007199254740993},"data":[false,null,1.234567890123456789]}`
	message, err := toolResultMessage("call", original, errors.New("failure with \"quotes\"\n"))
	var result map[string]json.RawMessage
	if err != nil || !message.IsError || json.Unmarshal([]byte(message.Content), &result) != nil ||
		string(result["sequence"]) != "9007199254740993" ||
		string(result["output_ref"]) != `{"sequence":9007199254740993}` ||
		string(result["data"]) != "[false,null,1.234567890123456789]" {
		t.Fatalf("structured error changed native values: %s %v", message.Content, err)
	}
	var detail string
	if json.Unmarshal(result["tool_error"], &detail) != nil || detail != "failure with \"quotes\"\n" {
		t.Fatal("structured failure reason changed")
	}
	for _, text := range []string{"", "plain output", "{partial"} {
		got, err := toolResultMessage("call", text, errors.New("failed"))
		if err != nil || got.Content != text+"\nTool error: failed" || !got.IsError {
			t.Fatalf("legacy text error changed: %+v %v", got, err)
		}
	}
	got, err := toolResultMessage("call", original, nil)
	if err != nil || got.Content != original || got.IsError {
		t.Fatal("successful tool result was reformatted")
	}
}
