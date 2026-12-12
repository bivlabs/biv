package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

const (
	BundleNewSession       = "new_session"
	BundleReopened         = "reopened"
	BundleCompaction       = "compaction"
	BundleSubtask          = "subtask"
	BundleSelectionChanged = "selection_changed"
	BundleUnpinned         = "unpinned"
	BundleOwnerChange      = "owner_change"
	BundleReused           = "reused"
)

const ReopenAfter = time.Hour

type MemoryBundle struct {
	Point               string                `json:"point"`
	From                *BundleSource         `json:"from,omitempty"`
	Scope               string                `json:"scope"`
	Types               []string              `json:"types"`
	Caller              string                `json:"caller"`
	Revision            uint64                `json:"revision"`
	SHA256              string                `json:"sha256"`
	Bytes               int                   `json:"bytes"`
	Entries             []BundleEntry         `json:"entries"`
	Budgets             []memory.BundleBudget `json:"budgets"`
	Overflow            []memory.Exclusion    `json:"overflow,omitempty"`
	ConsolidationNeeded bool                  `json:"consolidation_needed,omitempty"`
	Excluded            []memory.Exclusion    `json:"excluded,omitempty"`
	Identity            *BundleIdentity       `json:"identity,omitempty"`
}

type BundleIdentity struct {
	Source   string `json:"source"`
	Revision uint64 `json:"revision,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
}

type BundleEntry struct {
	memory.Key
	Revision uint64 `json:"revision"`
	Type     string `json:"type"`
}

type BundleSource struct {
	RunID    RunID  `json:"run_id"`
	Sequence uint64 `json:"sequence"`
}

type preferenceView struct {
	snapshot, generation uint64
	history              memory.PreferenceHistory
}

func preferenceInputLocked(ctx context.Context, e *Engine, j *journal, run Run, frame *memoryFrame, snap memory.Snapshot) (preferenceView, error) {
	if frame != nil && frame.preferences.snapshot == snap.Revision {
		return frame.preferences, nil
	}
	view := preferenceView{snapshot: snap.Revision}
	q := run.Request
	sel := selectBundle(run, q, ownerSessionLocked(e.runs, run))
	sel.at = e.now()
	for _, entry := range snap.Entries {
		m := entry.Metadata
		if !m.Typed() || m.Type != "preference" || m.Kind != "explicit" || sel.limit(entry) != "" || !entry.Erased && entry.RecallReason(sel.at) != "" {
			continue
		}
		view.generation = max(view.generation, entry.Revision)
		rows, err := e.Memory.History(entry.Key)
		if err != nil {
			return view, err
		}
		view.history.Observe(entry, rows, copyRunes)
	}
	view.history.Prepare()
	if frame != nil {
		if recall := *frame.recall; recall != nil && view.generation > recall.bundleRevision {
			candidates, _, err := classifyMemoryLocked(ctx, e, snap, sel.at)
			if err != nil {
				return view, err
			}
			recall.bundle, err = buildBundle(j, BundleOwnerChange, sel, candidates, snap.Revision)
			if err != nil {
				return view, err
			}
			recall.bundleRevision = snap.Revision
		}
		frame.preferences = view
	}
	return view, nil
}

type bundleSelection struct {
	scope           string
	types           []string
	caller          string
	session         string
	identityDefault string
	at              time.Time
}

func selectBundle(run Run, request Request, session string) bundleSelection {
	selection := bundleSelection{scope: request.MemoryScope, types: []string{}, caller: memoryCaller(run, request), session: session}
	for _, kind := range memory.BundleTypes {
		if len(request.MemoryTypes) == 0 || slices.Contains(request.MemoryTypes, kind) {
			selection.types = append(selection.types, kind)
		}
	}
	if selection.caller == "owner" && request.MemoryScope != "workspace" && slices.Contains(selection.types, "identity") {
		selection.identityDefault = request.IdentityDefault
	}
	return selection
}

func (s bundleSelection) limit(entry memory.Entry) string {
	if reason := s.receiverLimit(entry, entry.Scope); reason != "" {
		return reason
	}
	if entry.Metadata.Kind == "inferred" && !entry.Metadata.SelfLesson() {
		return presumptionLimit(entry, s.caller, s.session)
	}
	return ""
}

func (s bundleSelection) receiverLimit(entry memory.Entry, scope string) string {
	kind := entry.Metadata.Type
	commitment := kind == "boundary" || kind == "agreement"
	switch {
	case !slices.Contains(s.types, kind):
		return "not_requested"
	case s.caller == "subtask" && !commitment:
		return "subtask"
	case s.caller == "agent" && scope == "user" && !commitment:
		return "caller"
	case s.caller != "owner" && (kind == "identity" || entry.Metadata.SelfLesson()):
		return "caller"
	case entry.Metadata.SelfLesson() && !s.at.IsZero() && entry.UpdatedAt.Before(s.at.Add(-memory.SelfRecency)):
		return "aged"
	}
	return ""
}

func (s bundleSelection) same(record *MemoryBundle) bool {
	if record.Identity != nil && record.Identity.Source == "default" &&
		record.Identity.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(s.identityDefault))) {
		return false
	}
	if record.Identity == nil && s.identityDefault != "" {
		return false
	}
	return record.Scope == s.scope && record.Caller == s.caller && slices.Equal(record.Types, s.types)
}

func (e *Engine) pinBundle(ctx context.Context, j *journal, run Run, request Request, session string, candidates []memoryCandidate,
	revision uint64, at time.Time) (string, error) {
	selection := selectBundle(run, request, session)
	selection.at = at
	point, previous, from, err := e.bundlePoint(run, selection, at)
	if err != nil {
		return "", err
	}
	if previous != nil {
		text, refresh, err := e.pinnedBundle(ctx, previous, selection.identityDefault)
		if err != nil {
			return "", err
		}
		if refresh == "" {
			record := *previous
			record.Point, record.From = BundleReused, from
			return text, j.append(Event{Kind: "memory_bundle", Bundle: &record})
		}
		point = refresh
	}
	return buildBundle(j, point, selection, candidates, revision)
}

func (e *Engine) refreshBundle(ctx context.Context, j *journal, run Run, request Request) (string, error) {
	candidates, revision, err := e.memoryCandidates(ctx, request, e.now())
	if err != nil {
		return "", err
	}
	selection := selectBundle(run, request, e.ownerSession(run))
	selection.at = e.now()
	return buildBundle(j, BundleCompaction, selection, candidates, revision)
}

func (e *Engine) bundlePoint(run Run, selection bundleSelection, at time.Time) (string, *MemoryBundle, *BundleSource, error) {
	if run.ParentRunID != "" {
		return BundleSubtask, nil, nil, nil
	}
	if run.SessionIndex < 2 {
		return BundleNewSession, nil, nil, nil
	}
	e.mu.Lock()
	prior, _, err := sessionHistoryLocked(e.runs, run)
	removalChanged := e.removalChanged
	e.mu.Unlock()
	if err != nil {
		return "", nil, nil, err
	}
	previous := prior[len(prior)-1]
	var last *MemoryBundle
	var from BundleSource
	var pinned time.Time
	compacted := false
	previous.journal.mu.Lock()
	err = previous.journal.scanLocked(0, previous.through, func(event Event) error {
		switch {
		case event.Bundle != nil:
			last, from, compacted, pinned = event.Bundle, BundleSource{RunID: event.RunID, Sequence: event.Sequence}, false, event.Time
		case event.Kind == "context_compacted":
			compacted = true
		}
		return nil
	})
	previous.journal.mu.Unlock()
	switch {
	case err != nil:
		return "", nil, nil, err
	case last == nil:
		return BundleUnpinned, nil, nil, nil
	case compacted:
		return BundleCompaction, nil, nil, nil
	case pinned.Before(removalChanged):
		return BundleOwnerChange, nil, nil, nil
	case at.Sub(previous.run.UpdatedAt) >= ReopenAfter:
		return BundleReopened, nil, nil, nil
	case !selection.same(last):
		return BundleSelectionChanged, nil, nil, nil
	}
	return BundleReused, last, &from, nil
}

func (e *Engine) pinnedBundle(ctx context.Context, record *MemoryBundle, defaults ...string) (string, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return "", "", ErrClosed
	}
	entries := make([]memory.Entry, 0, len(record.Entries))
	for _, pin := range record.Entries {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		history, err := e.Memory.History(pin.Key)
		if errors.Is(err, memory.ErrNotFound) {
			return "", BundleUnpinned, nil
		}
		if err != nil {
			return "", "", err
		}
		index := slices.IndexFunc(history, func(r memory.Record) bool { return r.Revision == pin.Revision })
		switch {
		case index < 0:
			return "", BundleUnpinned, nil
		case ownerChanged(history[len(history)-1], history[index]) ||
			standsOnlyOn(history[index].Change.Metadata, func(id RunID) bool { _, ok := e.removed[id]; return ok }):
			return "", BundleOwnerChange, nil
		case history[index].Change.Retract || !history[index].Change.Metadata.Typed():
			return "", BundleUnpinned, nil
		}
		change := history[index].Change
		entries = append(entries, memory.Entry{Key: change.Key, Revision: pin.Revision, Content: change.Content,
			Metadata: change.Metadata})
	}
	_, text, err := memory.RenderBundle(entries)
	if err != nil {
		return "", "", err
	}
	if record.Identity != nil && record.Identity.Source == "default" {
		if len(defaults) == 0 || fmt.Sprintf("%x", sha256.Sum256([]byte(defaults[0]))) != record.Identity.SHA256 {
			return "", BundleSelectionChanged, nil
		}
		text = memory.IdentityBlock(defaults[0]) + text
	}
	if fmt.Sprintf("%x", sha256.Sum256([]byte(text))) != record.SHA256 {
		return "", BundleUnpinned, nil
	}
	return text, "", nil
}

func ownerChanged(latest, pinned memory.Record) bool {
	if latest.Revision == pinned.Revision {
		return false
	}
	if latest.Origin.Kind == "owner" {
		return true
	}
	if latest.Change.Metadata == nil {
		return false
	}
	return slices.ContainsFunc(latest.Change.Metadata.Sources, func(source memory.Source) bool {
		return source.Speaker == "owner" && (pinned.Change.Metadata == nil || !slices.Contains(pinned.Change.Metadata.Sources, source))
	})
}

func buildBundle(j *journal, point string, selection bundleSelection, candidates []memoryCandidate, revision uint64) (string, error) {
	record := MemoryBundle{Point: point, Scope: selection.scope, Types: selection.types, Caller: selection.caller,
		Revision: revision, Entries: []BundleEntry{}}
	var eligible []memory.Entry
	for _, candidate := range candidates {
		if !candidate.entry.Metadata.Bundled() {
			continue
		}
		reason := candidate.reason
		if reason == "" {
			reason = selection.limit(candidate.entry)
		}
		if reason != "" {
			record.Excluded = append(record.Excluded, memory.Exclusion{Key: candidate.entry.Key,
				Revision: candidate.entry.Revision, Reason: reason})
			continue
		}
		eligible = append(eligible, candidate.entry)
	}
	bundle, err := memory.BuildBundle(eligible)
	if err != nil {
		return "", err
	}
	record.Budgets, record.Overflow = bundle.Budgets, bundle.Overflow
	record.Excluded = append(record.Excluded, bundle.Excluded...)
	record.ConsolidationNeeded = len(bundle.Overflow) > 0
	for _, entry := range bundle.Entries {
		record.Entries = append(record.Entries, BundleEntry{Key: entry.Key, Revision: entry.Revision, Type: entry.Metadata.Type})
		if entry.Metadata.Type == "identity" {
			record.Identity = &BundleIdentity{Source: "ledger", Revision: entry.Revision}
		}
	}
	if record.Identity == nil && selection.identityDefault != "" {
		bundle.Text = memory.IdentityBlock(selection.identityDefault) + bundle.Text
		record.Identity = &BundleIdentity{Source: "default", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(selection.identityDefault)))}
	}
	record.Bytes, record.SHA256 = len(bundle.Text), fmt.Sprintf("%x", sha256.Sum256([]byte(bundle.Text)))
	return bundle.Text, j.append(Event{Kind: "memory_bundle", Bundle: &record})
}

func (e *Engine) reviewFacts(ctx context.Context, entries []memory.Entry, at time.Time) ([]memory.Entry, []memory.Exclusion, error) {
	kept := make([]memory.Entry, 0, len(entries))
	var overdue []memory.Exclusion
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		meta := entry.Metadata
		if !meta.Typed() || meta.Type != "fact" || meta.ReviewDueAt == nil || at.Before(*meta.ReviewDueAt) {
			kept = append(kept, entry)
			continue
		}
		said, files := e.factEvidence(ctx, meta)
		switch {
		case !said.IsZero():
			days := max(0, int(at.Sub(said)/(24*time.Hour)))
			entry.SaidDaysAgo = &days
		case !slices.ContainsFunc(files, func(f fileQuote) bool { return f.holds(ctx) }):
			overdue = append(overdue, memory.Exclusion{Key: entry.Key, Revision: entry.Revision, Reason: "review_due"})
			continue
		}
		kept = append(kept, entry)
	}
	return kept, overdue, nil
}

type fileQuote struct {
	workspace, path, pages, quote string
}

func (e *Engine) factEvidence(ctx context.Context, meta *memory.Metadata) (time.Time, []fileQuote) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var said time.Time
	for _, source := range meta.Sources {
		if source.Speaker != "owner" {
			continue
		}
		if facts, err := e.sourceFactsLocked(ctx, source); err == nil && facts.time.After(said) {
			said = facts.time
		}
	}
	return said, fileQuotesLocked(e.runs, meta)
}

func readFileSourceLocked(active *activeRun, source memory.Source) (string, string, bool) {
	if active == nil {
		return "", "", false
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	event, err := j.eventLocked(source.Sequence)
	if err != nil || event.Message == nil || event.Message.Role != provider.ToolRole || event.Message.IsError {
		return "", "", false
	}
	call := j.toolCallLocked(source.Sequence, event.Message.ToolCallID)
	var input tools.ReadArguments
	if call.Name != "read_file" || decodeRunTool(call.Arguments, &input) != nil || input.Ranged() {
		return "", "", false
	}
	return input.Path, input.PageSelection(), true
}

func (f fileQuote) holds(ctx context.Context) bool {
	read := quotedFile{f.workspace, f.path, f.pages}.read(ctx)
	return read.ok && strings.Contains(read.text, f.quote)
}

func (m *memoryRecall) deduplicateSelf(j *journal) error {
	if !slices.ContainsFunc(m.snapshot.Entries, func(entry memory.Entry) bool { return entry.Metadata.SelfLesson() }) {
		return nil
	}
	j.mu.Lock()
	var bundle *MemoryBundle
	err := j.scanLocked(0, j.run.Sequence, func(event Event) error {
		if event.Bundle != nil {
			bundle = event.Bundle
		}
		return nil
	})
	j.mu.Unlock()
	if err != nil || bundle == nil {
		return err
	}
	next := m.snapshot
	next.Entries = slices.DeleteFunc(slices.Clone(next.Entries), func(entry memory.Entry) bool {
		return entry.Metadata.SelfLesson() && slices.ContainsFunc(bundle.Entries, func(pin BundleEntry) bool { return pin.Key == entry.Key })
	})
	if len(next.Entries) == len(m.snapshot.Entries) {
		return nil
	}
	raw, err := json.Marshal(next.Entries)
	if err != nil {
		return err
	}
	if next.Related != nil {
		related := *next.Related
		var typed []memory.Entry
		for _, entry := range next.Entries {
			if entry.Metadata.Typed() {
				typed = append(typed, entry)
			}
		}
		related.Bytes = 2
		if len(typed) > 0 {
			data, err := json.Marshal(typed)
			if err != nil {
				return err
			}
			related.Bytes = len(data)
		}
		next.Related = &related
	}
	next.SHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	if err := j.append(Event{Kind: "memory_projection", Memory: &next}); err != nil {
		return err
	}
	m.snapshot, m.projection = next, memoryProjectionHeader+memory.OutdatedProjectionNote(next.Entries)+string(raw)
	return nil
}

type MemoryCompaction struct {
	SessionID SessionID `json:"session_id"`
	Reason    string    `json:"reason"`
	Turn      int       `json:"turn"`
}

func noticeCompaction(j *journal, request Request, check ContextCheck) error {
	if request.MemoryScope == "" || check.Decision != "compact" {
		return nil
	}
	run, _ := j.state()
	return j.append(Event{Kind: "memory_compaction", Compaction: &MemoryCompaction{SessionID: run.SessionID,
		Reason: check.Reason, Turn: check.Turn}})
}
