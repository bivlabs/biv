package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func memoryProposalChange() GoalMemoryChange {
	return GoalMemoryChange{MemoryKey: MemoryKey{Scope: "workspace", Workspace: "/work", ID: "note"},
		Content: "Observed test outcome", Metadata: &MemoryMetadata{Kind: "observed", State: "active", Reason: "Retain exact observation",
			Sources: []MemorySource{{Workspace: "/work", RunID: "build", Sequence: 6, SHA256: strings.Repeat("a", 64)}}}}
}

func TestGoalMemoryProposalStrictBounds(t *testing.T) {
	change := memoryProposalChange()
	raw, _ := json.Marshal(GoalMemoryProposal{Version: 1, Changes: []GoalMemoryChange{change}})
	valid := string(raw)
	for _, text := range []string{valid, `{"version":1,"changes":[]}`, " \n" + valid + "\n"} {
		if _, err := ParseGoalMemoryProposal(text); err != nil {
			t.Fatalf("valid proposal rejected: %v", err)
		}
	}
	tests := map[string]string{
		"fence":            "```json\n" + valid + "\n```",
		"trailing":         valid + `{}`,
		"null":             "null",
		"array":            "[]",
		"missing changes":  `{"version":1}`,
		"null changes":     `{"version":1,"changes":null}`,
		"wrong version":    strings.Replace(valid, `"version":1`, `"version":2`, 1),
		"unknown":          strings.Replace(valid, `"version":1`, `"version":1,"origin":"operator"`, 1),
		"duplicate":        strings.Replace(valid, `"version":1`, `"version":1,"version":1`, 1),
		"nested duplicate": strings.Replace(valid, `"kind":"observed"`, `"kind":"observed","kind":"explicit"`, 1),
		"request identity": strings.Replace(valid, `"id":"note"`, `"id":"note","request_id":"model"`, 1),
		"model provenance": strings.Replace(valid, `"id":"note"`, `"id":"note","origin":{"kind":"operator"}`, 1),
		"no metadata":      strings.Replace(valid, `"metadata":`, `"unexpected_metadata":`, 1),
		"oversize JSON":    strings.Repeat(" ", 64<<10) + valid,
		"invalid UTF8":     valid + string([]byte{0xff}),
		"illegal profile":  strings.Replace(valid, `"kind":"observed"`, `"kind":"observed","profile":true`, 1),
		"user workspace":   strings.Replace(valid, `"scope":"workspace"`, `"scope":"user"`, 1),
	}
	for name, text := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseGoalMemoryProposal(text); err == nil {
				t.Fatal("invalid proposal accepted")
			}
		})
	}
	for _, tc := range []struct {
		name    string
		changes []GoalMemoryChange
	}{
		{"duplicate keys", []GoalMemoryChange{change, change}},
		{"nine changes", make([]GoalMemoryChange, 9)},
		{"aggregate content", []GoalMemoryChange{change, change}},
		{"nil metadata", []GoalMemoryChange{change}},
		{"retract with content", []GoalMemoryChange{change}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			switch tc.name {
			case "aggregate content":
				tc.changes[0].Content = strings.Repeat("x", 8<<10)
				tc.changes[1].ID, tc.changes[1].Content = "another", strings.Repeat("y", (8<<10)+1)
			case "nil metadata":
				tc.changes[0].Metadata = nil
			case "retract with content":
				tc.changes[0].Retract = true
			}
			raw, _ := json.Marshal(GoalMemoryProposal{Version: 1, Changes: tc.changes})
			if _, err := ParseGoalMemoryProposal(string(raw)); err == nil {
				t.Fatal("invalid changes accepted")
			}
		})
	}
}

func TestGoalMemoryProposalCorrectionRetractionAndClassification(t *testing.T) {
	for _, kind := range []string{"explicit", "observed", "inferred"} {
		change := memoryProposalChange()
		change.ExpectedRevision, change.Retract, change.Content = 7, true, ""
		change.Metadata.Kind, change.Metadata.State = kind, "unresolved"
		raw, _ := json.Marshal(GoalMemoryProposal{Version: 1, Changes: []GoalMemoryChange{change}})
		proposal, err := ParseGoalMemoryProposal(string(raw))
		if err != nil || proposal.Changes[0].ExpectedRevision != 7 || proposal.Changes[0].Metadata.Kind != kind ||
			proposal.Changes[0].Metadata.State != "unresolved" || !proposal.Changes[0].Retract {
			t.Fatalf("correction/retraction classification changed: %+v %v", proposal, err)
		}
	}
}
