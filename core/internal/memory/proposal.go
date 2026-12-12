package memory

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const MaxProposalBytes = 64 << 10

type ProposedChange struct {
	Key
	ExpectedRevision uint64    `json:"expected_revision"`
	Content          string    `json:"content,omitempty"`
	Retract          bool      `json:"retract,omitempty"`
	Metadata         *Metadata `json:"metadata"`
}

type Proposal struct {
	Version int              `json:"version"`
	Changes []ProposedChange `json:"changes"`
}

func ParseProposal(data []byte) (Proposal, error) {
	if len(data) > MaxProposalBytes {
		return Proposal{}, fmt.Errorf("%w: memory proposal exceeds 64 KiB", ErrInvalid)
	}
	keys := json.NewDecoder(bytes.NewReader(data))
	keys.UseNumber()
	if err := proposalKeys(keys); err != nil {
		return Proposal{}, errors.Join(ErrInvalid, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var proposal Proposal
	if err := decoder.Decode(&proposal); err != nil {
		return Proposal{}, errors.Join(ErrInvalid, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return Proposal{}, ErrInvalid
	}
	if proposal.Version != 1 || len(proposal.Changes) > 8 || proposal.Changes == nil {
		return Proposal{}, fmt.Errorf("%w: memory proposal requires version 1 and zero to eight changes", ErrInvalid)
	}
	seen := map[Key]bool{}
	contentBytes := 0
	for _, change := range proposal.Changes {
		contentBytes += len(change.Content)
		if change.Metadata == nil || seen[change.Key] || contentBytes > 16<<10 {
			return Proposal{}, fmt.Errorf("%w: memory proposal metadata, keys or content bound", ErrInvalid)
		}
		seen[change.Key] = true
		input := Change{Key: change.Key, RequestID: "proposal", ExpectedRevision: change.ExpectedRevision,
			Content: change.Content, Retract: change.Retract, Metadata: change.Metadata}
		if err := validateChange(input, Origin{Kind: "operator"}); err != nil {
			return Proposal{}, err
		}
	}
	return proposal, nil
}

func proposalKeys(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return fmt.Errorf("duplicate memory proposal key")
			}
			seen[name] = true
			if err := proposalKeys(decoder); err != nil {
				return err
			}
		}
	case '[':
		for decoder.More() {
			if err := proposalKeys(decoder); err != nil {
				return err
			}
		}
	default:
		return ErrInvalid
	}
	_, err = decoder.Token()
	return err
}
