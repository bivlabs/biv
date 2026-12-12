package provider_test

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestReasoningRejectsCrossProviderAndInvalidBudgets(t *testing.T) {
	for _, tc := range []struct {
		provider provider.Name
		value    provider.Reasoning
	}{
		{provider.OpenAI, provider.Reasoning{Thinking: "adaptive"}},
		{provider.OpenAI, provider.Reasoning{BudgetTokens: 1024}},
		{provider.OpenAI, provider.Reasoning{Effort: "high\ninjected"}},
		{provider.Anthropic, provider.Reasoning{Effort: "none"}},
		{provider.Anthropic, provider.Reasoning{Thinking: "enabled"}},
		{provider.Anthropic, provider.Reasoning{Thinking: "enabled", BudgetTokens: 4096}},
		{provider.Anthropic, provider.Reasoning{Thinking: "adaptive", BudgetTokens: 1024}},
	} {
		if err := tc.value.Validate(tc.provider, 4096); err == nil {
			t.Errorf("invalid setting accepted: %+v", tc)
		}
	}
}
