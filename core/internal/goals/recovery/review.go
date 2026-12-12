package recovery

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/runstate"
)

const MaxFacts = 256

type Target struct {
	Workspace  string         `json:"workspace"`
	Scope      evidence.Scope `json:"scope"`
	Complete   bool           `json:"complete"`
	SHA256     string         `json:"sha256"`
	PlanSHA256 string         `json:"plan_sha256,omitempty"`
}

type Fact struct {
	Kind             string         `json:"kind"`
	Path             string         `json:"path,omitempty"`
	RunID            runstate.RunID `json:"run_id"`
	StartedSequence  uint64         `json:"started_sequence,omitempty"`
	FinishedSequence uint64         `json:"finished_sequence,omitempty"`
	Sequence         uint64         `json:"sequence,omitempty"`
	ExitCode         *int           `json:"exit_code,omitempty"`
}

type Limit struct {
	Kind     string         `json:"kind"`
	Path     string         `json:"path,omitempty"`
	RunID    runstate.RunID `json:"run_id,omitempty"`
	Sequence uint64         `json:"sequence,omitempty"`
}

type Review struct {
	Version         int            `json:"version"`
	ReviewID        string         `json:"review_id"`
	GoalID          string         `json:"goal_id"`
	Sequence        uint64         `json:"sequence"`
	ControlRevision uint64         `json:"control_revision"`
	UncertainRun    runstate.RunID `json:"uncertain_run"`
	OperationID     string         `json:"operation_id"`
	Target          *Target        `json:"target,omitempty"`
	Confirmed       []Fact         `json:"confirmed"`
	Unconfirmed     []Limit        `json:"unconfirmed"`
	AllowedActions  []string       `json:"allowed_actions"`
}

func (review *Review) AddLimit(limit Limit) {
	if len(review.Unconfirmed) >= MaxFacts-4 {
		if len(review.Unconfirmed) == MaxFacts-4 {
			review.Unconfirmed = append(review.Unconfirmed, Limit{Kind: "incomplete_journal"})
		}
		return
	}
	if !slices.Contains(review.Unconfirmed, limit) {
		review.Unconfirmed = append(review.Unconfirmed, limit)
	}
}

type RunCut struct {
	RunID    runstate.RunID `json:"run_id"`
	Through  uint64         `json:"through"`
	SHA256   string         `json:"sha256,omitempty"`
	Complete bool           `json:"complete"`
}

type FileFact struct {
	Fact  Fact            `json:"fact"`
	After *evidence.Entry `json:"after"`
}

func TargetOf(observation *evidence.Observation) *Target {
	if observation == nil {
		return nil
	}
	return &Target{Workspace: observation.Workspace, Scope: observation.Scope,
		Complete: observation.Complete, SHA256: observation.SHA256, PlanSHA256: observation.PlanSHA256}
}

func SameFile(expected *evidence.Entry, actual evidence.Entry) bool {
	if expected == nil {
		return actual.Kind == "missing"
	}
	return expected.Kind == "file" && actual.Kind == "file" && expected.Path == actual.Path &&
		expected.Mode == actual.Mode && expected.Size == actual.Size &&
		runstate.ValidSHA256(expected.SHA256) && expected.SHA256 == actual.SHA256
}

func SameEntries(a, b *evidence.Entry) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return SameFile(a, *b)
}

func ValidateFacts(review Review, runs []RunCut, files []FileFact) error {
	fail := func() error { return fmt.Errorf("%w: recovery facts exceed their bound sources", runstate.ErrInvalid) }
	sources := map[runstate.RunID]uint64{}
	for _, run := range runs {
		sources[run.RunID] = run.Through
	}
	for _, fact := range review.Confirmed {
		through := sources[fact.RunID]
		if through == 0 {
			return fail()
		}
		switch fact.Kind {
		case "file_applied_and_matches", "file_not_applied_and_unchanged":
			if fact.Path == "" || fact.StartedSequence == 0 || fact.FinishedSequence <= fact.StartedSequence ||
				fact.FinishedSequence > through || fact.Sequence != 0 || fact.ExitCode != nil ||
				!slices.ContainsFunc(files, func(file FileFact) bool {
					return reflect.DeepEqual(file.Fact, fact)
				}) {
				return fail()
			}
		case "command_finished":
			if fact.Sequence == 0 || fact.Sequence > through || fact.Path != "" ||
				fact.StartedSequence != 0 || fact.FinishedSequence != 0 || fact.ExitCode == nil {
				return fail()
			}
		default:
			return fail()
		}
	}
	for _, limit := range review.Unconfirmed {
		if limit.RunID == "" {
			if limit.Sequence != 0 || limit.Path != "" {
				return fail()
			}
		} else if through := sources[limit.RunID]; through == 0 || limit.Sequence > through {
			return fail()
		}
	}
	return nil
}
