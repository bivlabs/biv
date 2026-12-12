package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/provider"
)

type Proposal struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Detail    string `json:"detail"`
	Rationale string `json:"rationale"`
}

type ProposalReport struct {
	RequestID      string            `json:"request_id"`
	Intent         intents.Reference `json:"intent,omitzero"`
	NoIntent       bool              `json:"no_intent,omitempty"`
	SourceSequence uint64            `json:"source_sequence"`
	SourceSHA256   string            `json:"source_sha256"`
	Items          []Proposal        `json:"items"`
}

func (r ProposalReport) Validate() error {
	sum, err := hex.DecodeString(r.SourceSHA256)
	pinned := r.Intent != intents.Reference{}
	if !safeID.MatchString(r.RequestID) || pinned && (r.Intent.Validate() != nil || r.NoIntent) || r.SourceSequence == 0 ||
		err != nil || len(sum) != sha256.Size || strings.ToLower(r.SourceSHA256) != r.SourceSHA256 ||
		len(r.Items) < 1 || len(r.Items) > 16 {
		return fmt.Errorf("%w: invalid proposal report identity, source or item count", ErrInvalid)
	}
	seen := make(map[string]bool)
	for _, item := range r.Items {
		if !safeID.MatchString(item.ID) || seen[item.ID] || strings.TrimSpace(item.Title) == "" ||
			len(item.Title) > 256 || strings.IndexFunc(item.Title, unicode.IsControl) >= 0 ||
			!utf8.ValidString(item.Title) {
			return fmt.Errorf("%w: proposal IDs must be unique and titles single-line", ErrInvalid)
		}
		for _, text := range []string{item.Detail, item.Rationale} {
			if strings.TrimSpace(text) == "" || len(text) > 4096 || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
				return fmt.Errorf("%w: proposal detail and rationale must be bounded text", ErrInvalid)
			}
		}
		seen[item.ID] = true
	}
	return nil
}

func (e *Engine) ProposalReports(ctx context.Context, id RunID) ([]Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	active, ok := e.runs[id]
	if !ok {
		return nil, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	result := []Event{}
	for _, sequence := range j.index.selected["proposal"] {
		event, err := j.eventLocked(sequence)
		if err != nil {
			return nil, err
		}
		if event.Kind == "proposal_recorded" && event.Proposal != nil {
			result = append(result, event)
		}
	}
	return result, nil
}

func (e *Engine) RecordProposals(ctx context.Context, id RunID, input ProposalReport) (Event, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	if err := input.Validate(); err != nil {
		return Event{}, err
	}
	input.Items = append([]Proposal(nil), input.Items...)
	input.NoIntent = input.Intent == intents.Reference{}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Event{}, ErrClosed
	}
	active, ok := e.runs[id]
	if !ok {
		return Event{}, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	run := j.run
	sequence := j.index.first("proposal", input.RequestID)
	sourceSequence := j.index.first("proposal_source", strconv.FormatUint(input.SourceSequence, 10))
	if sourceSequence != 0 && (sequence == 0 || sourceSequence < sequence) {
		return Event{}, fmt.Errorf("%w: source already has a proposal report", ErrConflict)
	}
	if sequence != 0 {
		event, err := j.eventLocked(sequence)
		if err != nil {
			return Event{}, err
		}
		if !reflect.DeepEqual(*event.Proposal, input) {
			return Event{}, fmt.Errorf("%w: proposal request ID reused with different content", ErrConflict)
		}
		return event, nil
	}
	if run.State == Running {
		return Event{}, fmt.Errorf("%w: proposal reports require an ended source run", ErrConflict)
	}
	if run.Request.Intent == nil && !input.NoIntent || run.Request.Intent != nil && *run.Request.Intent != input.Intent {
		return Event{}, fmt.Errorf("%w: proposal belongs to a different admitted intent", ErrConflict)
	}
	if j.index.proposalCount >= 32 || input.SourceSequence > run.Sequence {
		return Event{}, fmt.Errorf("%w: proposal report limit or missing source event", ErrInvalid)
	}
	source, err := j.eventLocked(input.SourceSequence)
	if err != nil {
		return Event{}, err
	}
	if source.Kind != "message" || source.Message == nil ||
		source.Message.Role != provider.Assistant || len(source.Message.ToolCalls) != 0 {
		return Event{}, fmt.Errorf("%w: proposal source must be an assistant text event", ErrInvalid)
	}
	data, err := json.Marshal(source)
	if err != nil {
		return Event{}, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != input.SourceSHA256 {
		return Event{}, fmt.Errorf("%w: proposal source digest changed", ErrConflict)
	}
	return j.appendLocked(Event{Kind: "proposal_recorded", Proposal: &input})
}
