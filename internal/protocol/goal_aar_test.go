package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestGoalAARLine(t *testing.T) {
	review := &GoalAAR{Intended: "i", Happened: "h", Why: "w", SustainImprove: "s"}
	counts := func(sustain, improve int) *MemoryDecisionCounts {
		return &MemoryDecisionCounts{Self: &MemorySelfCounts{Sustain: sustain, Improve: improve}}
	}
	for _, c := range []struct {
		report *GoalMemoryReport
		want   string
	}{
		{nil, ""},
		{&GoalMemoryReport{AAR: review}, ""},
		{&GoalMemoryReport{AAR: review, Counts: &MemoryDecisionCounts{}}, ""},
		{&GoalMemoryReport{AAR: review, Counts: counts(0, 0)}, ""},
		{&GoalMemoryReport{Counts: counts(1, 2)}, ""},
		{&GoalMemoryReport{AAR: review, Counts: counts(1, 2)}, "AAR · sustain 1 · improve 2"},
		{&GoalMemoryReport{AAR: review, Counts: counts(0, 1)}, "AAR · improve 1"},
		{&GoalMemoryReport{AAR: review, Counts: counts(3, 0)}, "AAR · sustain 3"},
	} {
		if got := GoalAARLine(c.report); got != c.want {
			t.Errorf("%+v: %q, want %q", c.report, got, c.want)
		}
	}
}

func TestGoalAAROnTheWire(t *testing.T) {
	var report GoalMemoryReport
	if err := json.Unmarshal([]byte(`{"state":"applied","aar":{"intended":"i","happened":"h","why":"w","sustain_improve":"s"},`+
		`"counts":{"presumed":0,"identity":0,"self":{"sustain":1,"improve":2}}}`), &report); err != nil ||
		report.AAR == nil || report.AAR.SustainImprove != "s" || report.Counts == nil || report.Counts.Self == nil || report.Counts.Self.Improve != 2 {
		t.Fatalf("the review was not read: %+v %v", report, err)
	}
	with, _ := json.Marshal(GoalReflectOperation{AAR: true})
	without, _ := json.Marshal(GoalReflectOperation{})
	if !strings.Contains(string(with), `"aar":true`) || strings.Contains(string(without), "aar") {
		t.Fatalf("reflect operations on the wire: %s %s", with, without)
	}
	var decision MemoryDecision
	if err := json.Unmarshal([]byte(`{"run_id":"X1","items":[{"index":0,"status":"held"}],"counts":{"self":{"sustain":0,"improve":1}}}`), &decision); err != nil ||
		decision.Counts.Self == nil || decision.Counts.Self.Improve != 1 {
		t.Fatalf("a decision's self counts were not read: %v", err)
	}
	for _, bad := range []string{`{"run_id":"X1","items":[{"index":0,"status":"held"}],"counts":{"self":{"sustain":1,"improve":1}}}`,
		`{"run_id":"X1","items":[],"counts":{"self":{"sustain":-1,"improve":0}}}`,
		`{"run_id":"X1","items":[],"counts":{"self":{"sustain":0,"improve":-1}}}`} {
		if err := json.Unmarshal([]byte(bad), &decision); !errors.Is(err, ErrProtocol) {
			t.Errorf("decision %s was accepted: %v", bad, err)
		}
	}
}

func TestGoalAARInstructions(t *testing.T) {
	text := GoalAARInstructions("workspace")
	if !strings.Contains(text, memoryExtractionInstructionsBody) {
		t.Fatal("the review does not use the typed change format")
	}
	for _, want := range []string{`"aar"`, `"intended"`, `"happened"`, `"why"`, `"sustain_improve"`, `"subject":"self"`, `"side":"sustain"`} {
		if !strings.Contains(text, want) {
			t.Errorf("the review instructions lack %s", want)
		}
	}
}

func TestAMemorySourceNamesOnlyKnownEvidence(t *testing.T) {
	source := MemorySource{Workspace: "/work", RunID: "run-other", Sequence: 1857, SHA256: strings.Repeat("c", 64),
		Quote: "the final line", Start: 4, End: 18, Speaker: "agent", Evidence: "verdict"}
	if err := source.Validate(); err != nil {
		t.Fatalf("a verdict source is refused: %v", err)
	}
	source.Evidence = "rumor"
	if source.Validate() == nil {
		t.Fatal("a source with unknown evidence is accepted")
	}
}
