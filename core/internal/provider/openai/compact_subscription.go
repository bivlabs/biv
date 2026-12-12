package openai

import (
	"context"
	"encoding/json"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (c *Client) compactSubscription(ctx context.Context, input provider.Input, wire request, endpoint string) (provider.Compacted, error) {
	trigger, reason, phase := "auto", "context_limit", "pre_turn"
	switch input.CompactReason {
	case "", "requested":
		trigger, reason = "manual", "user_requested"
	case "prefix_changed":
		reason = "comp_hash_changed"
	}
	if input.CompactMidTurn {
		phase = "mid_turn"
	}
	metadata, err := json.Marshal(struct {
		RequestKind string `json:"request_kind"`
		Compaction  struct {
			Trigger        string `json:"trigger"`
			Reason         string `json:"reason"`
			Implementation string `json:"implementation"`
			Phase          string `json:"phase"`
			Strategy       string `json:"strategy"`
		} `json:"compaction"`
	}{
		RequestKind: "compaction",
		Compaction: struct {
			Trigger        string `json:"trigger"`
			Reason         string `json:"reason"`
			Implementation string `json:"implementation"`
			Phase          string `json:"phase"`
			Strategy       string `json:"strategy"`
		}{trigger, reason, "responses_compaction_v2", phase, "memento"},
	})
	if err != nil {
		return provider.Compacted{}, provider.ErrInvalidInput
	}
	wire.ClientMetadata = map[string]string{"x-codex-turn-metadata": string(metadata)}
	wire.Input = append(wire.Input, inputItem{Type: "compaction_trigger"})
	turn, err := c.completeRequest(ctx, input, wire, endpoint, nil, true)
	result := provider.Compacted{Usage: turn.Usage}
	if err != nil {
		return result, err
	}
	if turn.Native == nil || turn.Text != "" || len(turn.ToolCalls) != 0 {
		return result, provider.ErrCompaction
	}
	var compactItem json.RawMessage
	for _, raw := range turn.Native.Blocks {
		var item struct {
			Type      string `json:"type"`
			Encrypted string `json:"encrypted_content"`
		}
		if json.Unmarshal(raw, &item) != nil {
			return result, ErrProtocol
		}
		if item.Type == "compaction" || item.Type == "compaction_summary" {
			if compactItem != nil || item.Encrypted == "" {
				return result, provider.ErrCompaction
			}
			compactItem = raw
		}
	}
	if compactItem == nil {
		return result, provider.ErrCompaction
	}
	var blocks []json.RawMessage
	for _, source := range wire.Input {
		raw, err := json.Marshal(source)
		if err != nil {
			return result, provider.ErrInvalidInput
		}
		var item struct {
			Type string `json:"type"`
			Role string `json:"role"`
		}
		if json.Unmarshal(raw, &item) != nil {
			return result, provider.ErrInvalidInput
		}
		if item.Type == "message" && item.Role == "user" {
			blocks = append(blocks, raw)
		}
	}
	blocks = append(blocks, compactItem)
	result.Messages, err = compactedMessages(input, blocks)
	return result, err
}
