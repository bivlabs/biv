package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/sessions"
	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

type ProposalState string

const (
	ProposalRecorded ProposalState = "recorded"
	ProposalInReport ProposalState = "in_report"
	ProposalChosen   ProposalState = "chosen"
	ProposalLeft     ProposalState = "left"
)

var proposalKey = regexp.MustCompile(`^p[0-9a-f]{24}$`)

func proposalStateRank(state ProposalState) int {
	switch state {
	case ProposalInReport:
		return 1
	case ProposalChosen, ProposalLeft:
		return 2
	}
	return 0
}

func proposalTransitionAllowed(from, to ProposalState) bool {
	switch from {
	case ProposalRecorded:
		return to == ProposalInReport || to == ProposalChosen || to == ProposalLeft
	case ProposalInReport:
		return to == ProposalChosen || to == ProposalLeft
	}
	return false
}

type ProposalSource struct {
	RunID    RunID  `json:"run_id"`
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
	State     ProposalState    `json:"state"`
}

type ProposalInbox struct {
	Workspace string               `json:"workspace"`
	Entries   []ProposalInboxEntry `json:"entries"`
}

type ProposalStateChange struct {
	Workspace string        `json:"workspace"`
	Key       string        `json:"key"`
	From      ProposalState `json:"from"`
	To        ProposalState `json:"to"`
	RequestID string        `json:"request_id"`
}

type ProposalStateReceipt struct {
	ProposalStateChange
	Revision  uint64    `json:"revision"`
	ChangedAt time.Time `json:"changed_at"`
}

type proposalStateRecord struct {
	Version int                  `json:"version"`
	Receipt ProposalStateReceipt `json:"receipt"`
	Digest  string               `json:"digest"`
}

func (c ProposalStateChange) Validate() error {
	if !sessions.ValidLabelWorkspace(c.Workspace) || !proposalKey.MatchString(c.Key) || !safeID.MatchString(c.RequestID) {
		return fmt.Errorf("%w: a proposal state change needs a workspace, an inbox key and a request ID", ErrInvalid)
	}
	if !proposalTransitionAllowed(c.From, c.To) {
		return fmt.Errorf("%w: proposal state cannot move from %q to %q", ErrInvalid, c.From, c.To)
	}
	return nil
}

type proposalCandidate struct {
	time       time.Time
	index      int
	source     ProposalSource
	item       Proposal
	title      string
	words      map[string]bool
	titleWords map[string]bool
}

var proposalFillerWords = map[string]bool{"add": true, "create": true, "make": true, "build": true,
	"write": true, "use": true, "new": true, "the": true, "and": true, "for": true, "with": true,
	"that": true, "this": true, "from": true, "into": true, "a": true}

func proposalTitleWords(title string) map[string]bool {
	words := proposalWords(title)
	for word := range words {
		if proposalFillerWords[word] {
			delete(words, word)
		}
	}
	return words
}

func normalizedProposalTitle(title string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(title) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func proposalWords(text string) map[string]bool {
	words := map[string]bool{}
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if utf8.RuneCountInString(word) >= 3 {
			words[word] = true
		}
	}
	return words
}

func (a proposalCandidate) matches(b proposalCandidate) bool {
	if a.title != "" && a.title == b.title {
		return true
	}
	shared := 0
	for word := range a.words {
		if b.words[word] {
			shared++
		}
	}
	union := len(a.words) + len(b.words) - shared
	if union > 0 && 10*shared >= 7*union {
		return true
	}
	small, large := a.titleWords, b.titleWords
	if len(small) > len(large) {
		small, large = large, small
	}
	if len(small) < 2 {
		return false
	}
	for word := range small {
		if !large[word] {
			return false
		}
	}
	return true
}

func groupProposals(candidates []proposalCandidate) [][]proposalCandidate {
	var groups [][]proposalCandidate
	for _, candidate := range candidates {
		joined := false
		for g := range groups {
			for _, member := range groups[g] {
				if candidate.matches(member) {
					groups[g] = append(groups[g], candidate)
					joined = true
					break
				}
			}
			if joined {
				break
			}
		}
		if !joined {
			groups = append(groups, []proposalCandidate{candidate})
		}
	}
	return groups
}

