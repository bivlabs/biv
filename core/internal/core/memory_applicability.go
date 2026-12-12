package core

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func applicabilityStoreError(err error) error {
	if err == nil {
		return nil
	}
	var typed *MemoryApplicabilityError
	if errors.As(err, &typed) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	switch {
	case errors.Is(err, memory.ErrUncertain):
		return applicabilityError("write_unconfirmed", "The write outcome is unconfirmed. Retry this same request ID.")
	case errors.Is(err, memory.ErrLimit):
		return applicabilityError("limit", "The memory ledger has reached its limit.")
	case errors.Is(err, memory.ErrConflict):
		return applicabilityError("stale", "This shared-memory preview changed. Open it again.")
	default:
		return applicabilityError("unavailable", "Shared memory could not be checked.")
	}
}

type applicabilityGrants struct {
	memoryGrants
	runs map[RunID]bool
}

func newApplicabilityGrants() applicabilityGrants {
	return applicabilityGrants{memoryGrants: newMemoryGrants(), runs: map[RunID]bool{}}
}

func (g applicabilityGrants) empty() bool { return g.memoryGrants.empty() && len(g.runs) == 0 }

func applicabilityContextLocked(activeRuns map[RunID]*activeRun, closed bool, ledger memoryControls, key memory.ControlKey, granted applicabilityGrants, needed *applicabilityGrants) (bool, error) {
	head, runs, err := memoryControlSessionLocked(activeRuns, closed, key)
	if errors.Is(err, ErrNotFound) {
		return false, applicabilityError("session_not_found", "Choose an existing conversation to manage shared memory.")
	}
	if err != nil {
		return false, err
	}
	for _, active := range runs {
		run, _ := active.journal.state()
		if allowed, known := granted.runs[run.ID]; !known {
			needed.runs[run.ID] = true
		} else if !allowed {
			return false, applicabilityError("forbidden", "This management conversation is not readable.")
		}
	}
	state, err := ledger.Control(key)
	return state.Receipt.Mode == memory.MemoryOn && (head.Request.MemoryScope == "user" || head.Request.MemoryScope == "all"), err
}

func applicabilityNeeded(evidence []memory.ApplicabilityBasis, granted memoryGrants, needed *memoryGrants) bool {
	allowed := true
	for _, basis := range evidence {
		if value, known := granted.keys[basis.Key]; !known {
			needed.keys[basis.Key] = true
			allowed = false
		} else if !value {
			allowed = false
		}
		for _, source := range basis.Sources {
			key := memory.GrantSource(source.Reference())
			if value, known := granted.sources[key]; !known {
				needed.sources[key] = true
				allowed = false
			} else if !value {
				allowed = false
			}
		}
	}
	return allowed
}

func askApplicabilityGrants(access MemoryApplicabilityAccess, granted, needed applicabilityGrants) {
	for id := range needed.runs {
		granted.runs[id] = access.Run != nil && access.Run(id)
	}
	for key := range needed.keys {
		granted.keys[key] = access.Key != nil && access.Key(key)
	}
	for source := range needed.sources {
		granted.sources[source] = access.Source != nil && access.Source(source)
	}
}

func (e *Engine) ListMemoryApplicability(ctx context.Context, query MemoryApplicabilityQuery, access MemoryApplicabilityAccess) (MemoryApplicabilityList, error) {
	query, err := query.normalize()
	if err != nil {
		return MemoryApplicabilityList{}, err
	}
	if !access.Owner || access.Principal == "" {
		return MemoryApplicabilityList{}, applicabilityError("forbidden", "This client cannot manage shared memory.")
	}
	granted := newApplicabilityGrants()
	for range memoryGrantRounds {
		list, needed, err := e.listApplicabilityGranted(ctx, query, access, granted)
		if err != nil || needed.empty() {
			return list, applicabilityStoreError(err)
		}
		askApplicabilityGrants(access, granted, needed)
	}
	return MemoryApplicabilityList{}, applicabilityError("stale", "The shared-memory sources changed during this view. Open it again.")
}

