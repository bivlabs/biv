package client

import (
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestReproductionNeedsLaterIdenticalReviewedSuccessInTheSameVerdict(t *testing.T) {
	for _, scenario := range []string{"paired", "tool-reply pair", "failure alone", "unrelated command", "different cwd", "stale", "partial failure", "interrupted", "no command receipt", "no review"} {
		t.Run(scenario, func(t *testing.T) {
			events := []protocol.Event{}
			add := func(kind string, body map[string]any) {
				body["run_id"], body["sequence"], body["kind"] = "subject", len(events)+1, kind
				var event protocol.Event
				if err := json.Unmarshal(goalRaw(body), &event); err != nil {
					t.Fatal(err)
				}
				events = append(events, event)
			}
			failed := map[string]any{"tool_call_id": "red", "argv": []string{"go", "test", "./..."}, "cwd": "/work",
				"outcome": "exited", "exit_code": 1, "output_state": "complete", "dropped_bytes": 0}
			passed := map[string]any{"tool_call_id": "green", "argv": []string{"go", "test", "./..."}, "cwd": "/work",
				"outcome": "exited", "exit_code": 0, "output_state": "complete", "dropped_bytes": 0}
			switch scenario {
			case "unrelated command":
				passed["argv"] = []string{"true"}
			case "different cwd":
				passed["cwd"] = "/other"
			case "partial failure":
				failed["output_state"] = "truncated"
			case "interrupted":
				failed["outcome"] = "cancelled"
			}
			add("tool_started", map[string]any{"tool_call": map[string]any{"id": "red", "name": "run_command"}})
			if scenario == "no command receipt" {
				add("message", map[string]any{"message": map[string]any{"role": "assistant", "content": "It failed."}})
			} else {
				add("command_finished", map[string]any{"command": map[string]any{"receipt": failed}})
			}
			add("message", map[string]any{"message": map[string]any{"role": "tool", "tool_call_id": "red", "is_error": true}})
			add("tool_started", map[string]any{"tool_call": map[string]any{"id": "green", "name": "run_command"}})
			add("command_finished", map[string]any{"command": map[string]any{"receipt": passed}})
			add("message", map[string]any{"message": map[string]any{"role": "tool", "tool_call_id": "green"}})
			binding := "same_observed_state"
			if scenario == "stale" {
				binding = "different_state"
			}
			review := goalRaw(map[string]any{"review": map[string]any{"checks": []any{map[string]any{
				"reference": protocol.CheckRef{RunID: "subject", Sequence: 5}, "binding": binding, "receipt": passed}}}})
			if scenario == "no review" {
				review = nil
			}
			refs := []protocol.IntentEvidenceRef{{RunID: "subject", Sequence: 3}, {RunID: "subject", Sequence: 5}}
			if scenario == "tool-reply pair" {
				refs[1].Sequence = 6
			}
			if scenario == "failure alone" {
				refs = refs[:1]
			}
			got := reproducedCommand(events, review, 3, refs)
			if got != (scenario == "paired" || scenario == "tool-reply pair") {
				t.Fatalf("reproduction evidence admitted incorrectly: %s %v", scenario, got)
			}
		})
	}
}
