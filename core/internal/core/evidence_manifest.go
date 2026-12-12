package core

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
)

type ManifestPage struct {
	Manifest evidence.ManifestRef `json:"manifest"`
	Offset   int                  `json:"offset"`
	Entries  []evidence.Entry     `json:"entries"`
	Next     int                  `json:"next_offset"`
	EOF      bool                 `json:"eof"`
}

func (e *Engine) Manifest(ctx context.Context, id RunID, seq uint64, sha string, offset, limit int) (ManifestPage, error) {
	if err := ctx.Err(); err != nil {
		return ManifestPage{}, err
	}
	e.mu.Lock()
	if e.quarantinedRunLocked(id) {
		e.mu.Unlock()
		return ManifestPage{}, ErrQuarantined
	}
	active := e.runs[id]
	e.mu.Unlock()
	if active == nil {
		return ManifestPage{}, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.index.outputRedacted {
		return ManifestPage{}, fmt.Errorf("%w: source inventory was redacted", ErrNotFound)
	}
	event, err := j.eventLocked(seq)
	if err != nil {
		return ManifestPage{}, err
	}
	observations := []*evidence.Observation{event.Workspace}
	if c := event.Command; c != nil {
		observations = append(observations, &c.Before, c.After)
	}
	if r := event.Review; r != nil {
		observations = append(observations, &r.Target)
	}
	if t := event.CheckTree; t != nil {
		observations = append(observations, &t.Before, &t.After)
	}
	for _, o := range observations {
		if o == nil || !o.Complete {
			continue
		}
		for _, ref := range []*evidence.ManifestRef{o.Manifest, o.Artifacts} {
			if ref == nil || ref.SHA256 != sha {
				continue
			}
			if offset < 0 || offset > ref.Count || limit < 1 || limit > evidence.MaxEntries {
				return ManifestPage{}, fmt.Errorf("%w: invalid manifest page", ErrInvalid)
			}
			rows, err := evidence.ReadManifest(ctx, filepath.Join(e.config.Directory, "evidence-manifests"), *ref, offset, limit)
			if err != nil {
				return ManifestPage{}, err
			}
			if rows == nil {
				rows = []evidence.Entry{}
			}
			next := offset + len(rows)
			return ManifestPage{Manifest: *ref, Offset: offset, Entries: rows, Next: next, EOF: next == ref.Count}, nil
		}
	}
	return ManifestPage{}, fmt.Errorf("%w: no such complete manifest on this event", ErrNotFound)
}

var evidenceManifestDefinition = provider.Tool{
	Name:        "read_evidence_manifest",
	Description: "Read a bounded page of the original source or artifact inventory named by an evidence observation. source current reads this run; selected reads only the request's fixed source prefix. Entries are hashed file metadata, not live file contents. Continue with next_offset until eof.",
	Parameters:  json.RawMessage(`{"type":"object","properties":{"source":{"type":"string","enum":["current","selected"]},"sequence":{"type":"integer","minimum":1},"sha256":{"type":"string","pattern":"^[0-9a-f]{64}$"},"offset":{"type":"integer","minimum":0},"limit":{"type":"integer","minimum":1,"maximum":256}},"required":["source","sequence","sha256"],"additionalProperties":false}`),
}

func (r runTools) readEvidenceManifest(ctx context.Context, call provider.ToolCall) (string, error) {
	input := struct {
		Source   string `json:"source"`
		Sequence uint64 `json:"sequence"`
		SHA256   string `json:"sha256"`
		Offset   int    `json:"offset"`
		Limit    int    `json:"limit"`
	}{Limit: evidence.MaxEntries}
	if err := decodeToolCall(call, &input); err != nil {
		return "", err
	}
	id := r.run.ID
	switch input.Source {
	case "current":
	case "selected":
		id = r.run.Request.SourceRunID
		if id == "" || input.Sequence > r.run.Request.SourceSequence {
			return "", fmt.Errorf("%w: inventory is outside the selected source prefix", ErrInvalid)
		}
	default:
		return "", ErrInvalid
	}
	source, _, err := r.engine.Status(id)
	if err != nil {
		return "", err
	}
	if source.Request.Workspace != r.run.Request.Workspace {
		return "", fmt.Errorf("%w: inventory source belongs to another workspace", ErrInvalid)
	}
	page, err := r.engine.Manifest(ctx, id, input.Sequence, input.SHA256, input.Offset, input.Limit)
	return encodeRunTool(struct {
		RunID    RunID  `json:"run_id"`
		Sequence uint64 `json:"sequence"`
		ManifestPage
	}{id, input.Sequence, page}, err)
}
