package memory

import (
	"fmt"
	"time"
)

const (
	OutdatedNewerNote   = "newer_note"
	OutdatedFileChanged = "file_changed"
	OutdatedFileGone    = "file_gone"
)

const outdatedProjectionNote = `A record marked "outdated" quotes a workspace file that changed or is gone since it was read; ` +
	"read that file again before relying on the record.\n"

func OutdatedProjectionNote(entries []Entry) string {
	for _, entry := range entries {
		if entry.Outdated != "" {
			return outdatedProjectionNote
		}
	}
	return ""
}

func NewerNote(history []Record) (Record, bool) {
	if len(history) < 2 {
		return Record{}, false
	}
	latest := history[len(history)-1]
	if !outdatedTyped(latest) || latest.Change.Metadata.State != "unresolved" {
		return Record{}, false
	}
	for i := len(history) - 2; i >= 0; i-- {
		record := history[i]
		switch {
		case !outdatedTyped(record):
			return Record{}, false
		case record.Change.Metadata.State == "active":
			return record, true
		}
	}
	return Record{}, false
}

func outdatedTyped(record Record) bool {
	meta := record.Change.Metadata
	return !record.Change.Retract && meta.Typed() && meta.Type != MarkType
}

func FileMarkKept(meta *Metadata, modified time.Time) bool {
	return meta != nil && meta.KeptAt != nil && (modified.IsZero() || !modified.After(*meta.KeptAt))
}

func KeepChange(current Entry, history []Record, at time.Time) (Change, error) {
	if current.Retracted || current.Erased || !current.Metadata.Typed() || current.Metadata.Type == MarkType {
		return Change{}, fmt.Errorf("%w: only a live typed record is kept", ErrConflict)
	}
	content, meta := current.Content, current.Metadata.clone()
	if prior, ok := NewerNote(history); ok {
		content, meta = prior.Change.Content, prior.Change.Metadata.clone()
	}
	kept := at.UTC()
	meta.KeptAt = &kept
	return Change{Key: current.Key, ExpectedRevision: current.Revision, Content: content, Metadata: meta}, nil
}