func (e *Engine) listApplicabilityGranted(ctx context.Context, query MemoryApplicabilityQuery, access MemoryApplicabilityAccess,
	granted applicabilityGrants) (MemoryApplicabilityList, applicabilityGrants, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	list, needed := MemoryApplicabilityList{Version: 1, Items: []MemoryApplicabilityItem{}}, newApplicabilityGrants()
	if err := ctx.Err(); err != nil {
		return list, needed, err
	}
	learning, err := applicabilityContextLocked(e.runs, e.closed, e.Memory, query.ControlKey, granted, &needed)
	if err != nil {
		return list, needed, err
	}
	if !needed.empty() {
		return list, needed, nil
	}
	after, err := e.applicability.readApplicabilityCursorLocked(query, access.Principal)
	if err != nil {
		return list, needed, err
	}
	snapshot, err := e.Memory.ApplicabilitySnapshot()
	if err != nil {
		return list, needed, err
	}
	for _, entry := range snapshot.Entries {
		if !entry.Metadata.Typed() || entry.Scope != "workspace" ||
			query.LocalUID != "" && (entry.Workspace != query.Workspace || entry.Metadata.UID != query.LocalUID) {
			continue
		}
		if query.ID != "" && applicabilityFamily(entry) != query.ID {
			continue
		}
		basis := memory.ApplicabilityBasis{Key: entry.Key}
		for _, source := range entry.Metadata.Sources {
			basis.Sources = append(basis.Sources, memory.ApplicabilitySource{Workspace: source.Workspace, RunID: source.RunID,
				Sequence: source.Sequence, IntentID: source.IntentID, Revision: source.Revision, GoalID: source.GoalID,
				Note: source.Note, SHA256: source.SHA256})
		}
		applicabilityNeeded([]memory.ApplicabilityBasis{basis}, granted.memoryGrants, &needed.memoryGrants)
	}
	for _, row := range snapshot.Decisions {
		if query.LocalUID == "" && (query.ID == "" || query.ID == row.Applicability.ID) {
			applicabilityNeeded(row.Applicability.Evidence, granted.memoryGrants, &needed.memoryGrants)
		}
	}
	if !needed.empty() {
		return list, needed, nil
	}
	excluded, err := e.Memory.ApplicabilityInvalidated()
	if err != nil {
		return list, needed, err
	}
	decisions := map[string]memory.Record{}
	for _, row := range snapshot.Decisions {
		decisions[row.Applicability.ID] = row
	}
	type candidate struct {
		entry memory.Entry
		basis memory.ApplicabilityBasis
	}
	groups := map[string][]candidate{}
	previews := map[string]memory.ApplicabilityRecord{}
	localFound := false
	for _, entry := range snapshot.Entries {
		if !entry.Metadata.Typed() || entry.Scope != "workspace" {
			continue
		}
		id := applicabilityFamily(entry)
		if query.ID != "" && query.ID != id || query.LocalUID != "" && (entry.Workspace != query.Workspace || entry.Metadata.UID != query.LocalUID) {
			continue
		}
		kind := "two_projects"
		if query.LocalUID != "" {
			kind, localFound = "owner_declaration", true
			if !granted.keys[entry.Key] {
				return list, needed, applicabilityError("forbidden", "The selected original memory is not readable.")
			}
			for _, source := range entry.Metadata.Sources {
				if !granted.sources[memory.GrantSource(source)] {
					return list, needed, applicabilityError("forbidden", "The selected original source is not readable.")
				}
			}
			if entry.Revision != query.LocalRevision {
				return list, needed, applicabilityError("stale", "The local memory changed. Select its current revision.")
			}
		}
		if !granted.keys[entry.Key] || slices.ContainsFunc(entry.Metadata.Sources, func(source memory.Source) bool { return !granted.sources[memory.GrantSource(source)] }) {
			continue
		}
		basis, reason, err := e.applicabilityEvidenceLocked().applicabilityBasisLocked(ctx, entry, kind, excluded)
		if err != nil {
			return list, needed, err
		}
		if reason != "" || !applicabilityNeeded([]memory.ApplicabilityBasis{basis}, granted.memoryGrants, &needed.memoryGrants) {
			continue
		}
		if query.LocalUID != "" {
			previews[id] = memory.ApplicabilityRecord{Version: 1, ID: id, Basis: kind, Scope: "user",
				Evidence: []memory.ApplicabilityBasis{basis}, ExpiresAt: entry.Metadata.ExpiresAt}
			continue
		}
		groups[id] = append(groups[id], candidate{entry, basis})
	}
	if query.LocalUID != "" && !localFound {
		return list, needed, applicabilityError("not_found", "The selected local memory was not found.")
	}
	for id, group := range groups {
		if _, exists := decisions[id]; exists && query.ID == "" {
			continue
		}
	findPair:
		for i, first := range group {
			for _, second := range group[i+1:] {
				if sameApplicabilityText(first.entry, second.entry) && e.memoryLineageLocked().independentApplicabilityBasisLocked(ctx, first.basis, second.basis) {
					previews[id] = memory.ApplicabilityRecord{Version: 1, ID: id, Basis: "two_projects", Scope: "user",
						Evidence:  []memory.ApplicabilityBasis{first.basis, second.basis},
						ExpiresAt: earlierApplicabilityExpiry(first.entry.Metadata.ExpiresAt, second.entry.Metadata.ExpiresAt)}
					break findPair
				}
			}
		}
	}
	ids := make([]string, 0, len(decisions)+len(previews))
	for id := range decisions {
		if query.LocalUID == "" && (query.ID == "" || query.ID == id) {
			ids = append(ids, id)
		}
	}
	for id := range previews {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		if id <= after {
			continue
		}
		row, exists := decisions[id]
		selected, fresh := previews[id]
		item := MemoryApplicabilityItem{ID: id, Revision: row.Revision, State: "pending", Scope: "user", AllowedActions: []string{}}
		if exists {
			item.State = row.Applicability.State()
			allowed := applicabilityNeeded(row.Applicability.Evidence, granted.memoryGrants, &needed.memoryGrants)
			var entry memory.Entry
			var expiry *time.Time
			reason := ""
			if allowed {
				entry, expiry, reason, err = e.applicabilityEvidenceLocked().validateApplicabilityLocked(ctx, *row.Applicability, excluded)
				if err != nil && !errors.Is(err, memory.ErrNotFound) {
					return list, needed, err
				}
			}
			if item.State == "active" && reason != "" {
				item.State, item.Reason = "held", reason
			}
			if !allowed || !fresh || item.State == "active" {
				selected, fresh = *row.Applicability, false
				if allowed && reason == "" {
					fillApplicabilityItem(&item, entry, selected, expiry)
				}
			}
			if access.CanChange && row.Applicability.State() == "active" {
				item.AllowedActions = append(item.AllowedActions, "withdraw")
			}
		}
		if fresh {
			entry, expiry, reason, err := e.applicabilityEvidenceLocked().validateApplicabilityLocked(ctx, selected, excluded)
			if err != nil {
				return list, needed, err
			}
			if reason != "" {
				continue
			}
			fillApplicabilityItem(&item, entry, selected, expiry)
			if access.CanChange {
				if learning {
					action := "confirm"
					if selected.Basis == "owner_declaration" {
						action = "declare"
					}
					item.AllowedActions = append(item.AllowedActions, action)
				}
				if !exists && selected.Basis == "two_projects" {
					item.AllowedActions = append(item.AllowedActions, "dismiss")
				}
			}
		}
		selected.Workspace, selected.SessionID, selected.ExpectedRevision = query.Workspace, query.SessionID, item.Revision
		digest, err := memory.ApplicabilityDigest(struct {
			Item     MemoryApplicabilityItem
			Evidence []memory.ApplicabilityBasis
		}{item, selected.Evidence})
		if err != nil {
			return list, needed, err
		}
		item.Digest, selected.Digest = digest, digest
		if len(list.Items) == query.Limit {
			list.NextCursor, err = e.applicability.applicabilityCursorLocked(e.now, query, access.Principal, list.Items[len(list.Items)-1].ID)
			return list, needed, err
		}
		if err := e.applicability.issueApplicabilityPreviewLocked(e.now, &item, selected, access, query.ControlKey); err != nil {
			return list, needed, err
		}
		list.Items = append(list.Items, item)
	}
	if (query.ID != "" || query.LocalUID != "") && len(list.Items) == 0 && query.Cursor == "" {
		return list, needed, applicabilityError("not_found", "No readable shared-memory preview is available for this selection.")
	}
	return list, needed, ctx.Err()
}

