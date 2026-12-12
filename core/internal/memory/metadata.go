package memory

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type Source struct {
	Workspace string `json:"workspace"`
	RunID     string `json:"run_id,omitempty"`
	Sequence  uint64 `json:"sequence,omitempty"`
	IntentID  string `json:"intent_id,omitempty"`
	Revision  uint64 `json:"revision,omitempty"`
	GoalID    string `json:"goal_id,omitempty"`
	Note      uint64 `json:"note,omitempty"`
	SHA256    string `json:"sha256"`
	Quote     string `json:"quote,omitempty"`
	Start     int    `json:"start,omitempty"`
	End       int    `json:"end,omitempty"`
	Speaker   string `json:"speaker,omitempty"`
	Evidence  string `json:"evidence,omitempty"`
	Project   string `json:"project,omitempty"`
}

func (s Source) Validate() error {
	run := s.RunID != "" && s.IntentID == "" && s.Revision == 0 && s.GoalID == "" && s.Note == 0 &&
		safeID.MatchString(s.RunID) && s.Sequence > 0
	intent := s.IntentID != "" && s.RunID == "" && s.Sequence == 0 && s.GoalID == "" && s.Note == 0 &&
		safeID.MatchString(s.IntentID) && s.Revision > 0
	note := s.GoalID != "" && s.RunID == "" && s.IntentID == "" && s.Sequence == 0 && s.Revision == 0 &&
		safeID.MatchString(s.GoalID) && s.Note > 0
	span := s.Start == 0 && s.End == 0 || s.Start >= 0 && s.Start < s.End && s.Quote != ""
	hash, err := hex.DecodeString(s.SHA256)
	if !run && !intent && !note || !span || s.Speaker != "" && !slices.Contains(Speakers, s.Speaker) ||
		s.Evidence != "" && !slices.Contains([]string{"owner", "receipt", "failure", "verdict"}, s.Evidence) || !filepath.IsAbs(s.Workspace) || filepath.Clean(s.Workspace) != s.Workspace ||
		s.Project != "" && !ValidProject(s.Project) ||
		len(s.Workspace) > 4096 || strings.ContainsRune(s.Workspace, 0) ||
		err != nil || len(hash) != 32 || strings.ToLower(s.SHA256) != s.SHA256 ||
		len(s.Quote) > 4096 || !utf8.ValidString(s.Quote) || strings.ContainsRune(s.Quote, 0) {
		return fmt.Errorf("%w: exact source reference and bounded original quote required", ErrInvalid)
	}
	return nil
}

