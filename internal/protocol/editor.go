package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"
)

type EditorRequest struct {
	DraftKey
	RequestID        string   `json:"request_id"`
	ExpectedRevision uint64   `json:"expected_revision"`
	Argv             []string `json:"argv"`
	Cols             int      `json:"cols"`
	Rows             int      `json:"rows"`
	Timeout          int      `json:"timeout_seconds"`
}

func (r EditorRequest) Validate() error {
	if err := r.DraftKey.Validate(); err != nil {
		return err
	}
	if len(r.Argv) > 128 || r.ExpectedRevision == math.MaxUint64 {
		return ErrInvalid
	}
	return (ProcessStart{RequestID: r.RequestID, Argv: r.Argv, Timeout: r.Timeout,
		PTY: true, Cols: r.Cols, Rows: r.Rows}).Validate()
}

type EditorFinish struct {
	RequestID        string `json:"request_id"`
	ExpectedRevision uint64 `json:"expected_revision"`
	ContentSHA256    string `json:"content_sha256"`
}

type Editor struct {
	ID             string        `json:"id"`
	CreatedAt      time.Time     `json:"created_at"`
	Request        EditorRequest `json:"request"`
	Process        *Process      `json:"process,omitempty"`
	Text           *string       `json:"text,omitempty"`
	ContentSHA256  string        `json:"content_sha256,omitempty"`
	CandidateError string        `json:"candidate_error,omitempty"`
	Saved          *DraftReceipt `json:"saved,omitempty"`
	Discarded      bool          `json:"discarded"`
	raw            json.RawMessage
}

func (e *Editor) UnmarshalJSON(data []byte) error {
	type fields Editor
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: editor: %v", ErrProtocol, err)
	}
	if ValidateID(value.ID) != nil || value.Request.Validate() != nil ||
		value.Process != nil && (value.Process.Owner.RunID != "editor-"+value.ID ||
			value.Process.Owner.Workspace != value.Request.Workspace || value.Process.Owner.SessionID != value.Request.SessionID ||
			!value.Process.Request.PTY || value.Process.Request.RequestID != value.Request.RequestID ||
			value.Process.Request.Timeout != value.Request.Timeout ||
			value.Process.Request.Cols != value.Request.Cols || value.Process.Request.Rows != value.Request.Rows ||
			len(value.Process.Request.Argv) != len(value.Request.Argv)+1 ||
			!slices.Equal(value.Process.Request.Argv[:len(value.Request.Argv)], value.Request.Argv)) ||
		value.Saved != nil && value.Saved.DraftKey != value.Request.DraftKey {
		return fmt.Errorf("%w: invalid editor identity or scope", ErrProtocol)
	}
	if value.Text != nil && (len(*value.Text) > 1<<20 || fmt.Sprintf("%x", sha256.Sum256([]byte(*value.Text))) != value.ContentSHA256) {
		return fmt.Errorf("%w: editor candidate hash differs", ErrProtocol)
	}
	*e = Editor(value)
	e.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (e Editor) MarshalJSON() ([]byte, error) {
	if len(e.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original editor record", ErrProtocol)
	}
	return e.raw, nil
}

type EditorReceipt struct {
	EditorID  string       `json:"editor_id"`
	RequestID string       `json:"request_id"`
	Draft     DraftReceipt `json:"draft"`
	raw       json.RawMessage
}

func (r *EditorReceipt) UnmarshalJSON(data []byte) error {
	type fields EditorReceipt
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: editor receipt: %v", ErrProtocol, err)
	}
	if ValidateID(value.EditorID) != nil || ValidateID(value.RequestID) != nil || value.Draft.Revision == 0 {
		return fmt.Errorf("%w: invalid editor receipt", ErrProtocol)
	}
	*r = EditorReceipt(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r EditorReceipt) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original editor receipt", ErrProtocol)
	}
	return r.raw, nil
}
