package provider

import "fmt"

type Reasoning struct {
	Effort       string `json:"effort,omitempty"`
	Thinking     string `json:"thinking,omitempty"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

func (r Reasoning) Validate(name Name, maxTokens int) error {
	if len(r.Effort) > 64 {
		return fmt.Errorf("%w: effort exceeds 64 bytes", ErrInvalidInput)
	}
	for _, ch := range r.Effort {
		if ch < 'a' || ch > 'z' {
			if ch != '-' && ch != '_' && (ch < '0' || ch > '9') {
				return fmt.Errorf("%w: effort must be a provider effort identifier", ErrInvalidInput)
			}
		}
	}
	if name == Anthropic {
		switch r.Effort {
		case "", "low", "medium", "high", "xhigh", "max":
		default:
			return fmt.Errorf("%w: unsupported Anthropic effort value", ErrInvalidInput)
		}
	} else if r.Thinking != "" || r.BudgetTokens != 0 {
		return fmt.Errorf("%w: thinking configuration requires Anthropic", ErrInvalidInput)
	}
	switch r.Thinking {
	case "", "adaptive", "disabled", "between_tools":
		if r.BudgetTokens != 0 {
			return fmt.Errorf("%w: a thinking budget requires enabled thinking", ErrInvalidInput)
		}
	case "enabled":
		if r.BudgetTokens < 1024 || maxTokens != 0 && r.BudgetTokens >= maxTokens {
			return fmt.Errorf("%w: enabled thinking needs a budget of at least 1024 and below max_tokens", ErrInvalidInput)
		}
	default:
		return fmt.Errorf("%w: thinking must be adaptive, enabled, disabled or between_tools", ErrInvalidInput)
	}
	return nil
}