func proposalGroupKey(first ProposalSource) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%s", first.RunID, first.Sequence, first.ItemID)))
	return fmt.Sprintf("p%x", sum[:12])
}

func (e *Engine) proposalCandidatesLocked(workspace string) ([]proposalCandidate, error) {
	var result []proposalCandidate
	for id, active := range e.runs {
		err := func() error {
			j := active.journal
			j.mu.Lock()
			defer j.mu.Unlock()
			if j.run.Request.Workspace != workspace {
				return nil
			}
			for _, sequence := range j.index.selected["proposal"] {
				event, err := j.eventLocked(sequence)
				if err != nil {
					return err
				}
				if event.Kind != "proposal_recorded" || event.Proposal == nil {
					continue
				}
				data, err := json.Marshal(event)
				if err != nil {
					return err
				}
				digest := fmt.Sprintf("%x", sha256.Sum256(data))
				for index, item := range event.Proposal.Items {
					result = append(result, proposalCandidate{time: event.Time, index: index,
						source: ProposalSource{RunID: id, Sequence: event.Sequence, SHA256: digest, ItemID: item.ID},
						item:   item, title: normalizedProposalTitle(item.Title),
						words: proposalWords(item.Title + " " + item.Detail), titleWords: proposalTitleWords(item.Title)})
				}
			}
			return nil
		}()
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(result, func(a, b int) bool {
		x, y := result[a], result[b]
		switch {
		case !x.time.Equal(y.time):
			return x.time.Before(y.time)
		case x.source.RunID != y.source.RunID:
			return x.source.RunID < y.source.RunID
		case x.source.Sequence != y.source.Sequence:
			return x.source.Sequence < y.source.Sequence
		}
		return x.index < y.index
	})
	return result, nil
}

func (e *Engine) proposalStatePath(workspace string) string {
	return filepath.Join(e.config.Directory, "proposal-inbox", fmt.Sprintf("%x.jsonl", sha256.Sum256([]byte(workspace))))
}

func loadProposalStates(file *os.File, workspace string) (*recordlog.Log, []proposalStateRecord, map[string]ProposalStateReceipt, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, nil, nil, errors.New("proposal state file must be a private regular file")
	}
	var records []proposalStateRecord
	states := map[string]ProposalStateReceipt{}
	log, err := recordlog.Open(file, func(sequence uint64, raw []byte) error {
		var record proposalStateRecord
		if err := json.Unmarshal(raw, &record); err != nil {
			return err
		}
		receipt := record.Receipt
		current := states[receipt.Key].To
		if current == "" {
			current = ProposalRecorded
		}
		if record.Version != 1 || receipt.Workspace != workspace || receipt.Revision != sequence ||
			receipt.Validate() != nil || proposalStateRank(receipt.From) < proposalStateRank(current) || record.Digest == "" {
			return errors.New("invalid proposal state record")
		}
		states[receipt.Key] = receipt
		records = append(records, record)
		return nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return log, records, states, nil
}

func (e *Engine) proposalEntriesLocked(workspace string, states map[string]ProposalStateReceipt) ([]ProposalInboxEntry, map[string]string, error) {
	candidates, err := e.proposalCandidatesLocked(workspace)
	if err != nil {
		return nil, nil, err
	}
	entries := []ProposalInboxEntry{}
	itemKeys := map[string]string{}
	for _, group := range groupProposals(candidates) {
		first, newest := group[0], group[len(group)-1]
		entry := ProposalInboxEntry{Key: proposalGroupKey(first.source), Title: newest.item.Title,
			Content: newest.item.Detail, Rationale: newest.item.Rationale, Count: len(group),
			FirstSeen: first.time, LastSeen: newest.time, State: ProposalRecorded}
		var decided ProposalStateReceipt
		for _, member := range group {
			entry.Sources = append(entry.Sources, member.source)
			key := proposalGroupKey(member.source)
			itemKeys[key] = entry.Key
			receipt, ok := states[key]
			if !ok {
				continue
			}
			if rank, held := proposalStateRank(receipt.To), proposalStateRank(entry.State); rank > held ||
				rank == held && receipt.Revision > decided.Revision {
				entry.State, decided = receipt.To, receipt
			}
		}
		entries = append(entries, entry)
	}
	sort.SliceStable(entries, func(a, b int) bool {
		if !entries[a].LastSeen.Equal(entries[b].LastSeen) {
			return entries[a].LastSeen.After(entries[b].LastSeen)
		}
		return entries[a].Key < entries[b].Key
	})
	return entries, itemKeys, nil
}

func (e *Engine) ProposalInbox(ctx context.Context, workspace string) (ProposalInbox, error) {
	if err := ctx.Err(); err != nil {
		return ProposalInbox{}, err
	}
	if !sessions.ValidLabelWorkspace(workspace) {
		return ProposalInbox{}, fmt.Errorf("%w: the proposal inbox needs an absolute, clean workspace path", ErrInvalid)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ProposalInbox{}, ErrClosed
	}
	states := map[string]ProposalStateReceipt{}
	file, err := os.OpenFile(e.proposalStatePath(workspace), os.O_RDWR, 0)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return ProposalInbox{}, err
	default:
		_, _, states, err = loadProposalStates(file, workspace)
		if err = errors.Join(err, file.Close()); err != nil {
			return ProposalInbox{}, err
		}
	}
	entries, _, err := e.proposalEntriesLocked(workspace, states)
	if err != nil {
		return ProposalInbox{}, err
	}
	return ProposalInbox{Workspace: workspace, Entries: entries}, nil
}

func (e *Engine) ChangeProposalState(ctx context.Context, change ProposalStateChange) (_ ProposalStateReceipt, err error) {
	if err := ctx.Err(); err != nil {
		return ProposalStateReceipt{}, err
	}
	if err := change.Validate(); err != nil {
		return ProposalStateReceipt{}, err
	}
	encoded, err := json.Marshal(change)
	if err != nil {
		return ProposalStateReceipt{}, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(encoded))
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ProposalStateReceipt{}, ErrClosed
	}
	path := e.proposalStatePath(change.Workspace)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return ProposalStateReceipt{}, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return ProposalStateReceipt{}, err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	log, records, states, err := loadProposalStates(file, change.Workspace)
	if err != nil {
		return ProposalStateReceipt{}, err
	}
	for _, record := range records {
		if record.Receipt.RequestID == change.RequestID {
			if record.Digest != digest {
				return ProposalStateReceipt{}, fmt.Errorf("%w: proposal state request ID reused with different content", ErrConflict)
			}
			return record.Receipt, nil
		}
	}
	entries, itemKeys, err := e.proposalEntriesLocked(change.Workspace, states)
	if err != nil {
		return ProposalStateReceipt{}, err
	}
	switch head, known := itemKeys[change.Key]; {
	case !known:
		return ProposalStateReceipt{}, fmt.Errorf("%w: no proposal inbox entry %s in this workspace", ErrNotFound, change.Key)
	case head != change.Key:
		return ProposalStateReceipt{}, fmt.Errorf("%w: proposal %s is now part of inbox entry %s", ErrConflict, change.Key, head)
	}
	for _, entry := range entries {
		if entry.Key == change.Key && entry.State != change.From {
			return ProposalStateReceipt{}, fmt.Errorf("%w: proposal %s is %s, not %s", ErrConflict, entry.Key, entry.State, change.From)
		}
	}
	receipt := ProposalStateReceipt{ProposalStateChange: change, Revision: log.Count() + 1, ChangedAt: time.Now().UTC()}
	raw, err := json.Marshal(proposalStateRecord{Version: 1, Receipt: receipt, Digest: digest})
	if err != nil {
		return ProposalStateReceipt{}, err
	}
	if err := log.Append(raw); err != nil {
		return ProposalStateReceipt{}, err
	}
	return receipt, nil
}
