package memory

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"
)

const ExtractionVersion = 2

var engineOnly = []string{"uid", "project", "speaker", "origin", "workspace", "sha256", "quote", "count",
	"request_id", "revision", "time", "supersedes", "review_due_at", "expiry_unknown", "v", "state", "metadata", "presumption", "self", "evidence"}

type ExtractionSource struct {
	RunID          string `json:"run_id,omitempty"`
	Sequence       uint64 `json:"sequence,omitempty"`
	IntentID       string `json:"intent_id,omitempty"`
	IntentRevision uint64 `json:"intent_revision,omitempty"`
	GoalID         string `json:"goal_id,omitempty"`
	Note           uint64 `json:"note,omitempty"`
	Start          int    `json:"start,omitempty"`
	End            int    `json:"end,omitempty"`
	External       bool   `json:"external,omitempty"`
}

type ExtractionTarget struct {
	Name             string `json:"name"`
	ExpectedRevision uint64 `json:"expected_revision"`
}

type ExtractionChange struct {
	Op               string             `json:"op"`
	Type             string             `json:"type"`
	Name             string             `json:"name"`
	Scope            string             `json:"scope"`
	ExpectedRevision uint64             `json:"expected_revision"`
	Kind             string             `json:"kind"`
	Content          string             `json:"content,omitempty"`
	Detail           string             `json:"detail,omitempty"`
	Reason           string             `json:"reason"`
	Sources          []ExtractionSource `json:"sources"`
	Until            string             `json:"until,omitempty"`
	ExpiresAt        *time.Time         `json:"expires_at,omitempty"`
	Unresolved       bool               `json:"unresolved,omitempty"`
	Merge            []ExtractionTarget `json:"merge,omitempty"`
	Subject          string             `json:"subject,omitempty"`
	Side             string             `json:"side,omitempty"`
	ownerWords       bool
}

func KeepOwnerWords(c ExtractionChange, keep bool) ExtractionChange {
	c.ownerWords = keep && c.Type == "preference" && c.Kind == "explicit"
	return c
}

func (c ExtractionChange) OwnerWords() bool { return c.ownerWords }

type ExtractionItem struct {
	Change ExtractionChange
	Reason string
	Rule   string
	Detail string
}

func ProposalVersion(data []byte) int {
	var head struct {
		Version int `json:"version"`
	}
	if json.Unmarshal(data, &head) != nil {
		return 0
	}
	return head.Version
}

func ParseExtraction(data []byte) ([]ExtractionItem, error) {
	if len(data) > MaxProposalBytes {
		return nil, fmt.Errorf("%w: memory proposal exceeds 64 KiB", ErrInvalid)
	}
	keys := json.NewDecoder(bytes.NewReader(data))
	keys.UseNumber()
	if err := proposalKeys(keys); err != nil {
		return nil, errors.Join(ErrInvalid, err)
	}
	var envelope struct {
		Version int               `json:"version"`
		Changes []json.RawMessage `json:"changes"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil {
		return nil, errors.Join(ErrInvalid, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return nil, ErrInvalid
	}
	if envelope.Version != ExtractionVersion || envelope.Changes == nil || len(envelope.Changes) > 8 {
		return nil, fmt.Errorf("%w: memory proposal requires version 2 and zero to eight changes", ErrInvalid)
	}
	items := make([]ExtractionItem, len(envelope.Changes))
	for i, raw := range envelope.Changes {
		if field := engineOnlyField(raw); field != "" {
			items[i] = ExtractionItem{Reason: "engine_only_field", Rule: "C14", Detail: field}
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&items[i].Change); err != nil {
			items[i] = ExtractionItem{Reason: "invalid", Detail: err.Error()}
		}
	}
	return items, nil
}

func engineOnlyField(raw json.RawMessage) string {
	var change map[string]json.RawMessage
	if json.Unmarshal(raw, &change) != nil {
		return ""
	}
	for name := range change {
		if slices.Contains(engineOnly, name) {
			return name
		}
	}
	var sources []map[string]json.RawMessage
	if json.Unmarshal(change["sources"], &sources) != nil {
		return ""
	}
	for _, source := range sources {
		for name := range source {
			if slices.Contains(engineOnly, name) {
				return "sources." + name
			}
		}
	}
	return ""
}