func fillApplicabilityItem(item *MemoryApplicabilityItem, entry memory.Entry, record memory.ApplicabilityRecord, expiry *time.Time) {
	item.Basis, item.Type, item.Subject, item.Side = record.Basis, entry.Metadata.Type, entry.Metadata.Subject, entry.Metadata.Side
	item.Text, item.ProjectCount, item.ExpiresAt = entry.Content, len(record.Evidence), expiry
}

func (e *Engine) ChangeMemoryApplicability(ctx context.Context, change MemoryApplicabilityChange, access MemoryApplicabilityAccess) (MemoryApplicabilityReceipt, error) {
	if err := change.validate(); err != nil {
		return MemoryApplicabilityReceipt{}, err
	}
	if !access.Owner || access.Principal == "" || !access.CanChange || access.Commit == nil {
		return MemoryApplicabilityReceipt{}, applicabilityError("forbidden", "This client cannot change shared memory.")
	}
	requestDigest, err := memory.ApplicabilityDigest(change)
	if err != nil {
		return MemoryApplicabilityReceipt{}, applicabilityStoreError(err)
	}
	granted := newApplicabilityGrants()
	for range memoryGrantRounds {
		receipt, needed, err := e.changeApplicabilityGranted(ctx, change, requestDigest, access, granted)
		if err != nil || needed.empty() {
			return receipt, applicabilityStoreError(err)
		}
		askApplicabilityGrants(access, granted, needed)
	}
	return MemoryApplicabilityReceipt{}, applicabilityError("stale", "The shared-memory sources changed during authorization.")
}

