package protocol

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

type RecoveryReviewID string

func (id *RecoveryReviewID) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil || ValidateID(value) != nil {
		return fmt.Errorf("recovery_review_id must be a nonempty ID")
	}
	*id = RecoveryReviewID(value)
	return nil
}

type GoalRecoveryRequest struct {
	RequestID       string `json:"request_id"`
	ExpectedControl uint64 `json:"expected_control_revision"`
	UncertainRun    string `json:"uncertain_run"`
}

type GoalRecoveryReference struct {
	ReviewID        string `json:"review_id"`
	ControlRevision uint64 `json:"control_revision"`
}

func (r GoalRecoveryRequest) Validate() error {
	if ValidateID(r.RequestID) != nil || r.ExpectedControl == 0 || ValidateID(r.UncertainRun) != nil {
		return fmt.Errorf("%w: recovery review needs an ID, control revision and interrupted run", ErrInvalid)
	}
	return nil
}

type GoalRecoveryTarget struct {
	Workspace  string        `json:"workspace"`
	Scope      EvidenceScope `json:"scope"`
	Complete   bool          `json:"complete"`
	SHA256     string        `json:"sha256"`
	PlanSHA256 string        `json:"plan_sha256,omitempty"`
}

type GoalRecoveryFact struct {
	Kind             string `json:"kind"`
	Path             string `json:"path,omitempty"`
	RunID            string `json:"run_id,omitempty"`
	Sequence         uint64 `json:"sequence,omitempty"`
	StartedSequence  uint64 `json:"started_sequence,omitempty"`
	FinishedSequence uint64 `json:"finished_sequence,omitempty"`
	ExitCode         *int   `json:"exit_code,omitempty"`
}

type GoalRecoveryReview struct {
	Version         int                 `json:"version"`
	ReviewID        string              `json:"review_id"`
	GoalID          string              `json:"goal_id"`
	Sequence        uint64              `json:"sequence"`
	ControlRevision uint64              `json:"control_revision"`
	UncertainRun    string              `json:"uncertain_run"`
	OperationID     string              `json:"operation_id"`
	Target          *GoalRecoveryTarget `json:"target,omitempty"`
	Confirmed       []GoalRecoveryFact  `json:"confirmed"`
	Unconfirmed     []GoalRecoveryFact  `json:"unconfirmed"`
	AllowedActions  []string            `json:"allowed_actions"`
	raw             json.RawMessage
}

func recoveryPath(value string) bool {
	return fs.ValidPath(value) && filepath.IsLocal(value) && !strings.ContainsRune(value, 0)
}

func (r *GoalRecoveryReview) UnmarshalJSON(data []byte) error {
	type fields GoalRecoveryReview
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: recovery review: %w", ErrProtocol, err)
	}
	if value.Version != 1 || ValidateID(value.ReviewID) != nil || ValidateID(value.GoalID) != nil ||
		value.Sequence == 0 || value.ControlRevision == 0 || ValidateID(value.UncertainRun) != nil ||
		ValidateID(value.OperationID) != nil || value.Confirmed == nil || value.Unconfirmed == nil ||
		!(slices.Equal(value.AllowedActions, []string{"defer"}) ||
			slices.Equal(value.AllowedActions, []string{"defer", "resume"})) {
		return fmt.Errorf("%w: invalid recovery identity or action list", ErrProtocol)
	}
	if target := value.Target; target != nil {
		if !filepath.IsAbs(target.Workspace) || filepath.Clean(target.Workspace) != target.Workspace ||
			strings.ContainsRune(target.Workspace, 0) ||
			target.Complete && (!GoalDigest(target.SHA256) || len(target.Scope.Paths) == 0) ||
			!target.Complete && target.SHA256 != "" ||
			target.PlanSHA256 != "" && !GoalDigest(target.PlanSHA256) {
			return fmt.Errorf("%w: invalid recovery observation", ErrProtocol)
		}
		for _, names := range [][]string{target.Scope.Paths, target.Scope.Exclude} {
			for _, name := range names {
				if !recoveryPath(name) {
					return fmt.Errorf("%w: invalid recovery observation path", ErrProtocol)
				}
			}
		}
	}
	for _, list := range [][]GoalRecoveryFact{value.Confirmed, value.Unconfirmed} {
		for _, fact := range list {
			if strings.TrimSpace(fact.Kind) == "" || strings.ContainsRune(fact.Kind, 0) ||
				fact.Path != "" && !recoveryPath(fact.Path) ||
				fact.RunID != "" && ValidateID(fact.RunID) != nil ||
				fact.Sequence > 0 && fact.RunID == "" {
				return fmt.Errorf("%w: invalid recovery fact reference", ErrProtocol)
			}
		}
	}
	for _, fact := range value.Confirmed {
		switch fact.Kind {
		case "file_applied_and_matches", "file_not_applied_and_unchanged":
			if fact.Path == "" || fact.RunID == "" || fact.StartedSequence == 0 ||
				fact.FinishedSequence <= fact.StartedSequence || fact.Sequence != 0 || fact.ExitCode != nil {
				return fmt.Errorf("%w: incomplete file recovery fact", ErrProtocol)
			}
		case "command_finished":
			if fact.RunID == "" || fact.Sequence == 0 || fact.ExitCode == nil ||
				fact.Path != "" || fact.StartedSequence != 0 || fact.FinishedSequence != 0 {
				return fmt.Errorf("%w: incomplete command recovery fact", ErrProtocol)
			}
		}
	}
	*r = GoalRecoveryReview(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r GoalRecoveryReview) MarshalJSON() ([]byte, error) {
	if len(r.raw) != 0 {
		return r.raw, nil
	}
	type fields GoalRecoveryReview
	return json.Marshal(fields(r))
}

func (r GoalRecoveryReview) CanResume() bool {
	if !slices.Contains(r.AllowedActions, "resume") || r.Target == nil || !r.Target.Complete ||
		len(r.Unconfirmed) != 0 || len(r.Confirmed) == 0 {
		return false
	}
	for _, fact := range r.Confirmed {
		switch fact.Kind {
		case "file_applied_and_matches", "file_not_applied_and_unchanged":
		default:
			return false
		}
	}
	return true
}
