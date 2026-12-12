package memory_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestMemoryProposalRejectsAmbiguousAndUnboundedChanges(t *testing.T) {
	change := memory.ProposedChange{Key: memory.Key{Scope: "workspace", Workspace: "/work", ID: "note"}, Content: "A retained inference",
		Metadata: &memory.Metadata{Kind: "inferred", State: "active", Reason: "Original observation",
			Sources: []memory.Source{{Workspace: "/work", IntentID: "intent", Revision: 1, SHA256: strings.Repeat("a", 64)}}}}
	valid, err := json.Marshal(memory.Proposal{Version: 1, Changes: []memory.ProposedChange{change}})
	if err != nil {
		t.Fatal(err)
	}
	if parsed, err := memory.ParseProposal(valid); err != nil || len(parsed.Changes) != 1 {
		t.Fatalf("valid proposal refused: %+v %v", parsed, err)
	}
	cases := [][]byte{
		[]byte(`{"version":1,"version":1,"changes":[]}`),
		[]byte(`{"version":1,"changes":[],"origin":{"kind":"operator"}}`),
		[]byte(`{"version":1,"changes":null}`),
		append(append([]byte(nil), valid...), []byte(` {}`)...),
		[]byte(strings.Repeat(" ", memory.MaxProposalBytes+1)),
	}
	duplicate, err := json.Marshal(memory.Proposal{Version: 1, Changes: []memory.ProposedChange{change, change}})
	if err != nil {
		t.Fatal(err)
	}
	cases = append(cases, duplicate)
	missing := change
	missing.Metadata = nil
	without, err := json.Marshal(memory.Proposal{Version: 1, Changes: []memory.ProposedChange{missing}})
	if err != nil {
		t.Fatal(err)
	}
	cases = append(cases, without)
	nine := make([]memory.ProposedChange, 9)
	for i := range nine {
		nine[i] = change
		nine[i].ID = string(rune('a' + i))
	}
	over, err := json.Marshal(memory.Proposal{Version: 1, Changes: nine})
	if err != nil {
		t.Fatal(err)
	}
	cases = append(cases, over)
	for _, data := range cases {
		if _, err := memory.ParseProposal(data); err == nil {
			t.Fatalf("ambiguous or unbounded proposal accepted: %.200s", data)
		}
	}
	if empty, err := memory.ParseProposal([]byte(`{"version":1,"changes":[]}`)); err != nil || len(empty.Changes) != 0 {
		t.Fatalf("empty reflection result is not a successful no-change outcome: %+v %v", empty, err)
	}
}
