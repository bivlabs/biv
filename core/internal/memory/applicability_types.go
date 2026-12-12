package memory

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

type ApplicabilitySource struct {
	Workspace   string `json:"workspace"`
	RunID       string `json:"run_id,omitempty"`
	Sequence    uint64 `json:"sequence,omitempty"`
	IntentID    string `json:"intent_id,omitempty"`
	Revision    uint64 `json:"revision,omitempty"`
	GoalID      string `json:"goal_id,omitempty"`
	Note        uint64 `json:"note,omitempty"`
	SHA256      string `json:"sha256"`
	QuoteSHA256 string `json:"quote_sha256"`
	Start       int    `json:"start"`
	End         int    `json:"end"`
	Speaker     string `json:"speaker"`
	Evidence    string `json:"evidence,omitempty"`
}

func (source ApplicabilitySource) Reference() Source {
	return Source{Workspace: source.Workspace, RunID: source.RunID, Sequence: source.Sequence,
		IntentID: source.IntentID, Revision: source.Revision, GoalID: source.GoalID, Note: source.Note,
		SHA256: source.SHA256, Start: source.Start, End: source.End, Speaker: source.Speaker, Evidence: source.Evidence}
}

type ApplicabilityBasis struct {
	Key
	UID          string                `json:"uid"`
	Project      string                `json:"project"`
	NoteRevision uint64                `json:"note_revision"`
	Sources      []ApplicabilitySource `json:"sources"`
}

type ApplicabilityRecord struct {
	Version          int                  `json:"version"`
	ID               string               `json:"id"`
	RequestID        string               `json:"request_id"`
	ExpectedRevision uint64               `json:"expected_revision"`
	Action           string               `json:"action"`
	Basis            string               `json:"basis"`
	Scope            string               `json:"scope"`
	Workspace        string               `json:"workspace"`
	SessionID        string               `json:"session_id"`
	Digest           string               `json:"digest"`
	RequestDigest    string               `json:"request_digest"`
	ExpiresAt        *time.Time           `json:"expires_at,omitempty"`
	Evidence         []ApplicabilityBasis `json:"evidence"`
}

func (record ApplicabilityRecord) State() string {
	switch record.Action {
	case "confirm", "declare":
		return "active"
	case "dismiss":
		return "dismissed"
	case "withdraw":
		return "withdrawn"
	default:
		return ""
	}
}

func (record ApplicabilityRecord) validate() error {
	if record.Version != 1 || !applicabilityHash(record.ID) || !safeID.MatchString(record.RequestID) ||
		record.Scope != "user" || !applicabilityHash(record.Digest) || !applicabilityHash(record.RequestDigest) ||
		record.ExpiresAt != nil && record.ExpiresAt.IsZero() || record.State() == "" {
		return fmt.Errorf("%w: invalid applicability decision", ErrInvalid)
	}
	if err := (ControlKey{Workspace: record.Workspace, SessionID: record.SessionID}).Validate(); err != nil {
		return err
	}
	switch record.Basis {
	case "two_projects":
		if len(record.Evidence) != 2 || record.Action == "declare" {
			return fmt.Errorf("%w: two-project applicability needs two original records", ErrInvalid)
		}
	case "owner_declaration":
		if len(record.Evidence) != 1 || record.Action == "confirm" || record.Action == "dismiss" {
			return fmt.Errorf("%w: a declaration needs one original record", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: unsupported applicability basis", ErrInvalid)
	}
	for i, basis := range record.Evidence {
		if err := basis.validate(); err != nil {
			return err
		}
		for _, previous := range record.Evidence[:i] {
			if previous.Workspace == basis.Workspace || previous.Project == basis.Project || previous.UID == basis.UID {
				return fmt.Errorf("%w: applicability records must identify distinct projects", ErrInvalid)
			}
		}
	}
	return nil
}

func (basis ApplicabilityBasis) validate() error {
	if basis.Scope != "workspace" || !ValidUID(basis.UID) || !ValidProject(basis.Project) ||
		basis.NoteRevision == 0 || len(basis.Sources) == 0 || len(basis.Sources) > 8 {
		return fmt.Errorf("%w: invalid original applicability record", ErrInvalid)
	}
	if err := basis.Key.validate(); err != nil {
		return err
	}
	for i, source := range basis.Sources {
		reference := source.Reference()
		reference.Start, reference.End = 0, 0
		if err := reference.Validate(); err != nil {
			return err
		}
		if source.Workspace != basis.Workspace || !applicabilityHash(source.QuoteSHA256) ||
			source.Speaker == "" || source.Start < 0 || source.End < 0 ||
			(source.Start != 0 || source.End != 0) && source.Start >= source.End ||
			slices.Contains(basis.Sources[:i], source) {
			return fmt.Errorf("%w: invalid fixed applicability source", ErrInvalid)
		}
	}
	return nil
}

func applicabilityHash(value string) bool {
	return len(value) == 64 && strings.Trim(value, "0123456789abcdef") == ""
}

func (record *ApplicabilityRecord) clone() *ApplicabilityRecord {
	if record == nil {
		return nil
	}
	copy := *record
	copy.Evidence = slices.Clone(record.Evidence)
	for i := range copy.Evidence {
		copy.Evidence[i].Sources = slices.Clone(record.Evidence[i].Sources)
	}
	if record.ExpiresAt != nil {
		at := *record.ExpiresAt
		copy.ExpiresAt = &at
	}
	return &copy
}
