package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

type EventRef struct {
	RunID    string `json:"run_id"`
	Sequence uint64 `json:"sequence"`
	SHA256   string `json:"sha256"`
}

type AnswerSpan struct {
	Text  string `json:"text"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

type RemainingItem struct {
	Text   AnswerSpan `json:"text"`
	Reason AnswerSpan `json:"reason"`
}

type DecisionRef struct {
	Source     string    `json:"source"`
	Ref        EventRef  `json:"ref"`
	Text       string    `json:"text"`
	Start      int       `json:"start"`
	End        int       `json:"end"`
	Field      string    `json:"field"`
	Provenance string    `json:"provenance"`
	Question   *EventRef `json:"question,omitempty"`
	ToolCallID string    `json:"tool_call_id,omitempty"`
	ChoiceID   string    `json:"choice_id,omitempty"`
}

type EvidenceRef struct {
	Ref        EventRef  `json:"ref"`
	ToolCallID string    `json:"tool_call_id"`
	Kind       string    `json:"kind"`
	Outcome    string    `json:"outcome"`
	ExitCode   *int      `json:"exit_code,omitempty"`
	Started    *EventRef `json:"started,omitempty"`
}

type WorkResolution struct {
	Item      PendingRef `json:"item"`
	Statement AnswerSpan `json:"statement"`
}

type ResolutionCheck struct {
	State    string            `json:"state"`
	Blockers []ResolutionBlock `json:"blockers"`
	Repairs  []RepairRef       `json:"repairs"`
	Through  []EventRef        `json:"through"`
}

type ResolutionBlock struct {
	Code string     `json:"code"`
	Refs []EventRef `json:"refs"`
}

type RepairRef struct {
	Kind    string   `json:"kind"`
	Earlier EventRef `json:"earlier"`
	Later   EventRef `json:"later"`
}

type WorkDisposition struct {
	Version    int              `json:"version"`
	Origin     string           `json:"origin"`
	Final      EventRef         `json:"final"`
	Kind       string           `json:"kind"`
	Summary    AnswerSpan       `json:"summary"`
	Reason     *AnswerSpan      `json:"reason,omitempty"`
	Remaining  []RemainingItem  `json:"remaining"`
	Decisions  []DecisionRef    `json:"decisions"`
	Evidence   []EvidenceRef    `json:"evidence"`
	Resolves   *WorkResolution  `json:"resolves,omitempty"`
	Resolution *ResolutionCheck `json:"resolution,omitempty"`
}

func (r EventRef) valid() bool {
	return safeID.MatchString(r.RunID) && r.Sequence > 0 && GoalDigest(r.SHA256)
}

func (r EventRef) before(later EventRef) bool {
	return r.valid() && r.RunID == later.RunID && r.Sequence < later.Sequence
}

func (s AnswerSpan) valid(maxBytes int) bool {
	return len(s.Text) > 0 && len(s.Text) <= maxBytes && s.Start >= 0 && s.End > s.Start &&
		s.End-s.Start == utf8.RuneCountInString(s.Text)
}

func (i RemainingItem) valid() bool { return i.Text.valid(4096) && i.Reason.valid(1024) }

func (d DecisionRef) valid(final EventRef) bool {
	if !d.Ref.before(final) || d.Text == "" || d.Start < 0 || d.End <= d.Start || d.End-d.Start != utf8.RuneCountInString(d.Text) {
		return false
	}
	switch d.Source {
	case "owner_input":
		return d.Field == "text" && d.Provenance == "owner_screen_declaration" && d.Question == nil && d.ToolCallID == "" && d.ChoiceID == ""
	case "question_answer":
		return d.Provenance == "controlling_caller" && d.ToolCallID != "" && d.Question != nil && d.Question.before(d.Ref) &&
			(d.Field == "text" && d.ChoiceID == "" || d.Field == "choice_label" && d.ChoiceID != "")
	default:
		return false
	}
}

func (e EvidenceRef) valid(final EventRef) bool {
	if !e.Ref.valid() || e.Ref.RunID == final.RunID && !e.Ref.before(final) || e.ToolCallID == "" {
		return false
	}
	switch e.Kind {
	case "file_write":
		return e.Started != nil && e.Started.before(e.Ref) && e.ExitCode == nil && (e.Outcome == "applied" || e.Outcome == "not_applied" || e.Outcome == "unknown")
	case "command":
		return e.ExitCode != nil && e.Started == nil && (e.Outcome == "succeeded" && *e.ExitCode == 0 || e.Outcome == "failed" || e.Outcome == "unknown")
	default:
		return false
	}
}

func (w WorkDisposition) valid(audit Event) bool {
	if w.Version != 1 || w.Origin != "model" || !w.Final.valid() || w.Final.RunID != audit.RunID || w.Final.Sequence >= audit.Sequence ||
		!w.Summary.valid(512) || w.Reason != nil && !w.Reason.valid(1024) || len(w.Remaining) > 16 || len(w.Decisions) > 16 || len(w.Evidence) > 32 {
		return false
	}
	switch w.Kind {
	case "completed", "answered":
		if len(w.Remaining) != 0 {
			return false
		}
	case "partial", "deferred", "blocked":
		if len(w.Remaining) == 0 || w.Kind != "partial" && w.Reason == nil {
			return false
		}
	default:
		return false
	}
	for _, i := range w.Remaining {
		if !i.valid() {
			return false
		}
	}
	for _, d := range w.Decisions {
		if !d.valid(w.Final) {
			return false
		}
	}
	for _, e := range w.Evidence {
		if !e.valid(w.Final) {
			return false
		}
	}
	if w.Resolves != nil && (!w.Resolves.Item.valid() || w.Resolves.Item.RunID == audit.RunID || !w.Resolves.Statement.valid(4096)) {
		return false
	}
	return w.Resolution == nil || w.validResolution()
}

func (w WorkDisposition) validResolution() bool {
	r := w.Resolution
	if len(r.Blockers) > 64 || len(r.Repairs) > 64 || len(r.Through) > 128 {
		return false
	}
	switch r.State {
	case "pending":
	case "reported_resolved":
		if len(r.Blockers) != 0 || w.Resolves == nil || (w.Kind != "completed" && w.Kind != "answered") || !slices.Contains(r.Through, w.Final) {
			return false
		}
		for _, e := range w.Evidence {
			if e.Outcome == "failed" || e.Outcome == "unknown" {
				return false
			}
		}
	default:
		return false
	}
	seen := make(map[string]EventRef)
	for _, ref := range r.Through {
		if !ref.valid() || ref.RunID == w.Final.RunID && ref != w.Final || seen[ref.RunID].Sequence != 0 {
			return false
		}
		seen[ref.RunID] = ref
	}
	if r.State == "reported_resolved" && seen[w.Resolves.Item.RunID].Sequence <= w.Resolves.Item.ReceiptSequence {
		return false
	}
	inRange := func(ref EventRef) bool {
		last, ok := seen[ref.RunID]
		if ref.RunID == w.Final.RunID {
			last, ok = w.Final, true
		}
		return ref.valid() && (!ok || ref.Sequence < last.Sequence || ref == last)
	}
	for _, b := range r.Blockers {
		switch b.Code {
		case "evidence_incomplete", "descendant_unsettled", "process_unsettled", "file_effect_unresolved", "external_effect_unresolved", "check_result_unresolved", "purpose_unconfirmed":
		default:
			return false
		}
		for _, ref := range b.Refs {
			if !inRange(ref) {
				return false
			}
		}
	}
	for _, p := range r.Repairs {
		if p.Kind != "file_state" && p.Kind != "check_result" || !inRange(p.Earlier) || !inRange(p.Later) || p.Earlier.RunID == p.Later.RunID && p.Earlier.Sequence >= p.Later.Sequence {
			return false
		}
	}
	return true
}

func DecodeWorkDisposition(event Event) (*WorkDisposition, error) {
	if event.Kind != "completion_audit" {
		return nil, fmt.Errorf("%w: not a completion audit", ErrProtocol)
	}
	a, err := workMember(event.raw, "audit")
	if err != nil || a == nil {
		return nil, fmt.Errorf("%w: missing or ambiguous audit", ErrProtocol)
	}
	raw, err := workMember(a, "work_disposition")
	if err != nil {
		return nil, fmt.Errorf("%w: ambiguous work disposition", ErrProtocol)
	}
	if raw == nil {
		return nil, nil
	}
	var w WorkDisposition
	if err := decodeWorkWire(raw, &w); err != nil {
		return nil, fmt.Errorf("%w: work disposition: %v", ErrProtocol, err)
	}
	if !w.valid(event) {
		return nil, fmt.Errorf("%w: invalid work disposition", ErrProtocol)
	}
	return &w, nil
}

func (w *WorkDisposition) ValidateFinal(final Event, request *WorkDispositionRequest) error {
	if w == nil || request == nil || !request.valid() || w.Final.RunID != final.RunID || w.Final.Sequence != final.Sequence ||
		final.Kind != "message" || w.Final.SHA256 != fmt.Sprintf("%x", sha256.Sum256(final.raw)) ||
		w.Resolution != nil && request.Resume == nil || w.Resolves != nil && (request.Resume == nil || *request.Resume != w.Resolves.Item) {
		return fmt.Errorf("%w: disposition does not bind this request and final message", ErrProtocol)
	}
	var record struct {
		Redaction json.RawMessage `json:"redaction"`
		Message   struct {
			Role       string            `json:"role"`
			Content    string            `json:"content"`
			ToolCallID string            `json:"tool_call_id"`
			ToolCalls  []json.RawMessage `json:"tool_calls"`
		} `json:"message"`
	}
	if err := json.Unmarshal(final.raw, &record); err != nil || len(record.Redaction) != 0 || record.Message.Role != "assistant" || record.Message.ToolCallID != "" || len(record.Message.ToolCalls) > 0 {
		return fmt.Errorf("%w: final must be an assistant answer", ErrProtocol)
	}
	answer := record.Message.Content
	matches := func(s AnswerSpan) bool {
		index := strings.Index(answer, s.Text)
		return index >= 0 && s.Text != "" && strings.LastIndex(answer, s.Text) == index &&
			utf8.RuneCountInString(answer[:index]) == s.Start && s.End-s.Start == utf8.RuneCountInString(s.Text)
	}
	if !matches(w.Summary) || w.Reason != nil && !matches(*w.Reason) || w.Resolves != nil && !matches(w.Resolves.Statement) {
		return fmt.Errorf("%w: disposition span differs from final answer", ErrProtocol)
	}
	for _, item := range w.Remaining {
		if !matches(item.Text) || !matches(item.Reason) {
			return fmt.Errorf("%w: remaining item differs from final answer", ErrProtocol)
		}
	}
	return nil
}
