package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestIntentComparisonBlockRejectsInventedGrantsAndAmbiguousOutput(t *testing.T) {
	value := IntentComparison{Version: 1, Intent: IntentReference{ID: "intent", Revision: 1, SHA256: strings.Repeat("a", 64)},
		Subject: IntentEvidenceRef{RunID: "subject", Sequence: 5},
		Criteria: []IntentVerdict{{ID: "criterion", Verdict: "met", Reason: "Observed behavior",
			Evidence: []IntentEvidenceRef{{RunID: "subject", Sequence: 3}}}}}
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	block := IntentComparisonFence + "\n" + string(data) + "\n```"
	if _, err := ParseIntentComparison(block); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		block + "\n" + block,
		strings.TrimSuffix(block, "```"),
		strings.Replace(block, `"version":1`, `"version":1,"approved":true`, 1),
		strings.Replace(block, `"verdict":"met"`, `"verdict":"passed"`, 1),
		strings.Replace(block, `"evidence":[{"run_id":"subject","sequence":3}]`, `"evidence":[]`, 1),
		strings.Replace(block, `"evidence":[{"run_id":"subject","sequence":3}]`, `"evidence":[{"run_id":"other","sequence":3}]`, 1),
		strings.Replace(block, `"evidence":[{"run_id":"subject","sequence":3}]`, `"evidence":[{"run_id":"subject","sequence":6}]`, 1),
	} {
		if _, err := ParseIntentComparison(invalid); err == nil {
			t.Fatalf("invalid comparison accepted: %s", invalid)
		}
	}
}

func TestClosingComparisonIsNotPresentedAsAnotherPlan(t *testing.T) {
	for _, marked := range []bool{false, true} {
		instructions := ApplicationInstructions("plan")
		if marked {
			instructions = IntentComparisonInstructions()
		}
		raw, err := json.Marshal(map[string]any{"id": "closing", "session_id": "closing", "state": "running", "sequence": 1,
			"request": Request{Mode: "plan", SourceRunID: "subject", SourceSequence: 4, Instructions: instructions}})
		if err != nil {
			t.Fatal(err)
		}
		var run Run
		if err := json.Unmarshal(raw, &run); err != nil {
			t.Fatal(err)
		}
		if IsIntentComparisonRun(run) != marked {
			t.Fatalf("plan/comparison classification changed: marked=%t", marked)
		}
	}
}

func TestTheRecordedComparisonCitingItsReviewsChecksParses(t *testing.T) {
	const s = "39b8b80a8c610f96ccf2e345df53b8f1eb4028665b39266973598ee23518e4c0"
	const k = "844d9528e3c69b83290883a74f87b6d450511f9dcc7f271ef2a6c7f63eeffff2"
	ref := func(run string, n int) string { return fmt.Sprintf(`{"run_id":%q,"sequence":%d}`, run, n) }
	verdict := func(id, v string, refs ...string) string {
		return fmt.Sprintf(`{"id":%q,"verdict":%q,"reason":"Recorded relay verdict.","evidence":[%s]}`, id, v, strings.Join(refs, ","))
	}
	block := func(c4 ...string) string {
		return IntentComparisonFence + "\n" + `{"version":1,"intent":{"id":"i-gklsfaeopifx","revision":2,"sha256":"3cc7c987d85efb9104e0e42cf908ee1858cfc93dc1fc1a75ef49eccc3e5b1c8a"},` +
			`"subject":` + ref(s, 318) + `,"review_reference":{"run_id":"` + s + `","sequence":318,"target_sha256":"ed37545b798cc7b945e903bdfd95260495719871a3c665ab9a8e42d6ae925e84"},` +
			`"criteria":[` + strings.Join([]string{verdict("c1", "met", ref(s, 116), ref(s, 131), ref(s, 318)),
			verdict("c2", "not_verifiable", ref(s, 116), ref(s, 118), ref(s, 314), ref(k, 7)), verdict("c3", "met", ref(s, 318)),
			verdict("c4", "met", c4...)}, ",") + `],"quality":[` + strings.Join([]string{verdict("quality-checks", "not_met", ref(s, 49), ref(s, 318)),
			verdict("quality-scope", "met", ref(s, 318)), verdict("quality-coverage", "not_verifiable", ref(s, 131), ref(s, 318))}, ",") + `]}` + "\n```"
	}
	recorded := block(ref(s, 318), ref(k, 12))
	carried := []IntentEvidenceRef{{RunID: k, Sequence: 7}, {RunID: k, Sequence: 12}}
	if _, err := ParseIntentComparison(recorded); err == nil {
		t.Fatal("without its carried checks the recorded comparison parsed")
	}
	got, err := ParseIntentComparison(recorded, carried...)
	if err != nil || got.Criteria[1].Evidence[3] != carried[0] || got.Criteria[3].Evidence[1] != carried[1] {
		t.Fatalf("the recorded comparison with its carried checks: %+v %v", got.Criteria, err)
	}
	if _, err := ParseIntentComparison(recorded, carried[0]); err == nil {
		t.Fatal("a comparison cited a check its review did not carry")
	}
	if _, err := ParseIntentComparison(block(ref(s, 318), ref(k, 12), ref(k, 12)), carried...); err == nil {
		t.Fatal("a comparison cited one carried check twice")
	}
}
