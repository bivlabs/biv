package protocol

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

type IntentCaller struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}

type IntentInput struct {
	Text   string     `json:"text"`
	Images []ImageRef `json:"images,omitempty"`
}

type IntentCriterion struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type IntentDefinition struct {
	Objective   string            `json:"objective"`
	Scope       []string          `json:"scope"`
	Exclusions  []string          `json:"exclusions"`
	Constraints []string          `json:"constraints"`
	Criteria    []IntentCriterion `json:"criteria"`
}

type IntentDocument struct {
	Version    int               `json:"version"`
	Original   IntentInput       `json:"original"`
	Caller     IntentCaller      `json:"caller"`
	Definition *IntentDefinition `json:"definition,omitempty"`
}

func ParseIntentDocument(data []byte) (IntentDocument, error) {
	var doc IntentDocument
	if len(data) > 64<<10 || !utf8.Valid(data) || json.Unmarshal(data, &doc) != nil ||
		doc.Version != 1 || strings.TrimSpace(doc.Original.Text) == "" && len(doc.Original.Images) == 0 ||
		ValidateImages(doc.Original.Images) != nil {
		return IntentDocument{}, fmt.Errorf("%w: invalid original intent input", ErrInvalid)
	}
	if doc.Caller.Kind != "human" && doc.Caller.Kind != "agent" ||
		doc.Caller.ID != "" && ValidateID(doc.Caller.ID) != nil ||
		doc.Caller.Kind == "agent" && doc.Caller.ID == "" {
		return IntentDocument{}, fmt.Errorf("%w: declared intent caller required", ErrInvalid)
	}
	if doc.Definition == nil {
		return doc, nil
	}
	def := doc.Definition
	if !intentText(def.Objective, 8192) || len(def.Criteria) < 1 || len(def.Criteria) > 64 {
		return IntentDocument{}, fmt.Errorf("%w: objective and completion criteria required", ErrInvalid)
	}
	for _, list := range [][]string{def.Scope, def.Exclusions, def.Constraints} {
		if len(list) > 64 {
			return IntentDocument{}, ErrInvalid
		}
		for _, text := range list {
			if !intentText(text, 2048) {
				return IntentDocument{}, ErrInvalid
			}
		}
	}
	seen := map[string]bool{}
	for _, criterion := range def.Criteria {
		if ValidateID(criterion.ID) != nil || seen[criterion.ID] || !intentText(criterion.Text, 2048) {
			return IntentDocument{}, fmt.Errorf("%w: invalid or duplicate completion criterion", ErrInvalid)
		}
		seen[criterion.ID] = true
	}
	return doc, nil
}

func intentText(text string, limit int) bool {
	return len(text) <= limit && strings.TrimSpace(text) != "" && utf8.ValidString(text) &&
		!strings.ContainsRune(text, 0)
}

type IntentReference struct {
	ID       string `json:"id"`
	Revision uint64 `json:"revision"`
	SHA256   string `json:"sha256"`
}

func (r IntentReference) Validate() error {
	sum, err := hex.DecodeString(r.SHA256)
	if ValidateID(r.ID) != nil || r.Revision == 0 || err != nil || len(sum) != sha256.Size ||
		strings.ToLower(r.SHA256) != r.SHA256 {
		return fmt.Errorf("%w: intent ID, positive revision and lowercase SHA-256 required", ErrInvalid)
	}
	return nil
}

type IntentChange struct {
	ID               string          `json:"id"`
	Workspace        string          `json:"workspace"`
	RequestID        string          `json:"request_id"`
	ExpectedRevision uint64          `json:"expected_revision"`
	Document         json.RawMessage `json:"document"`
}

func (change IntentChange) Validate() error {
	if ValidateID(change.ID) != nil || ValidateID(change.RequestID) != nil || !LabelWorkspace(change.Workspace) {
		return fmt.Errorf("%w: invalid intent scope or request ID", ErrInvalid)
	}
	_, err := ParseIntentDocument(change.Document)
	return err
}

type IntentRecord struct {
	Sequence uint64       `json:"sequence"`
	Revision uint64       `json:"revision"`
	Time     time.Time    `json:"time"`
	SHA256   string       `json:"sha256"`
	Change   IntentChange `json:"change"`
	raw      json.RawMessage
}

func (r IntentRecord) Reference() IntentReference {
	return IntentReference{ID: r.Change.ID, Revision: r.Revision, SHA256: r.SHA256}
}

func (r *IntentRecord) UnmarshalJSON(data []byte) error {
	type fields IntentRecord
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value.Change.Validate() != nil || value.Revision == 0 || value.Sequence < value.Revision ||
		value.Revision-1 != value.Change.ExpectedRevision || value.Time.IsZero() {
		return fmt.Errorf("%w: invalid intent receipt", ErrProtocol)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, value.Change.Document); err != nil ||
		fmt.Sprintf("%x", sha256.Sum256(compact.Bytes())) != value.SHA256 {
		return fmt.Errorf("%w: intent document digest mismatch", ErrProtocol)
	}
	*r = IntentRecord(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r IntentRecord) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original intent receipt", ErrProtocol)
	}
	return r.raw, nil
}

func (r IntentRecord) WithDefinition(definition IntentDefinition) (json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(r.Change.Document, &object); err != nil {
		return nil, err
	}
	value, err := json.Marshal(definition)
	if err != nil {
		return nil, err
	}
	object["definition"] = value
	data, err := json.Marshal(object)
	if err != nil {
		return nil, err
	}
	if _, err := ParseIntentDocument(data); err != nil {
		return nil, err
	}
	return data, nil
}
