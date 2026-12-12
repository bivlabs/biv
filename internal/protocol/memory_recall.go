package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type MemoryGateGraph struct {
	GraphID string `json:"graph_id"`
	State   string `json:"state"`
}

func DecodeMemoryGateGraph(event Event) (MemoryGateGraph, error) {
	var fields struct {
		Progress *MemoryGateGraph `json:"graph_progress"`
	}
	if err := json.Unmarshal(event.raw, &fields); err != nil {
		return MemoryGateGraph{}, err
	}
	p := fields.Progress
	if event.Kind != "memory_gate" || p == nil || ValidateID(p.GraphID) != nil || !graphState(p.State) {
		return MemoryGateGraph{}, fmt.Errorf("%w: memory gate names no graph", ErrProtocol)
	}
	return *p, nil
}

const (
	GatePlanAgreement = "plan_agreement"
	GateOwnerNote     = "owner_note"
)

const (
	GateDetourReturn     = "detour_return"
	GateScopeCheck       = "scope_check"
	GateIntentComparison = "intent_comparison"
)

var gatePoints = []string{"session_start", "intent_definition", GatePlanAgreement, GateScopeCheck, GateDetourReturn,
	"after_compaction", GateOwnerNote, GateIntentComparison, "acceptance"}

type RunMemoryGate struct {
	Point string `json:"point"`
}

func (g *RunMemoryGate) validate(scope string) error {
	if g == nil {
		return nil
	}
	if g.Point != GatePlanAgreement && g.Point != GateDetourReturn && g.Point != GateScopeCheck && g.Point != GateIntentComparison || scope == "" {
		return fmt.Errorf("%w: memory_gate names plan_agreement, detour_return, scope_check or intent_comparison on a run with a memory scope", ErrInvalid)
	}
	return nil
}

const MemoryGateMaxBytes = 48 << 10

type MemoryGateRequest struct {
	Point       string `json:"point"`
	Workspace   string `json:"workspace"`
	MemoryScope string `json:"memory_scope"`
	GoalID      string `json:"goal_id,omitempty"`
	RunID       string `json:"run_id,omitempty"`
}

func (r MemoryGateRequest) Validate() error {
	if !slices.Contains(gatePoints, r.Point) || r.MemoryScope != "user" && r.MemoryScope != "workspace" && r.MemoryScope != "all" ||
		!filepath.IsAbs(r.Workspace) || filepath.Clean(r.Workspace) != r.Workspace || strings.ContainsRune(r.Workspace, 0) ||
		r.GoalID != "" && ValidateID(r.GoalID) != nil || r.RunID != "" && ValidateID(r.RunID) != nil {
		return fmt.Errorf("%w: a gate needs a known point, a memory scope and a clean absolute workspace", ErrInvalid)
	}
	return nil
}

type MemoryGateIntent struct {
	IntentReference
	InPrefix  bool `json:"in_prefix"`
	Truncated bool `json:"original_truncated,omitempty"`
}

type MemoryGateRecord struct {
	MemoryKey
	Revision uint64 `json:"revision"`
	InPrefix bool   `json:"in_prefix,omitempty"`
}

type MemoryGate struct {
	Point          string             `json:"point"`
	Text           string             `json:"text"`
	SHA256         string             `json:"sha256"`
	Bytes          int                `json:"bytes"`
	TaskIntent     *MemoryGateIntent  `json:"task_intent,omitempty"`
	ProjectIntents []MemoryGateRecord `json:"project_intents"`
	Boundaries     []MemoryGateRecord `json:"boundaries"`
	LeftOut        []MemoryExclusion  `json:"left_out,omitempty"`
	NewerWordWins  bool               `json:"newer_word_wins,omitempty"`
	raw            json.RawMessage
}

func (g *MemoryGate) UnmarshalJSON(data []byte) error {
	type fields MemoryGate
	var decoded fields
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("%w: memory gate: %w", ErrProtocol, err)
	}
	*g = MemoryGate(decoded)
	g.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (g MemoryGate) MarshalJSON() ([]byte, error) {
	if len(g.raw) != 0 {
		return g.raw, nil
	}
	type fields MemoryGate
	return json.Marshal(fields(g))
}

func (g MemoryGate) Check(point string) error {
	if g.Point != point || g.Bytes != len(g.Text) || len(g.Text) > MemoryGateMaxBytes || !utf8.ValidString(g.Text) ||
		g.Text != "" && g.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(g.Text))) {
		return fmt.Errorf("%w: memory gate reply differs from its point or text", ErrProtocol)
	}
	return nil
}

