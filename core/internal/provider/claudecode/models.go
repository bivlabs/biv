package claudecode

import (
	"encoding/json"
	"slices"

	"github.com/bivlabs/biv/core/internal/provider"
)

var _ provider.NameDescriber = (*Client)(nil)

var efforts = []string{"low", "medium", "high", "xhigh", "max"}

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
