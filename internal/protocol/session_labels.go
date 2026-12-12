package protocol

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

type SessionLabelChange struct {
	Workspace        string `json:"workspace"`
	SessionID        string `json:"session_id"`
	RequestID        string `json:"request_id"`
	ExpectedRevision uint64 `json:"expected_revision"`
	Label            string `json:"label"`
}

func LabelWorkspace(workspace string) bool {
	return filepath.IsAbs(workspace) && filepath.Clean(workspace) == workspace && len(workspace) <= 4096 &&
		utf8.ValidString(workspace) && !strings.ContainsRune(workspace, 0)
}

func (input SessionLabelChange) Validate() error {
	if !LabelWorkspace(input.Workspace) || ValidateID(input.SessionID) != nil || ValidateID(input.RequestID) != nil ||
		!utf8.ValidString(input.Label) || utf8.RuneCountInString(input.Label) > 120 ||
		strings.TrimSpace(input.Label) != input.Label || strings.IndexFunc(input.Label, unicode.IsControl) >= 0 {
		return fmt.Errorf("%w: invalid session label scope, request ID or single-line label", ErrInvalid)
	}
	return nil
}

func DecodeSessionLabel(event Event) (SessionLabelChange, error) {
	var fields struct {
		Label *SessionLabelChange `json:"session_label"`
	}
	if json.Unmarshal(event.raw, &fields) != nil || event.Kind != "session_label_changed" ||
		fields.Label == nil || fields.Label.Validate() != nil || fields.Label.ExpectedRevision >= event.Sequence {
		return SessionLabelChange{}, fmt.Errorf("%w: invalid session label receipt", ErrProtocol)
	}
	return *fields.Label, nil
}

type SessionLabel struct {
	Workspace string `json:"workspace"`
	SessionID string `json:"session_id"`
	RootRunID string `json:"root_run_id"`
	Revision  uint64 `json:"revision"`
	Label     string `json:"label"`
	Record    *Event `json:"record,omitempty"`
	raw       json.RawMessage
}

func (label *SessionLabel) UnmarshalJSON(data []byte) error {
	type fields SessionLabel
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if !LabelWorkspace(value.Workspace) || ValidateID(value.SessionID) != nil || ValidateID(value.RootRunID) != nil {
		return fmt.Errorf("%w: invalid label scope", ErrProtocol)
	}
	if value.Revision == 0 {
		if value.Record != nil || value.Label != "" {
			return fmt.Errorf("%w: unrecorded label", ErrProtocol)
		}
	} else {
		if value.Record == nil {
			return fmt.Errorf("%w: missing label receipt", ErrProtocol)
		}
		input, err := DecodeSessionLabel(*value.Record)
		if err != nil || value.Record.RunID != value.RootRunID || value.Record.Sequence != value.Revision ||
			input.SessionID != value.SessionID || input.Workspace != value.Workspace || input.Label != value.Label {
			return fmt.Errorf("%w: label receipt differs from the snapshot", ErrProtocol)
		}
	}
	*label = SessionLabel(value)
	label.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (label SessionLabel) MarshalJSON() ([]byte, error) {
	if len(label.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original label snapshot", ErrProtocol)
	}
	return label.raw, nil
}
