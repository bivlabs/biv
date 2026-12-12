package client

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestPartialResearchCannotBecomeMetViaItsToolReply(t *testing.T) {
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("partial")))
	lines := []string{
		`{"sequence":1,"run_id":"subject","kind":"tool_started","tool_call":{"id":"read","name":"read_source"}}`,
		`{"sequence":2,"run_id":"subject","kind":"source_read","source_read":{"tool_call_id":"read","result":{"requested_url":"https://example.com","final_url":"https://example.com","fetched_at":"2026-11-08T00:00:00Z","status_code":200,"text":"partial","sha256":"` + sum + `","complete":false,"truncated":true}}}`,
		`{"sequence":3,"run_id":"subject","kind":"message","message":{"role":"tool","tool_call_id":"read","content":"retained prefix","is_error":false}}`,
		`{"sequence":4,"run_id":"subject","kind":"tool_started","tool_call":{"id":"read","name":"read_source"}}`,
		`{"sequence":5,"run_id":"subject","kind":"message","message":{"role":"tool","tool_call_id":"read","content":"missing receipt","is_error":false}}`,
		`{"sequence":6,"run_id":"subject","kind":"tool_started","tool_call":{"id":"read","name":"run_command"}}`,
		`{"sequence":7,"run_id":"subject","kind":"message","message":{"role":"tool","tool_call_id":"read","content":"PASS","is_error":false}}`,
	}
	events := []protocol.Event{}
	for _, line := range lines {
		var event protocol.Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	index := intentEvidenceIndex(events)
	if index[2] || index[3] || index[5] || !index[7] {
		t.Fatalf("partial/missing source or repeated tool IDs changed evidence: %+v", index)
	}
}