type ConversationQuery struct {
	Scope     string
	Workspace string
	Query     string
	SessionID string
	Limit     int
}

func (q ConversationQuery) Validate() error {
	if q.Scope != "workspace" && q.Scope != "all" || !filepath.IsAbs(q.Workspace) || filepath.Clean(q.Workspace) != q.Workspace ||
		strings.TrimSpace(q.Query) == "" || len(q.Query) > 512 || !utf8.ValidString(q.Query) || strings.ContainsRune(q.Query, 0) ||
		q.SessionID != "" && ValidateID(q.SessionID) != nil || q.Limit < 0 || q.Limit > 20 {
		return fmt.Errorf("%w: a conversation search needs workspace or all scope, a clean workspace, a query of at most 512 bytes and a limit of 0 to 20", ErrInvalid)
	}
	return nil
}

type ConversationMatch struct {
	RunID            string    `json:"run_id"`
	SessionID        string    `json:"session_id"`
	State            State     `json:"state"`
	Sequence         uint64    `json:"sequence"`
	Time             time.Time `json:"time"`
	Role             string    `json:"role"`
	SHA256           string    `json:"sha256"`
	Excerpt          string    `json:"excerpt"`
	ExcerptTruncated bool      `json:"excerpt_truncated"`
}

type ConversationSearch struct {
	Matches       []ConversationMatch `json:"matches"`
	Complete      bool                `json:"complete"`
	ScannedEvents int                 `json:"scanned_events"`
	raw           json.RawMessage
}

func (s *ConversationSearch) UnmarshalJSON(data []byte) error {
	type fields ConversationSearch
	var decoded fields
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("%w: conversation search: %w", ErrProtocol, err)
	}
	*s = ConversationSearch(decoded)
	s.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (s ConversationSearch) MarshalJSON() ([]byte, error) {
	if len(s.raw) != 0 {
		return s.raw, nil
	}
	type fields ConversationSearch
	return json.Marshal(fields(s))
}

func (s ConversationSearch) Check(q ConversationQuery) error {
	limit := q.Limit
	if limit == 0 {
		limit = 12
	}
	if len(s.Matches) > limit || s.ScannedEvents < 0 {
		return fmt.Errorf("%w: conversation search returned more than its limit", ErrProtocol)
	}
	for _, m := range s.Matches {
		if ValidateID(m.RunID) != nil || ValidateID(m.SessionID) != nil || q.SessionID != "" && m.SessionID != q.SessionID ||
			m.Sequence == 0 || m.Role != "user" && m.Role != "assistant" || !GoalDigest(m.SHA256) ||
			!utf8.ValidString(m.Excerpt) || utf8.RuneCountInString(m.Excerpt) > 512 {
			return fmt.Errorf("%w: conversation match is not an exact bounded original message", ErrProtocol)
		}
	}
	return nil
}

type MemoryBundleSource struct {
	RunID    string `json:"run_id"`
	Sequence uint64 `json:"sequence"`
}

type MemoryBundleEntry struct {
	MemoryKey
	Revision uint64 `json:"revision"`
	Type     string `json:"type"`
}

type MemoryBundleBudget struct {
	Group   string `json:"group"`
	Limit   int    `json:"limit"`
	Bytes   int    `json:"bytes"`
	Loaded  int    `json:"loaded"`
	LeftOut int    `json:"left_out"`
}

type MemoryBundle struct {
	Point               string               `json:"point"`
	From                *MemoryBundleSource  `json:"from,omitempty"`
	Scope               string               `json:"scope"`
	Types               []string             `json:"types"`
	Caller              string               `json:"caller"`
	Revision            uint64               `json:"revision"`
	SHA256              string               `json:"sha256"`
	Bytes               int                  `json:"bytes"`
	Entries             []MemoryBundleEntry  `json:"entries"`
	Budgets             []MemoryBundleBudget `json:"budgets"`
	Overflow            []MemoryExclusion    `json:"overflow,omitempty"`
	ConsolidationNeeded bool                 `json:"consolidation_needed,omitempty"`
	Excluded            []MemoryExclusion    `json:"excluded,omitempty"`
}

func (e Event) MemoryBundle() (*MemoryBundle, error) {
	if e.Kind != "memory_bundle" {
		return nil, nil
	}
	var body struct {
		Bundle *MemoryBundle `json:"bundle"`
	}
	if err := json.Unmarshal(e.raw, &body); err != nil || body.Bundle == nil {
		return nil, fmt.Errorf("%w: memory_bundle event without its bundle", ErrProtocol)
	}
	return body.Bundle, nil
}
