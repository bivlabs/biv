package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxContent = 64 << 10
	maxLedger  = 64 << 20
	maxEntries = 1024
)

var (
	ErrInvalid   = errors.New("invalid memory request")
	ErrConflict  = errors.New("memory revision or request conflict")
	ErrLimit     = fmt.Errorf("%w: memory ledger limit reached", ErrConflict)
	ErrNotFound  = errors.New("memory not found")
	ErrClosed    = errors.New("memory store unavailable")
	ErrUncertain = errors.New("memory write outcome is unconfirmed")
	safeID       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
)

type Key struct {
	Scope     string `json:"scope"`
	Workspace string `json:"workspace,omitempty"`
	ID        string `json:"id"`
}

type Origin struct {
	Kind         string `json:"kind"`
	RunID        string `json:"run_id,omitempty"`
	ToolCallID   string `json:"tool_call_id,omitempty"`
	GoalID       string `json:"goal_id,omitempty"`
	OperationID  string `json:"operation_id,omitempty"`
	PolicySHA256 string `json:"policy_sha256,omitempty"`
}

type Change struct {
	Key
	RequestID        string    `json:"request_id"`
	ExpectedRevision uint64    `json:"expected_revision"`
	Content          string    `json:"content,omitempty"`
	Retract          bool      `json:"retract,omitempty"`
	Erase            bool      `json:"erase,omitempty"`
	Metadata         *Metadata `json:"metadata,omitempty"`
	Project          string    `json:"project,omitempty"`
}

type Record struct {
	Revision      uint64               `json:"revision"`
	Change        Change               `json:"change"`
	Origin        Origin               `json:"origin"`
	Time          time.Time            `json:"time"`
	Control       *ControlRecord       `json:"control,omitempty"`
	Applicability *ApplicabilityRecord `json:"applicability,omitempty"`
	Redacted      *Redaction           `json:"redacted,omitempty"`
	raw           json.RawMessage
}

type Entry struct {
	Key
	Revision     uint64    `json:"revision"`
	Content      string    `json:"content"`
	Retracted    bool      `json:"retracted"`
	Erased       bool      `json:"erased,omitempty"`
	Origin       Origin    `json:"origin"`
	UpdatedAt    time.Time `json:"updated_at"`
	Metadata     *Metadata `json:"metadata,omitempty"`
	RecallStatus string    `json:"recall_status,omitempty"`
	SaidDaysAgo  *int      `json:"said_days_ago,omitempty"`
	Presumed     bool      `json:"presumed,omitempty"`
	Outdated     string    `json:"outdated,omitempty"`
	project      string
}

type Query struct {
	Scope            string
	Workspace        string
	Project          string
	Text             string
	IncludeRetracted bool
	IncludeInactive  bool
	IncludeSetAside  bool
	At               time.Time
	Related          bool
}

type Snapshot struct {
	Revision  uint64      `json:"revision"`
	Entries   []Entry     `json:"entries"`
	Excluded  []Exclusion `json:"excluded,omitempty"`
	Selection *Selection  `json:"selection,omitempty"`
	Related   *Selection  `json:"related,omitempty"`
}

func validateScope(scope, workspace string, all bool) error {
	switch scope {
	case "user":
		if workspace == "" {
			return nil
		}
	case "workspace", "all":
		if (scope != "all" || all) && filepath.IsAbs(workspace) &&
			workspace == filepath.Clean(workspace) && !strings.ContainsRune(workspace, 0) {
			return nil
		}
	}
	return fmt.Errorf("%w: select user without a workspace, or workspace with a clean absolute path", ErrInvalid)
}

func (key Key) validate() error {
	if !safeID.MatchString(key.ID) {
		return fmt.Errorf("%w: invalid memory ID", ErrInvalid)
	}
	return validateScope(key.Scope, key.Workspace, false)
}

func validateChange(change Change, origin Origin) error {
	if err := change.Key.validate(); err != nil {
		return err
	}
	if !safeID.MatchString(change.RequestID) || len(change.Content) > MaxContent ||
		!utf8.ValidString(change.Content) || strings.ContainsRune(change.Content, 0) ||
		change.Retract && change.Content != "" || !change.Retract && strings.TrimSpace(change.Content) == "" ||
		change.Erase && !change.Retract {
		return fmt.Errorf("%w: invalid request ID, content or retraction", ErrInvalid)
	}
	if err := change.Metadata.Validate(); err != nil {
		return err
	}
	if change.Project != "" && (change.Scope != "workspace" || !ValidProject(change.Project) || change.Metadata.Typed()) {
		return fmt.Errorf("%w: only an untyped project note carries its copy's project ID", ErrInvalid)
	}
	if change.Metadata != nil && change.Metadata.Profile && (change.Scope != "user" || change.Metadata.Kind != "explicit") {
		return fmt.Errorf("%w: profile memory must be an explicit user-scoped statement", ErrInvalid)
	}
	if change.Metadata.Typed() {
		if origin.Kind != "memory_policy" && origin.Kind != "goal_policy" && origin.Kind != "owner" {
			return fmt.Errorf("%w: typed memory is written only by runtime proposal decisions", ErrInvalid)
		}
		if err := change.Metadata.validateTyped(change.Key, change.Content, change.Retract); err != nil {
			return err
		}
	}
	switch origin.Kind {
	case "operator", "owner":
		if origin.RunID == "" && origin.ToolCallID == "" && origin.GoalID == "" && origin.OperationID == "" && origin.PolicySHA256 == "" {
			return nil
		}
	case "agent":
		if safeID.MatchString(origin.RunID) && origin.ToolCallID != "" && len(origin.ToolCallID) <= 1024 &&
			origin.GoalID == "" && origin.OperationID == "" && origin.PolicySHA256 == "" {
			return nil
		}
	case "memory_policy":
		if safeID.MatchString(origin.RunID) && origin.ToolCallID == "" && origin.GoalID == "" &&
			origin.OperationID == "" && origin.PolicySHA256 == "" {
			return nil
		}
	case "goal_policy":
		if safeID.MatchString(origin.RunID) && safeID.MatchString(origin.GoalID) &&
			safeID.MatchString(origin.OperationID) && origin.ToolCallID == "" &&
			len(origin.PolicySHA256) == 64 && strings.Trim(origin.PolicySHA256, "0123456789abcdef") == "" {
			return nil
		}
	}
	return fmt.Errorf("%w: invalid memory origin", ErrInvalid)
}

func (record Record) entry() Entry {
	return Entry{Key: record.Change.Key, Revision: record.Revision, Content: record.Change.Content,
		Retracted: record.Change.Retract, Erased: record.Change.Erase, Origin: record.Origin, UpdatedAt: record.Time,
		Metadata: record.Change.Metadata.clone(), project: record.Change.Project}
}

type receiptKey struct {
	kind, run, request string
}

func receipt(change Change, origin Origin) receiptKey {
	return receiptKey{origin.Kind, origin.RunID, change.RequestID}
}
