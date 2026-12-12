package intents

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/images"
)

const (
	MaxDocument = 64 << 10
	maxLedger   = 64 << 20
)

var (
	ErrInvalid  = errors.New("invalid intent")
	ErrConflict = errors.New("intent revision conflict")
	ErrNotFound = errors.New("intent not found")
	ErrClosed   = errors.New("intent store unavailable")
	safeID      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
)

type Caller struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}

type Input struct {
	Text   string       `json:"text"`
	Images []images.Ref `json:"images,omitempty"`
}

type Criterion struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type Definition struct {
	Objective   string      `json:"objective"`
	Scope       []string    `json:"scope"`
	Exclusions  []string    `json:"exclusions"`
	Constraints []string    `json:"constraints"`
	Criteria    []Criterion `json:"criteria"`
}

type Document struct {
	Version    int         `json:"version"`
	Original   Input       `json:"original"`
	Caller     Caller      `json:"caller"`
	Definition *Definition `json:"definition,omitempty"`
}

type Reference struct {
	ID       string `json:"id"`
	Revision uint64 `json:"revision"`
	SHA256   string `json:"sha256"`
}

func (r Reference) Validate() error {
	if !safeID.MatchString(r.ID) || r.Revision == 0 || len(r.SHA256) != 64 {
		return ErrInvalid
	}
	for _, c := range r.SHA256 {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return ErrInvalid
		}
	}
	return nil
}

type Change struct {
	ID               string          `json:"id"`
	Workspace        string          `json:"workspace"`
	RequestID        string          `json:"request_id"`
	ExpectedRevision uint64          `json:"expected_revision"`
	Document         json.RawMessage `json:"document"`
}

type Record struct {
	Sequence uint64    `json:"sequence"`
	Revision uint64    `json:"revision"`
	Time     time.Time `json:"time"`
	SHA256   string    `json:"sha256"`
	Change   Change    `json:"change"`
	raw      json.RawMessage
}

func (r Record) Reference() Reference {
	return Reference{ID: r.Change.ID, Revision: r.Revision, SHA256: r.SHA256}
}

func (r Record) MarshalJSON() ([]byte, error) {
	if len(r.raw) != 0 {
		return append([]byte(nil), r.raw...), nil
	}
	type wire Record
	return json.Marshal(wire(r))
}

func (r *Record) UnmarshalJSON(data []byte) error {
	type wire Record
	var value wire
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*r = Record(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r Record) clone() Record {
	r.raw = append(json.RawMessage(nil), r.raw...)
	r.Change.Document = append(json.RawMessage(nil), r.Change.Document...)
	return r
}

func validWorkspace(workspace string) bool {
	return filepath.IsAbs(workspace) && filepath.Clean(workspace) == workspace &&
		len(workspace) <= 4096 && utf8.ValidString(workspace) && !strings.ContainsRune(workspace, 0)
}

func parseChange(change Change) (Change, error) {
	if !safeID.MatchString(change.ID) || !safeID.MatchString(change.RequestID) ||
		!validWorkspace(change.Workspace) {
		return Change{}, ErrInvalid
	}
	if _, err := ParseDocument(change.Document); err != nil {
		return Change{}, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, change.Document); err != nil {
		return Change{}, errors.Join(ErrInvalid, err)
	}
	change.Document = append(json.RawMessage(nil), compact.Bytes()...)
	return change, nil
}

func digest(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
