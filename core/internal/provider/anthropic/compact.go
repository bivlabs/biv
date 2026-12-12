package anthropic

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"

	"github.com/bivlabs/biv/core/internal/provider"
)

var _ provider.Compactor = (*Client)(nil)

func (c *Client) Compact(ctx context.Context, input provider.Input) (provider.Compacted, error) {
	input.WorkDisposition = false
	payload, err := buildRequest(input)
	if err != nil {
		return provider.Compacted{}, err
	}
	payload.Stream = false
	payload.Compaction = &compactionRequest{Type: "summarize"}
	req, err := newRequest(ctx, input.Credential, payload)
	if err != nil {
		return provider.Compacted{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return provider.Compacted{}, ctx.Err()
		}
		return provider.Compacted{}, errTransport
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return provider.Compacted{}, messageError(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (16<<20)+1))
	if ctx.Err() != nil {
		return provider.Compacted{}, ctx.Err()
	}
	if err != nil || len(data) > 16<<20 {
		return provider.Compacted{}, errProtocol
	}
	var result struct {
		Role       string            `json:"role"`
		Content    []json.RawMessage `json:"content"`
		StopReason string            `json:"stop_reason"`
		Usage      struct {
			Iterations []wireUsage `json:"iterations"`
		} `json:"usage"`
	}
	if json.Unmarshal(data, &result) != nil {
		return provider.Compacted{}, errProtocol
	}
	var compacted provider.Compacted
	compacted.Usage, err = compactionUsage(result.Usage.Iterations)
	if err != nil {
		return provider.Compacted{}, err
	}
	if result.Role != "assistant" || result.StopReason != "compaction" || len(result.Content) != 1 {
		return compacted, provider.ErrCompaction
	}
	var block contentBlock
	if json.Unmarshal(result.Content[0], &block) != nil || block.Type != "compaction" ||
		block.Signature == "" || block.Content == nil || *block.Content == "" {
		return compacted, provider.ErrCompaction
	}
	compacted.Messages = []provider.Message{{Role: provider.Assistant,
		Native: &provider.NativeState{Provider: provider.Anthropic, Blocks: result.Content}}}
	return compacted, nil
}

func compactionUsage(iterations []wireUsage) (provider.Usage, error) {
	if len(iterations) == 0 {
		return provider.Usage{}, nil
	}
	var sums [4]*int64
	for i, item := range iterations {
		if _, err := provider.ParseUsage(provider.Anthropic, item.Input, item.Output, item.CacheRead, item.CacheWrite); err != nil {
			return provider.Usage{}, errProtocol
		}
		for field, count := range []*int64{item.Input, item.Output, item.CacheRead, item.CacheWrite} {
			switch {
			case i == 0:
				sums[field] = count
			case count == nil || sums[field] == nil:
				sums[field] = nil
			case *count > math.MaxInt64-*sums[field]:
				return provider.Usage{}, errProtocol
			default:
				total := *sums[field] + *count
				sums[field] = &total
			}
		}
	}
	usage, err := provider.ParseUsage(provider.Anthropic, sums[0], sums[1], sums[2], sums[3])
	if err != nil {
		return provider.Usage{}, errProtocol
	}
	return usage, nil
}
