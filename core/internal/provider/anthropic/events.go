package anthropic

import "github.com/bivlabs/biv/core/internal/provider"

type wireUsage struct {
	Input      *int64 `json:"input_tokens"`
	Output     *int64 `json:"output_tokens"`
	CacheRead  *int64 `json:"cache_read_input_tokens"`
	CacheWrite *int64 `json:"cache_creation_input_tokens"`
}

func (u wireUsage) merge(previous provider.Usage) (provider.Usage, error) {
	var counts provider.TokenUsage
	if previous.Normalized != nil {
		counts = *previous.Normalized
	}
	if u.Input != nil {
		counts.OrdinaryInputTokens = u.Input
	}
	if u.Output != nil {
		counts.OutputTokens = u.Output
	}
	if u.CacheRead != nil {
		counts.CacheReadTokens = u.CacheRead
	}
	if u.CacheWrite != nil {
		counts.CacheWriteTokens = u.CacheWrite
	}
	return provider.ParseUsage(provider.Anthropic, counts.OrdinaryInputTokens,
		counts.OutputTokens, counts.CacheReadTokens, counts.CacheWriteTokens)
}

type streamEvent struct {
	Type    string `json:"type"`
	Index   *int   `json:"index"`
	Message *struct {
		Usage wireUsage `json:"usage"`
	} `json:"message"`
	ContentBlock *contentBlock `json:"content_block"`
	Delta        *struct {
		Type        string  `json:"type"`
		Text        *string `json:"text"`
		PartialJSON *string `json:"partial_json"`
		StopReason  *string `json:"stop_reason"`
		Thinking    *string `json:"thinking"`
		Signature   *string `json:"signature"`
	} `json:"delta"`
	Usage wireUsage `json:"usage"`
	Error struct {
		Type string `json:"type"`
	} `json:"error"`
}
