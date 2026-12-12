package protocol

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type MemoryKey struct {
	Scope     string `json:"scope"`
	Workspace string `json:"workspace,omitempty"`
	ID        string `json:"id"`
}

func (k MemoryKey) Validate() error {
	if ValidateID(k.ID) != nil || k.Scope != "user" && k.Scope != "workspace" ||
		k.Scope == "user" && k.Workspace != "" || k.Scope == "workspace" && (!filepath.IsAbs(k.Workspace) || filepath.Clean(k.Workspace) != k.Workspace || strings.ContainsRune(k.Workspace, 0)) {
		return fmt.Errorf("%w: invalid memory identity or scope", ErrInvalid)
	}
	return nil
}

type MemorySource struct {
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
}

var MemoryEvidence = []string{"owner", "receipt", "failure", "verdict"}

func (s MemorySource) Validate() error {
	run := s.RunID != "" && ValidateID(s.RunID) == nil && s.Sequence > 0 && s.IntentID == "" && s.Revision == 0 && s.GoalID == "" && s.Note == 0
	intent := s.IntentID != "" && ValidateID(s.IntentID) == nil && s.Revision > 0 && s.RunID == "" && s.Sequence == 0 && s.GoalID == "" && s.Note == 0
	note := s.GoalID != "" && ValidateID(s.GoalID) == nil && s.Note > 0 && s.RunID == "" && s.Sequence == 0 && s.IntentID == "" && s.Revision == 0
	span := s.Start == 0 && s.End == 0 || s.Start >= 0 && s.Start < s.End && s.Quote != ""
	if !run && !intent && !note || !span || s.Speaker != "" && !slices.Contains(MemorySpeakers, s.Speaker) ||
		s.Evidence != "" && !slices.Contains(MemoryEvidence, s.Evidence) ||
		!filepath.IsAbs(s.Workspace) || filepath.Clean(s.Workspace) != s.Workspace ||
		!GoalDigest(s.SHA256) || len(s.Quote) > 4096 || !utf8.ValidString(s.Quote) || strings.ContainsRune(s.Quote, 0) {
		return fmt.Errorf("%w: invalid original memory source", ErrInvalid)
	}
	return nil
}

type MemoryMetadata struct {
	Kind      string         `json:"kind"`
	State     string         `json:"state"`
	Sources   []MemorySource `json:"sources"`
	Reason    string         `json:"reason"`
	ExpiresAt *time.Time     `json:"expires_at,omitempty"`
	Profile   bool           `json:"profile,omitempty"`

	V             int                   `json:"v,omitempty"`
	Type          string                `json:"type,omitempty"`
	UID           string                `json:"uid,omitempty"`
	Project       string                `json:"project,omitempty"`
	Detail        string                `json:"detail,omitempty"`
	Count         *MemoryAgreementCount `json:"count,omitempty"`
	Supersedes    []string              `json:"supersedes,omitempty"`
	ReviewDueAt   *time.Time            `json:"review_due_at,omitempty"`
	ExpiryUnknown bool                  `json:"expiry_unknown,omitempty"`
	Forgotten     bool                  `json:"forgotten,omitempty"`
	Subject       string                `json:"subject,omitempty"`
	Side          string                `json:"side,omitempty"`
	Self          *MemorySelf           `json:"self,omitempty"`
}

func (m *MemoryMetadata) Typed() bool { return m != nil && m.V > 0 }

func (m *MemoryMetadata) Validate() error {
	if m == nil {
		return nil
	}
	if m.V < 0 || m.V == 0 && (m.Type != "" || m.UID != "" || m.Project != "" || m.Detail != "" || m.Count != nil ||
		m.Supersedes != nil || m.ReviewDueAt != nil || m.ExpiryUnknown || m.Forgotten || m.State == "held") ||
		m.V == MemoryTypedVersion && m.Type != MemoryMarkType && !slices.Contains(MemoryTypes, m.Type) ||
		(m.Subject == "") != (m.Side == "") || m.Side != "" && m.Side != SelfSustain && m.Side != SelfImprove ||
		m.Subject != "" && m.Type != "lesson" || m.Self != nil && m.Subject == "" {
		return fmt.Errorf("%w: invalid typed memory fields", ErrInvalid)
	}
	if m.Kind != "explicit" && m.Kind != "inferred" && m.Kind != "observed" ||
		m.State != "active" && m.State != "unresolved" && m.State != "held" ||
		len(m.Sources) < 1 || len(m.Sources) > 8 || strings.TrimSpace(m.Reason) == "" || len(m.Reason) > 2048 ||
		!utf8.ValidString(m.Reason) || strings.ContainsRune(m.Reason, 0) || m.ExpiresAt != nil && m.ExpiresAt.IsZero() {
		return fmt.Errorf("%w: invalid memory metadata", ErrInvalid)
	}
	seen := map[MemorySource]bool{}
	for _, source := range m.Sources {
		if err := source.Validate(); err != nil {
			return err
		}
		if m.V == 0 && (source.Speaker != "" || source.End != 0 || source.GoalID != "") {
			return fmt.Errorf("%w: typed source fields require a typed record", ErrInvalid)
		}
		if seen[source] {
			return fmt.Errorf("%w: repeated memory source", ErrInvalid)
		}
		seen[source] = true
	}
	return nil
}

type MemoryChange struct {
	MemoryKey
	RequestID        string          `json:"request_id"`
	ExpectedRevision uint64          `json:"expected_revision"`
	Content          string          `json:"content,omitempty"`
	Retract          bool            `json:"retract,omitempty"`
	Metadata         *MemoryMetadata `json:"metadata,omitempty"`
}

func (c MemoryChange) Validate() error {
	if c.MemoryKey.Validate() != nil || ValidateID(c.RequestID) != nil || len(c.Content) > 64<<10 ||
		!utf8.ValidString(c.Content) || strings.ContainsRune(c.Content, 0) || c.Retract && c.Content != "" ||
		!c.Retract && strings.TrimSpace(c.Content) == "" {
		return fmt.Errorf("%w: invalid memory change", ErrInvalid)
	}
	if c.Metadata != nil && c.Metadata.Profile && (c.Scope != "user" || c.Metadata.Kind != "explicit") {
		return fmt.Errorf("%w: profile memory must be an explicit user-scoped statement", ErrInvalid)
	}
	return c.Metadata.Validate()
}

type MemoryOrigin struct {
	Kind         string `json:"kind"`
	RunID        string `json:"run_id,omitempty"`
	ToolCallID   string `json:"tool_call_id,omitempty"`
	GoalID       string `json:"goal_id,omitempty"`
	OperationID  string `json:"operation_id,omitempty"`
	PolicySHA256 string `json:"policy_sha256,omitempty"`
}

type MemoryExclusion struct {
	MemoryKey
	Revision uint64 `json:"revision"`
	Reason   string `json:"reason"`
}

type MemoryQuery struct {
	Scope            string
	Workspace        string
	Text             string
	IncludeRetracted bool
	IncludeInactive  bool
	Related          bool
}

func (q MemoryQuery) Validate() error {
	if q.Related && (strings.TrimSpace(q.Text) == "" ||
		len(q.Text) > 4096 || !utf8.ValidString(q.Text) || strings.ContainsRune(q.Text, 0)) {
		return fmt.Errorf("%w: related memory needs a bounded query", ErrInvalid)
	}
	if q.Scope == "all" {
		return (MemoryKey{Scope: "workspace", Workspace: q.Workspace, ID: "query"}).Validate()
	}
	return (MemoryKey{Scope: q.Scope, Workspace: q.Workspace, ID: "query"}).Validate()
}
