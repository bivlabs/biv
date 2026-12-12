package provider

import (
	"errors"
	"math"
)

var ErrInvalidUsage = errors.New("invalid provider usage counters")

func ParseUsage(name Name, input, output, cacheRead, cacheWrite *int64) (Usage, error) {
	normalized := &TokenUsage{
		OutputTokens: output, CacheReadTokens: cacheRead, CacheWriteTokens: cacheWrite,
	}
	usage := Usage{Normalized: normalized}
	for _, pair := range []struct {
		source *int64
		target *int64
	}{
		{input, &usage.InputTokens}, {output, &usage.OutputTokens},
		{cacheRead, &usage.CacheReadTokens}, {cacheWrite, &usage.CacheWriteTokens},
	} {
		if pair.source != nil {
			if *pair.source < 0 {
				return Usage{}, ErrInvalidUsage
			}
			*pair.target = *pair.source
			usage.Known = true
		}
	}
	switch name {
	case OpenAI:
		normalized.TotalInputTokens = input
		if input != nil {
			remaining := *input
			for _, count := range []*int64{cacheRead, cacheWrite} {
				if count != nil {
					if *count > remaining {
						return Usage{}, ErrInvalidUsage
					}
					remaining -= *count
				}
			}
			if cacheRead != nil && cacheWrite != nil {
				normalized.OrdinaryInputTokens = &remaining
			}
		}
	case Anthropic:
		normalized.OrdinaryInputTokens = input
		var total int64
		for _, count := range []*int64{input, cacheRead, cacheWrite} {
			if count != nil {
				if *count > math.MaxInt64-total {
					return Usage{}, ErrInvalidUsage
				}
				total += *count
			}
		}
		if input != nil && cacheRead != nil && cacheWrite != nil {
			normalized.TotalInputTokens = &total
		}
	default:
		return Usage{}, ErrInvalidUsage
	}
	return usage, nil
}
