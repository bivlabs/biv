package protocol

import (
	"encoding/json"
	"fmt"
	"time"
)

type MemoryEntry struct {
	MemoryKey
	Revision     uint64          `json:"revision"`
	Content      string          `json:"content"`
	Retracted    bool            `json:"retracted"`
	Erased       bool            `json:"erased,omitempty"`
	Origin       MemoryOrigin    `json:"origin"`
	UpdatedAt    time.Time       `json:"updated_at"`
	Metadata     *MemoryMetadata `json:"metadata,omitempty"`
	RecallStatus string          `json:"recall_status,omitempty"`
	raw          json.RawMessage
}

func (e *MemoryEntry) UnmarshalJSON(data []byte) error {
	type fields MemoryEntry
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value.MemoryKey.Validate() != nil || value.Revision == 0 || value.Metadata.Validate() != nil {
		return fmt.Errorf("%w: invalid memory entry", ErrProtocol)
	}
	*e = MemoryEntry(value)
	e.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (e MemoryEntry) MarshalJSON() ([]byte, error) {
	if len(e.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original memory entry", ErrProtocol)
	}
	return e.raw, nil
}

type MemoryRecord struct {
	Revision uint64       `json:"revision"`
	Change   MemoryChange `json:"change"`
	Origin   MemoryOrigin `json:"origin"`
	Time     time.Time    `json:"time"`
	raw      json.RawMessage
}

func (r *MemoryRecord) UnmarshalJSON(data []byte) error {
	type fields MemoryRecord
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value.Revision == 0 || value.Change.Validate() != nil || value.Time.IsZero() {
		return fmt.Errorf("%w: invalid memory record", ErrProtocol)
	}
	*r = MemoryRecord(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r MemoryRecord) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original memory record", ErrProtocol)
	}
	return r.raw, nil
}

type MemorySnapshot struct {
	Revision  uint64            `json:"revision"`
	Entries   []MemoryEntry     `json:"entries"`
	Excluded  []MemoryExclusion `json:"excluded,omitempty"`
	Selection *MemorySelection  `json:"selection,omitempty"`
	raw       json.RawMessage
}

type MemorySelection struct {
	Strategy       string `json:"strategy"`
	Purpose        string `json:"purpose"`
	Query          string `json:"query"`
	Limit          int    `json:"limit"`
	ByteLimit      int    `json:"byte_limit"`
	Bytes          int    `json:"bytes"`
	ProfileEntries int    `json:"profile_entries"`
}

func (s *MemorySnapshot) UnmarshalJSON(data []byte) error {
	type fields MemorySnapshot
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if len(value.Entries) > 1024 || len(value.Excluded) > 1024 {
		return fmt.Errorf("%w: memory snapshot exceeds its bounds", ErrProtocol)
	}
	seen := map[MemoryKey]bool{}
	for _, entry := range value.Entries {
		if entry.Revision > value.Revision || seen[entry.MemoryKey] {
			return fmt.Errorf("%w: repeated or future memory entry", ErrProtocol)
		}
		seen[entry.MemoryKey] = true
	}
	for _, entry := range value.Excluded {
		if entry.MemoryKey.Validate() != nil || entry.Revision == 0 || entry.Revision > value.Revision || entry.Reason == "" {
			return fmt.Errorf("%w: invalid memory exclusion", ErrProtocol)
		}
	}
	*s = MemorySnapshot(value)
	s.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (s MemorySnapshot) MarshalJSON() ([]byte, error) {
	if len(s.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original memory snapshot", ErrProtocol)
	}
	return s.raw, nil
}

type MemorySourceRecord struct {
	Source  MemorySource    `json:"source"`
	Intent  *IntentRecord   `json:"intent,omitempty"`
	Event   *Event          `json:"event,omitempty"`
	Note    json.RawMessage `json:"note,omitempty"`
	Speaker string          `json:"speaker,omitempty"`
	raw     json.RawMessage
}

func (s *MemorySourceRecord) UnmarshalJSON(data []byte) error {
	type fields MemorySourceRecord
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	selected := 0
	for _, present := range []bool{value.Intent != nil, value.Event != nil, len(value.Note) != 0} {
		if present {
			selected++
		}
	}
	if value.Source.Validate() != nil || selected != 1 || len(value.Note) != 0 && value.Source.GoalID == "" {
		return fmt.Errorf("%w: invalid original memory source", ErrProtocol)
	}
	*s = MemorySourceRecord(value)
	s.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (s MemorySourceRecord) MarshalJSON() ([]byte, error) {
	if len(s.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original memory source record", ErrProtocol)
	}
	return s.raw, nil
}
