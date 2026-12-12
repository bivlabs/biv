package client

import (
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestQualityReviewCannotBeReplacedByPassingCriteria(t *testing.T) {
	for _, verdict := range []string{"met", "not_met", "not_verifiable"} {
		t.Run(verdict, func(t *testing.T) {
			f := newAssessmentFixture(t, 1)
			for _, id := range []string{"quality-checks", "quality-scope", "quality-coverage"} {
				f.comparison.Quality = append(f.comparison.Quality, protocol.IntentVerdict{
					ID: id, Verdict: "met", Reason: "Source-bound quality assessment.",
					Evidence: []protocol.IntentEvidenceRef{{RunID: "subject", Sequence: 3}},
				})
			}
			f.comparison.Quality[2].Verdict = verdict
			result, err := assessmentClient(t, f).IntentComparison(t.Context(), "assessment")
			if err != nil || result.AllMet != (verdict == "met") || len(result.Evidence) != 1 {
				t.Fatalf("quality verdict lost or overwritten by passing criteria: %+v %v", result, err)
			}
		})
	}
}

func TestQualityReviewRejectsIncompleteOrInventedProof(t *testing.T) {
	for _, scenario := range []string{"missing dimension", "unknown dimension", "duplicate dimension", "assistant proof", "outside prefix"} {
		t.Run(scenario, func(t *testing.T) {
			f := newAssessmentFixture(t, 1)
			for _, id := range []string{"quality-checks", "quality-scope", "quality-coverage"} {
				f.comparison.Quality = append(f.comparison.Quality, protocol.IntentVerdict{
					ID: id, Verdict: "met", Reason: "Source-bound quality assessment.",
					Evidence: []protocol.IntentEvidenceRef{{RunID: "subject", Sequence: 3}},
				})
			}
			switch scenario {
			case "missing dimension":
				f.comparison.Quality = f.comparison.Quality[:2]
			case "unknown dimension":
				f.comparison.Quality[0].ID = "invented"
			case "duplicate dimension":
				f.comparison.Quality[0].ID = f.comparison.Quality[1].ID
			case "assistant proof":
				f.comparison.Quality[0].Evidence[0].Sequence = 4
			case "outside prefix":
				f.comparison.Quality[0].Evidence[0].RunID = "other"
			}
			if _, err := assessmentClient(t, f).IntentComparison(t.Context(), "assessment"); err == nil {
				t.Fatal("invalid quality review became a valid result")
			}
		})
	}
}
