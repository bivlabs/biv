package core

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

var commandRangeDefinition = provider.Tool{Name: "read_command_output",
	Description: "Read exact combined stdout/stderr bytes from a finalized run_command output_ref in this run or the selected source prefix. Use next_offset_bytes to continue; gap identifies bytes not retained.",
	Parameters:  json.RawMessage(`{"type":"object","properties":{"source":{"type":"string","enum":["current","selected"]},"sequence":{"type":"integer","minimum":1},"sha256":{"type":"string","pattern":"^[0-9a-f]{64}$"},"offset_bytes":{"type":"integer","minimum":0},"limit_bytes":{"type":"integer","minimum":1,"maximum":65536}},"required":["source","sequence","sha256"],"additionalProperties":false}`)}

type outputQuery struct {
	Source   string `json:"source"`
	Sequence uint64 `json:"sequence"`
	SHA256   string `json:"sha256"`
	Offset   int64  `json:"offset_bytes"`
	Limit    int    `json:"limit_bytes"`
}

type outputSpan struct {
	Start int64 `json:"start_bytes"`
	End   int64 `json:"end_bytes"`
}

type outputRange struct {
	RunID    RunID                  `json:"run_id"`
	Ref      tools.CommandOutputRef `json:"output_ref"`
	State    string                 `json:"capture_state"`
	Offset   int64                  `json:"offset_bytes"`
	Next     int64                  `json:"next_offset_bytes"`
	Total    int64                  `json:"total_bytes"`
	Data     []byte                 `json:"data_base64"`
	Text     *string                `json:"text,omitempty"`
	EOF      bool                   `json:"eof"`
	Retained []outputSpan           `json:"retained_spans,omitempty"`
	Omitted  []outputSpan           `json:"omitted_spans,omitempty"`
	Gap      *outputSpan            `json:"gap,omitempty"`
}

var errOutputNotRetained = errors.New("output_not_retained")

func (r runTools) readCommandOutput(ctx context.Context, call provider.ToolCall) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	q := outputQuery{Limit: commandChunkSize}
	if err := decodeToolCall(call, &q); err != nil {
		return "", err
	}
	if q.Sequence == 0 || q.Offset < 0 || q.Limit <= 0 || q.Limit > commandChunkSize || len(q.SHA256) != sha256.Size*2 {
		return "", ErrInvalid
	}
	id := r.run.ID
	switch q.Source {
	case "current":
	case "selected":
		id = r.run.Request.SourceRunID
		if id == "" || q.Sequence > r.run.Request.SourceSequence {
			return "", ErrInvalid
		}
	default:
		return "", ErrInvalid
	}
	e := r.engine
	e.mu.Lock()
	if e.quarantinedRunLocked(id) {
		e.mu.Unlock()
		return "", ErrQuarantined
	}
	active := e.runs[id]
	e.mu.Unlock()
	if active == nil {
		return "", ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.run.ID != id || j.run.Request.Workspace != r.run.Request.Workspace {
		return "", ErrInvalid
	}
	if j.index.outputRedacted {
		return "", errOutputNotRetained
	}
	if q.Sequence > j.run.Sequence {
		return "", errOutputNotRetained
	}
	event, err := j.eventLocked(q.Sequence)
	if err != nil {
		return "", err
	}
	m := event.OutputManifest
	if event.Kind != "command_output_finalized" || m == nil {
		return "", errOutputNotRetained
	}
	if event.RunID != id || m.CaptureID == "" || m.SHA256 != q.SHA256 || q.Offset > m.TotalBytes {
		return "", ErrInvalid
	}
	res, err := m.readRange(j, q)
	return encodeRunTool(res, err)
}

func (m CommandOutputManifest) readRange(j *journal, q outputQuery) (outputRange, error) {
	res := outputRange{RunID: j.run.ID, Ref: tools.CommandOutputRef{Sequence: q.Sequence, SHA256: m.SHA256, TotalBytes: m.TotalBytes},
		State: m.CaptureState, Offset: q.Offset, Next: q.Offset, Total: m.TotalBytes, Data: []byte{}}
	var end int64
	var previous uint64
	for _, chunk := range m.Chunks {
		if chunk.Sequence <= previous || chunk.Sequence >= q.Sequence || chunk.Offset < end || chunk.Size < 1 || chunk.Size > commandChunkSize || chunk.Offset > m.TotalBytes-int64(chunk.Size) {
			return outputRange{}, ErrInvalid
		}
		if chunk.Offset > end {
			res.Omitted = append(res.Omitted, outputSpan{end, chunk.Offset})
		}
		if chunk.Offset > end || len(res.Retained) == 0 {
			res.Retained = append(res.Retained, outputSpan{Start: chunk.Offset})
		}
		previous, end = chunk.Sequence, chunk.Offset+int64(chunk.Size)
		res.Retained[len(res.Retained)-1].End = end
		if res.Next < chunk.Offset || res.Next >= end || len(res.Data) == q.Limit {
			continue
		}
		event, err := j.eventLocked(chunk.Sequence)
		if err != nil {
			return outputRange{}, err
		}
		b := event.OutputChunk
		if event.Kind != "command_output_chunk" || event.RunID != j.run.ID || b == nil || b.CaptureID != m.CaptureID || b.ToolCallID != m.ToolCallID || b.Offset != chunk.Offset || b.Size != chunk.Size || len(b.Data) != base64.StdEncoding.EncodedLen(chunk.Size) {
			return outputRange{}, ErrInvalid
		}
		data, err := base64.StdEncoding.DecodeString(b.Data)
		if err != nil || len(data) != chunk.Size {
			return outputRange{}, ErrInvalid
		}
		hash := sha256.Sum256(data)
		if hex.EncodeToString(hash[:]) != chunk.SHA256 {
			return outputRange{}, fmt.Errorf("%w: command chunk digest mismatch", ErrInvalid)
		}
		start := int(res.Next - chunk.Offset)
		part := data[start:min(chunk.Size, start+q.Limit-len(res.Data))]
		res.Data = append(res.Data, part...)
		res.Next += int64(len(part))
	}
	if end < m.TotalBytes {
		res.Omitted = append(res.Omitted, outputSpan{end, m.TotalBytes})
	}
	if (m.CaptureState != "complete" && m.CaptureState != "partial") || (m.CaptureState == "complete" && len(res.Omitted) > 0) {
		return outputRange{}, ErrInvalid
	}
	for _, span := range res.Omitted {
		if q.Offset >= span.Start && q.Offset < span.End {
			res.Gap = &span
			res.Next = span.End
			break
		}
	}
	if res.Gap == nil && utf8.Valid(res.Data) {
		text := string(res.Data)
		res.Text = &text
	}
	res.EOF = res.Next == m.TotalBytes
	return res, nil
}
