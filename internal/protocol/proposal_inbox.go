package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	ProposalRecorded = "recorded"
	ProposalInReport = "in_report"
	ProposalChosen   = "chosen"
	ProposalLeft     = "left"
)

var proposalKey = regexp.MustCompile(`^p[0-9a-f]{24}$`)

func ValidateProposalKey(key string) error {
	if !proposalKey.MatchString(key) {
		return fmt.Errorf("%w: invalid proposal key %q", ErrInvalid, key)
	}
	return nil
}

func proposalState(state string) bool {
	return state == ProposalRecorded || state == ProposalInReport || state == ProposalChosen || state == ProposalLeft
}

type ProposalSource struct {
	RunID    string `json:"run_id"`
	Sequence uint64 `json:"sequence"`
	SHA256   string `json:"sha256"`
	ItemID   string `json:"item_id"`
}

type ProposalInboxEntry struct {
	Key       string           `json:"key"`
	Title     string           `json:"title"`
	Content   string           `json:"content"`
	Rationale string           `json:"rationale"`
	Count     int              `json:"count"`
	FirstSeen time.Time        `json:"first_seen"`
	LastSeen  time.Time        `json:"last_seen"`
	Sources   []ProposalSource `json:"sources"`
	State     string           `json:"state"`
}

type ProposalInbox struct {
	Workspace string               `json:"workspace"`
	Entries   []ProposalInboxEntry `json:"entries"`
	raw       json.RawMessage
}

func (b *ProposalInbox) UnmarshalJSON(data []byte) error {
	type fields ProposalInbox
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if !filepath.IsAbs(value.Workspace) || value.Entries == nil {
		return fmt.Errorf("%w: invalid proposal inbox", ErrProtocol)
	}
	keys := map[string]bool{}
	for _, entry := range value.Entries {
		if ValidateProposalKey(entry.Key) != nil || keys[entry.Key] || !proposalState(entry.State) ||
			strings.TrimSpace(entry.Title) == "" || entry.Count < 1 || len(entry.Sources) == 0 ||
			entry.LastSeen.Before(entry.FirstSeen) {
			return fmt.Errorf("%w: invalid proposal inbox entry", ErrProtocol)
		}
		for _, source := range entry.Sources {
			if ValidateID(source.RunID) != nil || source.Sequence == 0 || !GoalDigest(source.SHA256) || ValidateID(source.ItemID) != nil {
				return fmt.Errorf("%w: invalid proposal inbox source", ErrProtocol)
			}
		}
		keys[entry.Key] = true
	}
	*b = ProposalInbox(value)
	b.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (b ProposalInbox) MarshalJSON() ([]byte, error) {
	if len(b.raw) == 0 {
		type fields ProposalInbox
		return json.Marshal(fields(b))
	}
	return b.raw, nil
}

func (b ProposalInbox) Recorded() []ProposalInboxEntry {
	var recorded []ProposalInboxEntry
	for _, entry := range b.Entries {
		if entry.State == ProposalRecorded {
			recorded = append(recorded, entry)
		}
	}
	return recorded
}

type ProposalStateChange struct {
	Workspace string `json:"workspace"`
	Key       string `json:"key"`
	From      string `json:"from"`
	To        string `json:"to"`
	RequestID string `json:"request_id"`
}

func NewProposalStateChange(workspace, key, from, to string) ProposalStateChange {
	sum := sha256.Sum256([]byte(strings.Join([]string{"biv-proposal-state", workspace, key, from, to}, "\x00")))
	return ProposalStateChange{Workspace: workspace, Key: key, From: from, To: to, RequestID: fmt.Sprintf("proposal_state_%x", sum)}
}

func (c ProposalStateChange) Validate() error {
	if !filepath.IsAbs(c.Workspace) || filepath.Clean(c.Workspace) != c.Workspace || ValidateProposalKey(c.Key) != nil ||
		!proposalState(c.From) || !proposalState(c.To) || c.To == ProposalRecorded || ValidateID(c.RequestID) != nil {
		return fmt.Errorf("%w: invalid proposal state change", ErrInvalid)
	}
	return nil
}

type ProposalStateReceipt struct {
	Workspace string    `json:"workspace"`
	Key       string    `json:"key"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	RequestID string    `json:"request_id"`
	Revision  uint64    `json:"revision"`
	ChangedAt time.Time `json:"changed_at"`
}

func InboxLine(entries []ProposalInboxEntry) string {
	if len(entries) == 0 {
		return ""
	}
	top := slices.Clone(entries)
	slices.SortStableFunc(top, func(a, b ProposalInboxEntry) int { return b.Count - a.Count })
	parts := []string{fmt.Sprintf("ideas inbox: %d new", len(entries))}
	for _, entry := range top[:min(3, len(top))] {
		title := strings.TrimSpace(entry.Title)
		if entry.Count > 1 {
			title += fmt.Sprintf(" ×%d", entry.Count)
		}
		parts = append(parts, title)
	}
	return strings.Join(parts, " · ")
}

type GoalInbox struct {
	Line    string               `json:"line,omitempty"`
	Entries []ProposalInboxEntry `json:"entries,omitempty"`
	Error   string               `json:"error,omitempty"`
}
