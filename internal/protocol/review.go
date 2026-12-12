package protocol

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type EvidenceScope struct {
	Paths          []string           `json:"paths"`
	Exclude        []string           `json:"exclude,omitempty"`
	GraphPlan      *GraphEvidencePlan `json:"graph_plan,omitempty"`
	TemplateSHA256 string             `json:"template_sha256,omitempty"`
}

func (s EvidenceScope) Validate() error {
	if s.TemplateSHA256 != "" && (s.GraphPlan == nil || !GoalDigest(s.TemplateSHA256)) {
		return fmt.Errorf("%w: effective evidence requires a valid template digest and plan", ErrInvalid)
	}
	if len(s.Paths) == 0 || len(s.Paths) > 32 || len(s.Exclude) > 32 {
		return fmt.Errorf("%w: evidence requires 1..32 paths and at most 32 exclusions", ErrInvalid)
	}
	lists := [][]string{s.Paths, s.Exclude}
	if s.GraphPlan != nil {
		if len(s.Exclude) != 0 {
			return fmt.Errorf("%w: graph evidence uses declared artifacts, not exclusions", ErrInvalid)
		}
		if s.GraphPlan.RequiredInputs == nil || len(s.GraphPlan.RequiredInputs) > 32 || len(s.GraphPlan.ArtifactPaths) > 32 {
			return fmt.Errorf("%w: graph evidence requires explicit inputs and at most 32 inputs and artifacts", ErrInvalid)
		}
		lists = append(lists, s.GraphPlan.RequiredInputs, s.GraphPlan.ArtifactPaths)
	}
	for _, list := range lists {
		for _, name := range list {
			first, _, _ := strings.Cut(name, "/")
			if len(name) > 1024 || !fs.ValidPath(name) || !filepath.IsLocal(name) ||
				path.Clean(name) != name || !utf8.ValidString(name) ||
				strings.ContainsAny(name, "\\\x00") || strings.Contains(first, ":") {
				return fmt.Errorf("%w: evidence path %q must be a clean local slash-separated path of at most 1024 bytes", ErrInvalid, name)
			}
		}
	}
	if s.GraphPlan != nil {
		return s.GraphPlan.validate(s)
	}
	return nil
}

type CheckRef struct {
	RunID    string `json:"run_id"`
	Sequence uint64 `json:"sequence"`
}

type ReviewRequest struct {
	RequestID string     `json:"request_id"`
	Checks    []CheckRef `json:"checks"`
}

func (r ReviewRequest) Validate(runID string) error {
	if err := ValidateID(runID); err != nil {
		return err
	}
	if err := ValidateID(r.RequestID); err != nil {
		return err
	}
	if len(r.Checks) > 64 {
		return fmt.Errorf("%w: review supports at most 64 selected checks", ErrInvalid)
	}
	seen := make(map[uint64]bool)
	for _, ref := range r.Checks {
		if ref.RunID != runID || ref.Sequence == 0 || seen[ref.Sequence] {
			return fmt.Errorf("%w: checks must be distinct positive event sequences of this run", ErrInvalid)
		}
		seen[ref.Sequence] = true
	}
	return nil
}

type AcceptanceRequest struct {
	RequestID      string `json:"request_id"`
	ReviewSequence uint64 `json:"review_sequence"`
}

func (r AcceptanceRequest) Validate(runID string) error {
	if err := ValidateID(runID); err != nil {
		return err
	}
	if err := ValidateID(r.RequestID); err != nil {
		return err
	}
	if r.ReviewSequence == 0 {
		return fmt.Errorf("%w: acceptance requires a positive review sequence", ErrInvalid)
	}
	return nil
}
