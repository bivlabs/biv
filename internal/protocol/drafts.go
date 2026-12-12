package protocol

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

type DraftKey struct {
	Workspace string `json:"workspace"`
	SessionID string `json:"session_id,omitempty"`
}

func (k DraftKey) Validate() error {
	if !filepath.IsAbs(k.Workspace) || filepath.Clean(k.Workspace) != k.Workspace ||
		len(k.Workspace) > 4096 || !utf8.ValidString(k.Workspace) || strings.ContainsRune(k.Workspace, 0) {
		return fmt.Errorf("%w: draft workspace must be an absolute clean path", ErrInvalid)
	}
	if k.SessionID != "" {
		return ValidateID(k.SessionID)
	}
	return nil
}

type Draft struct {
	DraftKey
	Text        string           `json:"text"`
	Images      []ImageRef       `json:"images,omitempty"`
	Intent      *IntentReference `json:"intent,omitempty"`
	Revision    uint64           `json:"revision"`
	UpdatedAt   time.Time        `json:"updated_at,omitzero"`
	raw         json.RawMessage
	ImagesKnown bool `json:"-"`
	IntentKnown bool `json:"-"`
}

func (d *Draft) UnmarshalJSON(data []byte) error {
	type fields Draft
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: draft: %v", ErrProtocol, err)
	}
	if value.DraftKey.Validate() != nil || len(value.Text) > 1<<20 || !utf8.ValidString(value.Text) ||
		ValidateImages(value.Images) != nil ||
		value.Intent != nil && value.Intent.Validate() != nil ||
		value.Revision == 0 && (value.Text != "" || len(value.Images) != 0 || value.Intent != nil || !value.UpdatedAt.IsZero()) ||
		value.Revision > 0 && value.UpdatedAt.IsZero() {
		return fmt.Errorf("%w: invalid draft record", ErrProtocol)
	}
	*d = Draft(value)
	var fieldsPresent struct {
		Images json.RawMessage `json:"images"`
		Intent json.RawMessage `json:"intent"`
	}
	if err := json.Unmarshal(data, &fieldsPresent); err != nil {
		return fmt.Errorf("%w: draft image field: %v", ErrProtocol, err)
	}
	d.ImagesKnown = len(fieldsPresent.Images) > 0
	d.IntentKnown = len(fieldsPresent.Intent) > 0
	d.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (d Draft) MarshalJSON() ([]byte, error) {
	if len(d.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original draft record", ErrProtocol)
	}
	return d.raw, nil
}

type DraftChange struct {
	DraftKey
	RequestID        string           `json:"request_id"`
	ExpectedRevision uint64           `json:"expected_revision"`
	Text             string           `json:"text"`
	Images           *[]ImageRef      `json:"images,omitempty"`
	Intent           *IntentReference `json:"intent,omitempty"`
	ClearIntent      bool             `json:"clear_intent,omitempty"`
}

func (c DraftChange) Validate() error {
	if c.Intent != nil {
		if c.ClearIntent || c.Intent.Validate() != nil {
			return fmt.Errorf("%w: invalid or conflicting draft intent selection", ErrInvalid)
		}
	}
	if c.Images != nil {
		if err := ValidateImages(*c.Images); err != nil {
			return err
		}
	}
	if err := c.DraftKey.Validate(); err != nil {
		return err
	}
	if err := ValidateID(c.RequestID); err != nil {
		return err
	}
	if c.ExpectedRevision == math.MaxUint64 || len(c.Text) > 1<<20 || !utf8.ValidString(c.Text) {
		return fmt.Errorf("%w: draft must be UTF-8, at most 1 MiB, and have an available revision", ErrInvalid)
	}
	return nil
}

type DraftReceipt struct {
	DraftKey
	RequestID string    `json:"request_id"`
	Revision  uint64    `json:"revision"`
	UpdatedAt time.Time `json:"updated_at"`
	raw       json.RawMessage
}

func (r *DraftReceipt) UnmarshalJSON(data []byte) error {
	type fields DraftReceipt
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: draft receipt: %v", ErrProtocol, err)
	}
	if value.DraftKey.Validate() != nil || ValidateID(value.RequestID) != nil ||
		value.Revision == 0 || value.UpdatedAt.IsZero() {
		return fmt.Errorf("%w: invalid draft receipt", ErrProtocol)
	}
	*r = DraftReceipt(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r DraftReceipt) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original draft receipt", ErrProtocol)
	}
	return r.raw, nil
}
