package core

import (
	"crypto/sha256"
	"fmt"

	"github.com/bivlabs/biv/core/internal/provider"
)

type ModelRequest struct {
	Turn                   int                  `json:"turn"`
	Attempt                int                  `json:"attempt,omitempty"`
	Cache                  provider.CachePolicy `json:"cache"`
	Reasoning              provider.Reasoning   `json:"reasoning,omitzero"`
	CommonMemorySHA256     string               `json:"common_memory_sha256,omitempty"`
	SystemSHA256           string               `json:"system_sha256"`
	ToolsSHA256            string               `json:"tools_sha256"`
	SystemBytes            int                  `json:"system_bytes"`
	ToolsJSONBytes         int                  `json:"tools_json_bytes"`
	MessagesJSONBytes      int                  `json:"messages_json_bytes"`
	MessageCount           int                  `json:"message_count"`
	MessagesSHA256         string               `json:"messages_sha256,omitempty"`
	CacheKeySHA256         string               `json:"cache_key_sha256,omitempty"`
	PreviousMessagesSHA256 string               `json:"previous_messages_sha256,omitempty"`
	PreviousPrefixRetained *bool                `json:"previous_prefix_retained,omitempty"`
	CommonPrefixBytes      int                  `json:"common_message_prefix_bytes,omitempty"`
	WebSearch              bool                 `json:"web_search,omitempty"`
	ImageGeneration        bool                 `json:"image_generation,omitempty"`
}

func (m ModelRequest) withMessages(current, previous []byte, cacheKey string) ModelRequest {
	m.MessagesSHA256 = fmt.Sprintf("%x", sha256.Sum256(current))
	if m.Cache != provider.CacheProviderDefault {
		m.CacheKeySHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(cacheKey)))
	}
	if len(previous) != 0 {
		m.PreviousMessagesSHA256 = fmt.Sprintf("%x", sha256.Sum256(previous))
		limit := len(previous) - 1
		for m.CommonPrefixBytes < limit && m.CommonPrefixBytes < len(current) &&
			current[m.CommonPrefixBytes] == previous[m.CommonPrefixBytes] {
			m.CommonPrefixBytes++
		}
		retained := m.CommonPrefixBytes == limit
		m.PreviousPrefixRetained = &retained
	}
	return m
}

type ModelMetrics struct {
	Turn        int            `json:"turn"`
	Attempt     int            `json:"attempt,omitempty"`
	DurationMS  int64          `json:"duration_ms"`
	FirstTextMS *int64         `json:"first_text_ms"`
	Succeeded   bool           `json:"succeeded"`
	Recovered   *RecoveredFrom `json:"recovered,omitempty"`
}