type Metadata struct {
	Kind      string     `json:"kind"`
	State     string     `json:"state"`
	Sources   []Source   `json:"sources"`
	Reason    string     `json:"reason"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Profile   bool       `json:"profile,omitempty"`

	V             int             `json:"v,omitempty"`
	Type          string          `json:"type,omitempty"`
	UID           string          `json:"uid,omitempty"`
	Project       string          `json:"project,omitempty"`
	Detail        string          `json:"detail,omitempty"`
	Count         *AgreementCount `json:"count,omitempty"`
	Supersedes    []string        `json:"supersedes,omitempty"`
	ReviewDueAt   *time.Time      `json:"review_due_at,omitempty"`
	ExpiryUnknown bool            `json:"expiry_unknown,omitempty"`
	Forgotten     bool            `json:"forgotten,omitempty"`
	Presumption   *Presumption    `json:"presumption,omitempty"`
	Subject       string          `json:"subject,omitempty"`
	Side          string          `json:"side,omitempty"`
	Self          *Self           `json:"self,omitempty"`

	SetAside []Source   `json:"set_aside,omitempty"`
	KeptAt   *time.Time `json:"kept_at,omitempty"`
}

func (m *Metadata) Validate() error {
	if m == nil {
		return nil
	}
	if m.Kind != "explicit" && m.Kind != "inferred" && m.Kind != "observed" ||
		m.State != "active" && m.State != "unresolved" && m.State != "held" ||
		len(m.Sources) == 0 && (m.Presumption == nil || m.State != "held") || len(m.Sources) > 8 ||
		len(m.Reason) > 2048 || strings.TrimSpace(m.Reason) == "" ||
		!utf8.ValidString(m.Reason) || strings.ContainsRune(m.Reason, 0) ||
		m.ExpiresAt != nil && m.ExpiresAt.IsZero() {
		return fmt.Errorf("%w: invalid memory classification, state, sources or reason", ErrInvalid)
	}
	seen := map[Source]bool{}
	for _, source := range m.Sources {
		if err := source.Validate(); err != nil {
			return err
		}
		if seen[source] {
			return fmt.Errorf("%w: repeated memory source", ErrInvalid)
		}
		seen[source] = true
	}
	return m.validateShape()
}

func (m *Metadata) Clone() *Metadata { return m.clone() }

func (m *Metadata) clone() *Metadata {
	if m == nil {
		return nil
	}
	copy := *m
	copy.Sources, copy.SetAside = slices.Clone(m.Sources), slices.Clone(m.SetAside)
	if m.ExpiresAt != nil {
		expires := *m.ExpiresAt
		copy.ExpiresAt = &expires
	}
	m.cloneTyped(&copy)
	return &copy
}

type Exclusion struct {
	Key
	Revision uint64 `json:"revision"`
	Reason   string `json:"reason"`
}

func (e Entry) RecallReason(at time.Time) string {
	switch {
	case e.Retracted:
		return "retracted"
	case e.Metadata == nil:
		return ""
	case e.Metadata.ExpiresAt != nil && !at.Before(*e.Metadata.ExpiresAt):
		return "expired"
	case e.Metadata.State == "unresolved":
		return "unresolved"
	case e.Metadata.State == "held":
		return "held"
	default:
		return ""
	}
}

func (r *Record) UnmarshalJSON(data []byte) error {
	var variants map[string]json.RawMessage
	if err := json.Unmarshal(data, &variants); err != nil {
		return err
	}
	if value, present := variants["applicability"]; present {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("%w: null applicability record", ErrInvalid)
		}
		keys := json.NewDecoder(bytes.NewReader(data))
		if err := proposalKeys(keys); err != nil {
			return fmt.Errorf("%w: applicability record keys: %v", ErrInvalid, err)
		}
		var wire struct {
			Revision      uint64               `json:"revision"`
			Time          time.Time            `json:"time"`
			Applicability *ApplicabilityRecord `json:"applicability"`
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&wire); err != nil {
			return fmt.Errorf("%w: applicability record: %v", ErrInvalid, err)
		}
		*r = Record{Revision: wire.Revision, Time: wire.Time, Applicability: wire.Applicability,
			raw: append(json.RawMessage(nil), data...)}
		return nil
	}
	type fields Record
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*r = Record(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r Record) MarshalJSON() ([]byte, error) {
	if len(r.raw) != 0 {
		return r.raw, nil
	}
	if r.Applicability != nil {
		return json.Marshal(struct {
			Revision      uint64               `json:"revision"`
			Time          time.Time            `json:"time"`
			Applicability *ApplicabilityRecord `json:"applicability"`
		}{r.Revision, r.Time, r.Applicability})
	}
	if r.Control != nil {
		return json.Marshal(struct {
			Revision uint64         `json:"revision"`
			Time     time.Time      `json:"time"`
			Control  *ControlRecord `json:"control"`
		}{r.Revision, r.Time, r.Control})
	}
	type fields Record
	return json.Marshal(fields(r))
}

func (r Record) clone() Record {
	r.Change.Metadata = r.Change.Metadata.clone()
	r.Control = r.Control.clone()
	r.Applicability = r.Applicability.clone()
	r.raw = append(json.RawMessage(nil), r.raw...)
	return r
}
