package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strconv"

	"github.com/bivlabs/biv/internal/protocol"
)

func memoryQueryString(scope, workspace string) url.Values {
	query := url.Values{"scope": {scope}}
	if workspace != "" {
		query.Set("workspace", workspace)
	}
	return query
}

func (c *Client) Memory(ctx context.Context, q protocol.MemoryQuery) (protocol.MemorySnapshot, error) {
	if err := q.Validate(); err != nil {
		return protocol.MemorySnapshot{}, err
	}
	query := memoryQueryString(q.Scope, q.Workspace)
	if q.Text != "" {
		query.Set("q", q.Text)
	}
	if q.Related {
		query.Set("related", "true")
	}
	if q.IncludeRetracted {
		query.Set("include_retracted", "true")
	}
	if q.IncludeInactive {
		query.Set("include_inactive", "true")
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/memory?"+query.Encode(), nil)
	if err != nil {
		return protocol.MemorySnapshot{}, err
	}
	var snapshot protocol.MemorySnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return snapshot, err
	}
	inScope := func(key protocol.MemoryKey) bool {
		return (q.Scope == "all" || key.Scope == q.Scope) && (key.Scope != "workspace" || key.Workspace == q.Workspace)
	}
	for _, entry := range snapshot.Entries {
		if !inScope(entry.MemoryKey) {
			return snapshot, fmt.Errorf("%w: memory entry escaped the requested scope", protocol.ErrProtocol)
		}
	}
	for _, entry := range snapshot.Excluded {
		if !inScope(entry.MemoryKey) {
			return snapshot, fmt.Errorf("%w: memory exclusion escaped the requested scope", protocol.ErrProtocol)
		}
	}
	if q.Related {
		selection := snapshot.Selection
		purpose := "recall"
		if q.IncludeInactive || q.IncludeRetracted {
			purpose = "inspection"
		}
		raw, err := json.Marshal(snapshot.Entries)
		if err != nil || selection == nil || selection.Strategy != "lexical-v1" && selection.Strategy != "lexical-v2" || selection.Query != q.Text ||
			(selection.Purpose != purpose && !(purpose == "recall" && selection.Purpose == "")) ||
			selection.Limit < 1 || selection.Limit > 12 || len(snapshot.Entries) > selection.Limit ||
			selection.ByteLimit < 2 || selection.ByteLimit > 32<<10 || selection.Bytes != len(raw) ||
			selection.Bytes > selection.ByteLimit || selection.ProfileEntries < 0 || selection.ProfileEntries > 8 {
			return snapshot, fmt.Errorf("%w: related recall changed its query or bounds", protocol.ErrProtocol)
		}
		excluded := map[protocol.MemoryKey]bool{}
		for _, entry := range snapshot.Excluded {
			excluded[entry.MemoryKey] = true
		}
		for _, entry := range snapshot.Entries {
			if purpose == "recall" && (excluded[entry.MemoryKey] || entry.Retracted || entry.Metadata != nil && entry.Metadata.State == "unresolved") {
				return snapshot, fmt.Errorf("%w: excluded memory entered related recall", protocol.ErrProtocol)
			}
		}
	}
	return snapshot, nil
}

func (c *Client) MemoryNote(ctx context.Context, key protocol.MemoryKey) (protocol.MemoryEntry, error) {
	if err := key.Validate(); err != nil {
		return protocol.MemoryEntry{}, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/memory/"+key.ID+"?"+memoryQueryString(key.Scope, key.Workspace).Encode(), nil)
	if err != nil {
		return protocol.MemoryEntry{}, err
	}
	var entry protocol.MemoryEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return entry, err
	}
	if entry.MemoryKey != key {
		return entry, fmt.Errorf("%w: memory note changed identity", protocol.ErrProtocol)
	}
	return entry, nil
}

