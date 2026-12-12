package client

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestComparisonRecognizesCompleteReviewAndCommandObservations(t *testing.T) {
	for _, scenario := range []string{"complete", "failed command", "partial command", "partial review", "report with proof", "report alone"} {
		t.Run(scenario, func(t *testing.T) {
			f := newGoalFixture(t, true)
			f.runs["intake-sources"] = assessmentRun("intake-sources", protocol.Completed, 0, map[string]any{"workspace": "/work"})
			f.append("intake-sources", "tool_started", map[string]any{"tool_call": map[string]any{"id": "original", "name": "conversation_read"}})
			f.append("intake-sources", "message", map[string]any{"message": map[string]any{"role": "tool", "tool_call_id": "original",
				"content": `{"records":[{"sequence":2,"event":{"message":{"role":"user","content":"Original decision"}}}]}`}})
			f.goal.Checkpoint = goalRaw(protocol.GoalCheckpoint{Version: 1, Stage: "start", Intent: f.goal.Intent.Reference(),
				Intake: &protocol.IntentEvidenceRef{RunID: "intake-sources", Sequence: 2}})
			decision := f.reviewed()
			var request protocol.Request
			if err := json.Unmarshal(decision.Payload, &request); err != nil {
				t.Fatal(err)
			}
			var bundle struct {
				FinalReport  protocol.Event `json:"final_report"`
				PriorSources struct {
					Sources []json.RawMessage `json:"sources"`
				} `json:"prior_sources"`
			}
			_, data, _ := strings.Cut(request.Prompt, "\n")
			if json.Unmarshal([]byte(data), &bundle) != nil || bundle.FinalReport.Sequence != 7 ||
				len(bundle.PriorSources.Sources) != 1 {
				t.Fatal("comparison lost the actual final report or previously retrieved original source")
			}
			ref := request.ReviewReference
			review := f.events[ref.RunID][ref.Sequence-1]["review"].(map[string]any)
			review["diff"] = map[string]any{"incomplete": scenario == "partial review", "truncated": false}
			receipt := f.events[ref.RunID][4]["command"].(map[string]any)["receipt"].(map[string]any)
			if scenario == "failed command" {
				receipt["exit_code"] = 1
			}
			if scenario == "partial command" {
				receipt["output_state"] = "truncated"
			}
			report := protocol.IntentComparison{Version: 1, Intent: f.goal.Intent.Reference(), ReviewReference: ref,
				Subject: protocol.IntentEvidenceRef{RunID: ref.RunID, Sequence: ref.Sequence},
				Criteria: []protocol.IntentVerdict{{ID: "c1", Verdict: "met", Reason: "The reviewed change and complete command support the result.",
					Evidence: []protocol.IntentEvidenceRef{{RunID: ref.RunID, Sequence: 5}, {RunID: ref.RunID, Sequence: ref.Sequence}}}}}
			if scenario == "report with proof" {
				report.Criteria[0].Evidence = []protocol.IntentEvidenceRef{{RunID: ref.RunID, Sequence: 5}, {RunID: ref.RunID, Sequence: 7}}
			}
			if scenario == "report alone" {
				report.Criteria[0].Evidence = []protocol.IntentEvidenceRef{{RunID: ref.RunID, Sequence: 7}}
			}
			id := f.submit(decision, protocol.IntentComparisonFence+"\n"+string(goalRaw(report))+"\n```", false)
			result, err := f.client.IntentComparison(t.Context(), id)
			if (err == nil && result.AllMet) != (scenario == "complete" || scenario == "report with proof") {
				t.Fatalf("receipt observation boundary changed: %+v %v", result, err)
			}
		})
	}
}
