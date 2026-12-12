package client

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestAnAcceptOrFinishTheAuditRefusedGoesToRepairWithItsFindings(t *testing.T) {
	findings := []protocol.AuditFinding{{Kind: "placeholder", File: "notes.txt", Line: 2, Text: "TODO: finish this.",
		Reason: "adds a TODO, FIXME or XXX marker", RunID: "run-1"}}
	for _, tc := range []struct {
		kind  string
		start func(*testing.T) (*goalFixture, protocol.GoalDecision)
	}{
		{"accept", func(t *testing.T) (*goalFixture, protocol.GoalDecision) {
			f := newGoalFixture(t, true)
			return f, f.compared()
		}},
		{"finish", func(t *testing.T) (*goalFixture, protocol.GoalDecision) {
			f := acceptedMemoryFixture(t)
			f.goal.Grants.MemoryWrite = false
			return f, f.expect("finish")
		}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			refused := func(audit []protocol.AuditFinding) *goalFixture {
				f, pending := tc.start(t)
				f.goal.Checkpoint = pending.Checkpoint
				f.goal.Sequence += 3
				f.goal.LastResult = &protocol.GoalOperationResult{OperationID: "operation-" + tc.kind, Kind: tc.kind, Outcome: "failed",
					Error: "run conflict: completion audit found 1 problem(s); fix the code or the claim in a new run: notes.txt:2 (placeholder): adds a TODO, FIXME or XXX marker",
					Audit: audit}
				return f
			}
			repair := refused(findings).expect("submit")
			var request protocol.Request
			if !repair.Repair || json.Unmarshal(repair.Payload, &request) != nil || request.Mode != "plan" {
				t.Fatalf("the refusal was not a bounded repair: %s", repair.Payload)
			}
			if got, more, ok := protocol.AuditRefusalIn(request.Prompt); !ok || more != 0 || !reflect.DeepEqual(got, findings) {
				t.Fatalf("the repair does not carry the findings: %q", request.Prompt)
			}
			spent := refused(findings)
			spent.goal.Usage.Repairs = spent.goal.Limits.Repairs
			if hold := spent.expect("hold"); !strings.Contains(string(hold.Payload), "repair budget exhausted") {
				t.Fatalf("a spent repair budget did not end the relay: %s", hold.Payload)
			}
			if hold := refused(nil).expect("hold"); !strings.Contains(string(hold.Payload), "operator direction required") {
				t.Fatalf("a failure without findings did not hold: %s", hold.Payload)
			}
		})
	}
}
