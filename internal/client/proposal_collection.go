package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) CollectProposals(ctx context.Context, id string, extra ...protocol.Proposal) (protocol.ProposalCollection, error) {
	run, source, content, found, err := c.finalReply(ctx, id, nil)
	result := protocol.ProposalCollection{Run: run}
	if err != nil {
		return result, err
	}
	if !found {
		return result, fmt.Errorf("%w: missing final assistant text", protocol.ErrInvalid)
	}
	raw, err := json.Marshal(run)
	if err != nil {
		return result, err
	}
	var header struct {
		Request struct {
			Intent *protocol.IntentReference `json:"intent"`
		} `json:"request"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return result, err
	}
	result.Source = &source
	items, _, err := protocol.ParseProposals(content)
	if err != nil {
		return result, err
	}
	if len(items)+len(extra) <= 16 {
		items = append(items, extra...)
	}
	if len(items) == 0 {
		return result, nil
	}
	result.Found = true
	var intent protocol.IntentReference
	if header.Request.Intent != nil {
		if header.Request.Intent.Validate() != nil {
			return result, fmt.Errorf("%w: invalid admitted intent reference", protocol.ErrInvalid)
		}
		intent = *header.Request.Intent
	}
	data, err := json.Marshal(source)
	if err != nil {
		return result, err
	}
	input := protocol.ProposalReport{
		RequestID:      fmt.Sprintf("proposal_%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d", id, source.Sequence)))),
		Intent:         intent,
		NoIntent:       header.Request.Intent == nil,
		SourceSequence: source.Sequence,
		SourceSHA256:   fmt.Sprintf("%x", sha256.Sum256(data)),
		Items:          items,
	}
	event, err := c.RecordProposals(ctx, id, input)
	if err != nil {
		return result, err
	}
	result.Report = &event
	return result, nil
}

func (c *Client) finalReply(ctx context.Context, id string, visit func(protocol.Event)) (protocol.Run, protocol.Event, string, bool, error) {
	run, err := c.Snapshot(ctx, id)
	if err != nil {
		return run, protocol.Event{}, "", false, err
	}
	if run.State == protocol.Running {
		return run, protocol.Event{}, "", false, fmt.Errorf("%w: wait for the source run to end", protocol.ErrInvalid)
	}
	end := errors.New("final reply prefix read")
	var source protocol.Event
	var content string
	var toolCalls bool
	cursor, err := c.Events(ctx, id, 0, func(event protocol.Event) error {
		if event.Sequence > run.Sequence {
			return end
		}
		if visit != nil {
			visit(event)
		}
		if event.Kind != "message" {
			return nil
		}
		data, err := json.Marshal(event)
		if err != nil {
			return err
		}
		var body struct {
			Message struct {
				Role      string            `json:"role"`
				Content   string            `json:"content"`
				ToolCalls []json.RawMessage `json:"tool_calls"`
			} `json:"message"`
		}
		if err := json.Unmarshal(data, &body); err != nil {
			return err
		}
		if body.Message.Role == "assistant" {
			source, content, toolCalls = event, body.Message.Content, len(body.Message.ToolCalls) != 0
		}
		return nil
	})
	if err != nil && !errors.Is(err, end) {
		return run, protocol.Event{}, "", false, err
	}
	if cursor != run.Sequence {
		return run, protocol.Event{}, "", false, fmt.Errorf("%w: incomplete final reply prefix", protocol.ErrProtocol)
	}
	if source.Sequence == 0 || toolCalls {
		return run, protocol.Event{}, "", false, nil
	}
	return run, source, content, true, nil
}
