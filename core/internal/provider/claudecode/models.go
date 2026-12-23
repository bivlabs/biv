package claudecode

import (
	"encoding/json"
	"regexp"
	"slices"

	"github.com/bivlabs/biv/core/internal/provider"
)

var _ provider.NameDescriber = (*Client)(nil)

var efforts = []string{"low", "medium", "high", "xhigh", "max"}

var olderRefused = regexp.MustCompile(`Claude Code [0-9.]+ (does not support this model|or later is required)`)

func tooOld(failure *provider.HTTPError, result string) *provider.HTTPError {
	if failure.ProviderCode == provider.ClaudeCodeTooOld || failure.Status == 400 && olderRefused.MatchString(result) {
		failure.Code, failure.ProviderCode = provider.ClaudeCodeTooOld, provider.ClaudeCodeTooOld
	}
	return failure
}

func (c *Client) DescribeName(model string) provider.ModelInfo {
	info := provider.ModelInfo{RequestedModel: model, Model: model, Source: "claude_code",
		ReasoningEfforts: slices.Clone(efforts), Native: json.RawMessage("{}")}
	c.mu.Lock()
	if window, ok := c.windows[model]; ok {
		info.ContextWindowTokens = &window
	}
	c.mu.Unlock()
	return info
}
