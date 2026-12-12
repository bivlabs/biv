package client

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestIntentComparisonRequiresExactOptionalReviewBinding(t *testing.T) {
	f := newGoalFixture(t, true)
	decision := f.reviewed()
	var request protocol.Request
	_ = json.Unmarshal(decision.Payload, &request)
	report := protocol.IntentComparison{Version: 1, Intent: f.goal.Intent.Reference(),
		Subject:         protocol.IntentEvidenceRef{RunID: request.SourceRunID, Sequence: request.SourceSequence},
		ReviewReference: request.ReviewReference,
		Criteria: []protocol.IntentVerdict{{ID: "c1", Verdict: "met", Reason: "The required check passed on the reviewed target.",
			Evidence: []protocol.IntentEvidenceRef{{RunID: request.SourceRunID, Sequence: 6}}}}}
	reply := func() string { return protocol.IntentComparisonFence + "\n" + string(goalRaw(report)) + "\n```" }
	id := f.submit(decision, reply(), false)
	result, err := f.client.IntentComparison(t.Context(), id)
	if err != nil || !result.AllMet || result.Comparison.ReviewReference == nil {
		t.Fatalf("valid review-bound comparison failed: %+v %v", result, err)
	}
	if !strings.Contains(request.Prompt, `"review_reference"`) || !strings.Contains(request.Prompt, `"review_created"`) {
		t.Fatal("comparison preparation omitted original review context")
	}
	original := report.ReviewReference
	for _, replacement := range []*protocol.ReviewReference{
		nil,
		{RunID: original.RunID, Sequence: original.Sequence, TargetSHA256: strings.Repeat("c", 64)},
		{RunID: original.RunID, Sequence: original.Sequence + 1, TargetSHA256: original.TargetSHA256},
	} {
		report.ReviewReference = replacement
		f.events[id][1]["message"].(map[string]any)["content"] = reply()
		if _, err := f.client.IntentComparison(t.Context(), id); err == nil {
			t.Fatal("comparison substituted its admitted review")
		}
	}
	report.ReviewReference = original
	f.events[id][1]["message"].(map[string]any)["content"] = reply()
	f.events[original.RunID][original.Sequence-1]["review"].(map[string]any)["target"].(map[string]any)["sha256"] = strings.Repeat("c", 64)
	if _, err := f.client.IntentComparison(t.Context(), id); err == nil {
		t.Fatal("comparison accepted a different original review target")
	}
}

func TestAComparisonCitesTheEngineCheckItsReviewCarried(t *testing.T) {
	f := newGoalFixture(t, true)
	buildID := f.submit(f.building(), "Implementation and required tests completed.", true)
	checkID := f.checked(f.expect("check"), 0, "ok  \tfixture\n")
	review := f.expect("review")
	var operation protocol.GoalReviewOperation
	_ = json.Unmarshal(review.Payload, &operation)
	receipt := f.events[checkID][2]["command"].(map[string]any)["receipt"]
	ref := f.append(buildID, "review_created", map[string]any{"review": map[string]any{
		"request_id": "review-operation", "baseline_sequence": 2,
		"target": map[string]any{"complete": true, "sha256": strings.Repeat("b", 64), "workspace": "/work", "scope": f.goal.Spec.Template.Evidence},
		"checks": []any{map[string]any{"reference": operation.Checks[0], "binding": "same_observed_state", "receipt": receipt}}}})
	f.result(review, "operation-review", ref)
	decision := f.expect("submit")
	var request protocol.Request
	_ = json.Unmarshal(decision.Payload, &request)
	check := protocol.IntentEvidenceRef{RunID: checkID, Sequence: 3}
	own := func(n uint64) protocol.IntentEvidenceRef {
		return protocol.IntentEvidenceRef{RunID: request.SourceRunID, Sequence: n}
	}
	unverified := func(id string, refs ...protocol.IntentEvidenceRef) protocol.IntentVerdict {
		return protocol.IntentVerdict{ID: id, Verdict: "not_verifiable", Reason: "Source-bound fixture assessment.", Evidence: refs}
	}
	report := protocol.IntentComparison{Version: 1, Intent: f.goal.Intent.Reference(), Subject: own(request.SourceSequence),
		ReviewReference: request.ReviewReference,
		Criteria: []protocol.IntentVerdict{{ID: "c1", Verdict: "met", Reason: "The engine's check of the reviewed target passed.",
			Evidence: []protocol.IntentEvidenceRef{check}}},
		Quality: []protocol.IntentVerdict{unverified("quality-checks", check, own(3)), unverified("quality-scope", own(6)), unverified("quality-coverage", own(6))}}
	reply := func() string { return protocol.IntentComparisonFence + "\n" + string(goalRaw(report)) + "\n```" }
	id := f.submit(decision, reply(), false)
	result, err := f.client.IntentComparison(t.Context(), id)
	if err != nil || len(result.Evidence) != 3 || result.Evidence[0].RunID != checkID || result.Evidence[0].Sequence != 3 {
		t.Fatalf("a comparison citing its review's engine check failed: %+v %v", result.Evidence, err)
	}
	for _, other := range []protocol.IntentEvidenceRef{{RunID: checkID, Sequence: 2}, {RunID: "run-other", Sequence: 3}} {
		report.Criteria[0].Evidence = []protocol.IntentEvidenceRef{other}
		f.events[id][1]["message"].(map[string]any)["content"] = reply()
		if _, err := f.client.IntentComparison(t.Context(), id); err == nil {
			t.Fatalf("a comparison cited %+v, which its review did not carry", other)
		}
	}
	report.Criteria[0].Evidence = []protocol.IntentEvidenceRef{check}
	f.events[id][1]["message"].(map[string]any)["content"] = reply()
	f.events[checkID][2]["command"].(map[string]any)["receipt"].(map[string]any)["exit_code"] = 1
	if _, err := f.client.IntentComparison(t.Context(), id); err == nil {
		t.Fatal("a met criterion rested on a carried check whose own record failed")
	}
	report.Criteria[0].Verdict = "not_verifiable"
	f.events[id][1]["message"].(map[string]any)["content"] = reply()
	if _, err := f.client.IntentComparison(t.Context(), id); err != nil {
		t.Fatalf("an unverifiable verdict citing the carried check failed: %v", err)
	}
	switch run := f.runs[checkID]["request"].(type) {
	case protocol.Request:
		goal := *run.Goal
		goal.CheckOf = "run-other"
		run.Goal = &goal
		f.runs[checkID]["request"] = run
	default:
		t.Fatalf("unexpected run fixture %T", run)
	}
	if _, err := f.client.IntentComparison(t.Context(), id); err == nil {
		t.Fatal("a comparison cited a run that is not an engine check of its subject")
	}
}
