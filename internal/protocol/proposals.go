package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const ProposalFence = "```biv-proposals"

type Proposal struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Detail    string `json:"detail"`
	Rationale string `json:"rationale"`
}

func ValidateProposals(items []Proposal) error {
	if len(items) < 1 || len(items) > 16 {
		return fmt.Errorf("%w: 1..16 separate proposals required", ErrInvalid)
	}
	seen := map[string]bool{}
	for _, item := range items {
		if ValidateID(item.ID) != nil || seen[item.ID] || strings.TrimSpace(item.Title) == "" ||
			len(item.Title) > 256 || !utf8.ValidString(item.Title) ||
			strings.IndexFunc(item.Title, unicode.IsControl) >= 0 {
			return fmt.Errorf("%w: unique proposal IDs and single-line titles required", ErrInvalid)
		}
		for _, text := range []string{item.Detail, item.Rationale} {
			if strings.TrimSpace(text) == "" || len(text) > 4096 || !utf8.ValidString(text) ||
				strings.ContainsRune(text, 0) {
				return fmt.Errorf("%w: bounded proposal detail and rationale required", ErrInvalid)
			}
		}
		seen[item.ID] = true
	}
	return nil
}

func ParseProposals(text string) ([]Proposal, bool, error) {
	block, found, err := fencedBlock(text, ProposalFence, "proposal")
	if err != nil || !found {
		return nil, found, err
	}
	var report struct {
		Version int        `json:"version"`
		Items   []Proposal `json:"items"`
	}
	decoder := json.NewDecoder(strings.NewReader(block))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&report); err != nil {
		return nil, true, fmt.Errorf("%w: proposal JSON: %v", ErrInvalid, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return nil, true, fmt.Errorf("%w: one proposal object required", ErrInvalid)
	}
	if report.Version != 1 {
		return nil, true, fmt.Errorf("%w: proposal version must be 1", ErrInvalid)
	}
	if err := ValidateProposals(report.Items); err != nil {
		return nil, true, err
	}
	return report.Items, true, nil
}

type ProposalReport struct {
	RequestID      string          `json:"request_id"`
	Intent         IntentReference `json:"intent,omitzero"`
	NoIntent       bool            `json:"no_intent,omitempty"`
	SourceSequence uint64          `json:"source_sequence"`
	SourceSHA256   string          `json:"source_sha256"`
	Items          []Proposal      `json:"items"`
}

func (r ProposalReport) Validate() error {
	sum, err := hex.DecodeString(r.SourceSHA256)
	pinned := r.Intent != IntentReference{}
	if ValidateID(r.RequestID) != nil || pinned == r.NoIntent || pinned && r.Intent.Validate() != nil || r.SourceSequence == 0 ||
		err != nil || len(sum) != sha256.Size || strings.ToLower(r.SourceSHA256) != r.SourceSHA256 {
		return fmt.Errorf("%w: invalid proposal source or intent", ErrInvalid)
	}
	return ValidateProposals(r.Items)
}

func DecodeProposalReport(event Event) (ProposalReport, error) {
	var body struct {
		Proposal *ProposalReport `json:"proposal"`
	}
	if json.Unmarshal(event.raw, &body) != nil || event.Kind != "proposal_recorded" ||
		body.Proposal == nil || body.Proposal.Validate() != nil ||
		body.Proposal.SourceSequence >= event.Sequence {
		return ProposalReport{}, fmt.Errorf("%w: invalid recorded proposal report", ErrProtocol)
	}
	return *body.Proposal, nil
}

type ProposalCollection struct {
	Run    Run    `json:"run"`
	Source *Event `json:"source,omitempty"`
	Found  bool   `json:"found"`
	Report *Event `json:"report,omitempty"`
}