func (c *Client) ChangeMemory(ctx context.Context, change protocol.MemoryChange) (protocol.MemoryEntry, error) {
	if err := change.Validate(); err != nil {
		return protocol.MemoryEntry{}, err
	}
	if change.Metadata.Typed() {
		return protocol.MemoryEntry{}, fmt.Errorf("%w: typed memory is decided from an extraction run, not changed directly", protocol.ErrInvalid)
	}
	body, err := json.Marshal(change)
	if err != nil {
		return protocol.MemoryEntry{}, err
	}
	var submitted protocol.MemoryChange
	if err := json.Unmarshal(body, &submitted); err != nil {
		return protocol.MemoryEntry{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/memory", body)
	if err != nil {
		return protocol.MemoryEntry{}, err
	}
	var entry protocol.MemoryEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return entry, err
	}
	if entry.MemoryKey != change.MemoryKey || entry.Revision <= change.ExpectedRevision ||
		entry.Content != change.Content || entry.Retracted != change.Retract ||
		!reflect.DeepEqual(entry.Metadata, submitted.Metadata) || entry.Origin.Kind != "operator" {
		return entry, fmt.Errorf("%w: memory receipt differs from the requested change", protocol.ErrProtocol)
	}
	return entry, nil
}

func (c *Client) MemoryHistory(ctx context.Context, key protocol.MemoryKey) ([]protocol.MemoryRecord, error) {
	if err := key.Validate(); err != nil {
		return nil, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/memory/"+key.ID+"/history?"+memoryQueryString(key.Scope, key.Workspace).Encode(), nil)
	if err != nil {
		return nil, err
	}
	var history []protocol.MemoryRecord
	if err := json.Unmarshal(data, &history); err != nil {
		return nil, err
	}
	var prior uint64
	for _, record := range history {
		if record.Change.MemoryKey != key || record.Revision <= prior || record.Change.ExpectedRevision != prior {
			return nil, fmt.Errorf("%w: memory history lost identity or correction ancestry", protocol.ErrProtocol)
		}
		prior = record.Revision
	}
	return history, nil
}

func (c *Client) MemorySource(ctx context.Context, key protocol.MemoryKey, revision uint64, index int) (protocol.MemorySourceRecord, error) {
	if err := key.Validate(); err != nil {
		return protocol.MemorySourceRecord{}, err
	}
	if index < 0 || index >= 8 {
		return protocol.MemorySourceRecord{}, protocol.ErrInvalid
	}
	var metadata *protocol.MemoryMetadata
	if revision == 0 {
		entry, err := c.MemoryNote(ctx, key)
		if err != nil {
			return protocol.MemorySourceRecord{}, err
		}
		revision, metadata = entry.Revision, entry.Metadata
	} else {
		history, err := c.MemoryHistory(ctx, key)
		if err != nil {
			return protocol.MemorySourceRecord{}, err
		}
		for _, record := range history {
			if record.Revision == revision {
				metadata = record.Change.Metadata
				break
			}
		}
	}
	if metadata == nil || index >= len(metadata.Sources) {
		return protocol.MemorySourceRecord{}, fmt.Errorf("%w: memory source does not exist at the selected revision", protocol.ErrInvalid)
	}
	expected := metadata.Sources[index]
	query := memoryQueryString(key.Scope, key.Workspace)
	query.Set("revision", strconv.FormatUint(revision, 10))
	data, err := c.call(ctx, http.MethodGet, "/v1/memory/"+key.ID+"/sources/"+strconv.Itoa(index)+"?"+query.Encode(), nil)
	if err != nil {
		return protocol.MemorySourceRecord{}, err
	}
	var source protocol.MemorySourceRecord
	if err := json.Unmarshal(data, &source); err != nil {
		return source, err
	}
	ref := source.Source
	if ref != expected {
		return source, fmt.Errorf("%w: memory source differs from the selected note revision", protocol.ErrProtocol)
	}
	if key.Scope == "workspace" && ref.Workspace != key.Workspace {
		return source, fmt.Errorf("%w: memory source escaped project scope", protocol.ErrProtocol)
	}
	if len(source.Note) != 0 {
		if ref.GoalID == "" || fmt.Sprintf("%x", sha256.Sum256(source.Note)) != ref.SHA256 {
			return source, fmt.Errorf("%w: memory note source differs from its pin", protocol.ErrProtocol)
		}
	} else if source.Intent != nil {
		if ref.RunID != "" || source.Intent.Change.Workspace != ref.Workspace || source.Intent.Reference() != (protocol.IntentReference{ID: ref.IntentID, Revision: ref.Revision, SHA256: ref.SHA256}) {
			return source, fmt.Errorf("%w: memory intent source differs from its pin", protocol.ErrProtocol)
		}
	} else {
		raw, err := json.Marshal(source.Event)
		if err != nil || source.Event.RunID != ref.RunID || source.Event.Sequence != ref.Sequence ||
			fmt.Sprintf("%x", sha256.Sum256(raw)) != ref.SHA256 {
			return source, fmt.Errorf("%w: memory event source differs from its pin", protocol.ErrProtocol)
		}
	}
	return source, nil
}