func (e *Engine) changeApplicabilityGranted(ctx context.Context, change MemoryApplicabilityChange, requestDigest string,
	access MemoryApplicabilityAccess, granted applicabilityGrants) (MemoryApplicabilityReceipt, applicabilityGrants, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	empty, needed := MemoryApplicabilityReceipt{}, newApplicabilityGrants()
	if err := ctx.Err(); err != nil {
		return empty, needed, err
	}
	learning, err := applicabilityContextLocked(e.runs, e.closed, e.Memory, change.ControlKey, granted, &needed)
	if err != nil {
		return empty, needed, err
	}
	if !needed.empty() {
		return empty, needed, nil
	}
	prior, found, err := e.Memory.ApplicabilityReceipt(change.RequestID)
	if err != nil {
		return empty, needed, err
	}
	if found {
		previous := prior.Applicability
		if previous.Workspace != change.Workspace || previous.SessionID != change.SessionID {
			return empty, needed, applicabilityError("forbidden", "This receipt belongs to a different management conversation.")
		}
		if previous.Action != "withdraw" && !applicabilityNeeded(previous.Evidence, granted.memoryGrants, &needed.memoryGrants) {
			if !needed.empty() {
				return empty, needed, nil
			}
			return empty, needed, applicabilityError("forbidden", "The original receipt sources are not readable.")
		}
		if previous.RequestDigest != requestDigest {
			return empty, needed, applicabilityError("request_conflict", "This request ID already names a different action.")
		}
		return applicabilityReceipt(prior), needed, nil
	}
	preview, err := e.applicability.readApplicabilityPreviewLocked(e.now, change, access)
	if err != nil {
		return empty, needed, err
	}
	if change.Action != "withdraw" && !applicabilityNeeded(preview.Record.Evidence, granted.memoryGrants, &needed.memoryGrants) {
		if !needed.empty() {
			return empty, needed, nil
		}
		return empty, needed, applicabilityError("forbidden", "The fixed original memory sources are not readable.")
	}
	snapshot, err := e.Memory.ApplicabilitySnapshot()
	if err != nil {
		return empty, needed, err
	}
	var latest memory.Record
	for _, row := range snapshot.Decisions {
		if row.Applicability.ID == change.ID {
			latest = row
			break
		}
	}
	if latest.Revision != change.ExpectedRevision {
		return empty, needed, applicabilityError("stale", "Another decision changed this shared memory. Open it again.")
	}
	record := preview.Record
	if change.Action == "withdraw" {
		if latest.Applicability == nil || latest.Applicability.State() != "active" {
			return empty, needed, applicabilityError("stale", "This shared memory is no longer active.")
		}
		record = *latest.Applicability
	} else {
		excluded, err := e.Memory.ApplicabilityInvalidated()
		if err != nil {
			return empty, needed, err
		}
		_, _, reason, err := e.applicabilityEvidenceLocked().validateApplicabilityLocked(ctx, record, excluded)
		if err != nil {
			return empty, needed, err
		}
		if reason == "source_excluded" && (change.Action == "confirm" || change.Action == "declare") {
			return empty, needed, applicabilityError("learning_disabled", "The fixed original sources no longer allow learning.")
		}
		if reason != "" {
			return empty, needed, applicabilityError("stale", "The fixed original memory changed. Open a new preview.")
		}
	}
	if (change.Action == "confirm" || change.Action == "declare") && !learning {
		return empty, needed, applicabilityError("learning_disabled", "This conversation does not allow new shared-memory learning.")
	}
	record.Action, record.RequestID, record.ExpectedRevision = change.Action, change.RequestID, change.ExpectedRevision
	record.Workspace, record.SessionID, record.Digest, record.RequestDigest = change.Workspace, change.SessionID, change.Digest, requestDigest
	var committed memory.Record
	err = access.Commit(ctx, func() error {
		var err error
		committed, err = e.Memory.ApplyApplicability(ctx, record)
		return err
	})
	if err != nil {
		return empty, needed, err
	}
	return applicabilityReceipt(committed), needed, nil
}
