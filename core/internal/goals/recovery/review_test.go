package recovery

import (
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/runstate"
)

func TestValidateFacts(t *testing.T) {
	runs := []RunCut{{RunID: "r", Through: 3}}
	file := Fact{Kind: "file_applied_and_matches", Path: "a", RunID: "r", StartedSequence: 1, FinishedSequence: 2}
	exit := 0
	for _, tc := range []struct {
		name  string
		fact  Fact
		files []FileFact
		valid bool
	}{
		{"bound file", file, []FileFact{{Fact: file}}, true}, {"unbound file", file, nil, false}, {"command at cut", Fact{Kind: "command_finished", RunID: "r", Sequence: 3, ExitCode: &exit}, nil, true}, {"command past cut", Fact{Kind: "command_finished", RunID: "r", Sequence: 4, ExitCode: &exit}, nil, false}, {"unknown kind", Fact{Kind: "other", RunID: "r"}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateFacts(Review{Confirmed: []Fact{tc.fact}}, runs, tc.files)
			if (err == nil) != tc.valid || err != nil && !errors.Is(err, runstate.ErrInvalid) {
				t.Fatal(err)
			}
		})
	}
}
func TestAddLimitReservesOperationalSlots(t *testing.T) {
	var review Review
	for i := 1; i <= MaxFacts; i++ {
		limit := Limit{Kind: "unavailable_lineage", RunID: "r", Sequence: uint64(i)}
		review.AddLimit(limit)
		review.AddLimit(limit)
	}
	if len(review.Unconfirmed) != MaxFacts-3 || review.Unconfirmed[MaxFacts-4] != (Limit{Kind: "incomplete_journal"}) {
		t.Fatal(review.Unconfirmed)
	}
}
