package drafts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/intents"
)

const ProfileDirectory = "drafts"

const MaxText = 1 << 20

var (
	ErrInvalid  = errors.New("invalid draft request")
	ErrConflict = errors.New("draft revision conflict")
	safeID      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
)

type Key struct {
	Workspace string `json:"workspace"`
	SessionID string `json:"session_id,omitempty"`
}

func (k Key) Validate() error {
	if !filepath.IsAbs(k.Workspace) || filepath.Clean(k.Workspace) != k.Workspace ||
		len(k.Workspace) > 4096 || !utf8.ValidString(k.Workspace) || strings.ContainsRune(k.Workspace, 0) ||
		k.SessionID != "" && !safeID.MatchString(k.SessionID) {
		return ErrInvalid
	}
	return nil
}

type Record struct {
	Key
	Text      string             `json:"text"`
	Images    []images.Ref       `json:"images"`
	Intent    *intents.Reference `json:"intent"`
	Revision  uint64             `json:"revision"`
	UpdatedAt time.Time          `json:"updated_at,omitzero"`
}

type Change struct {
	Key
	RequestID        string             `json:"request_id"`
	ExpectedRevision uint64             `json:"expected_revision"`
	Text             string             `json:"text"`
	Images           *[]images.Ref      `json:"images,omitempty"`
	Intent           *intents.Reference `json:"intent,omitempty"`
	ClearIntent      bool               `json:"clear_intent,omitempty"`
}

type Receipt struct {
	Key
	RequestID string    `json:"request_id"`
	Revision  uint64    `json:"revision"`
	UpdatedAt time.Time `json:"updated_at"`
}

type savedReceipt struct {
	Receipt
	Digest string `json:"digest"`
}

type document struct {
	Version  int            `json:"version"`
	Draft    Record         `json:"draft"`
	Receipts []savedReceipt `json:"receipts"`
}

func decodeDraft(data []byte, expected *Key) (document, error) {
	var doc document
	if err := json.Unmarshal(data, &doc); err != nil {
		return document{}, fmt.Errorf("decode draft: %w", err)
	}
	if doc.Version != 1 || expected != nil && doc.Draft.Key != *expected || len(doc.Draft.Text) > MaxText ||
		!utf8.ValidString(doc.Draft.Text) || doc.Draft.Revision == 0 ||
		doc.Draft.UpdatedAt.IsZero() || len(doc.Receipts) == 0 || len(doc.Receipts) > maxReceipts ||
		images.ValidateSelection(doc.Draft.Images) != nil ||
		doc.Draft.Intent != nil && doc.Draft.Intent.Validate() != nil {
		return document{}, fmt.Errorf("%w: invalid stored draft", ErrInvalid)
	}
	return doc, nil
}

func ReadText(reader io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(reader, MaxText+1))
	if err != nil {
		return "", err
	}
	if len(data) > MaxText || !utf8.Valid(data) {
		return "", fmt.Errorf("%w: editor text must be UTF-8 and at most 1 MiB", ErrInvalid)
	}
	return string(data), nil
}
