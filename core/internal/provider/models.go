package provider

import (
	"context"
	"encoding/json"
	"fmt"
)

type ModelInfo struct {
	Provider               Name            `json:"provider"`
	Auth                   AuthMode        `json:"auth"`
	RequestedModel         string          `json:"requested_model"`
	Model                  string          `json:"model"`
	Source                 string          `json:"source"`
	DisplayName            string          `json:"display_name,omitempty"`
	Description            string          `json:"description,omitempty"`
	DefaultReasoningEffort string          `json:"default_reasoning_effort,omitempty"`
	Priority               *int            `json:"priority,omitempty"`
	Visibility             string          `json:"visibility,omitempty"`
	ContextWindowTokens    *int64          `json:"context_window_tokens"`
	MaxContextWindowTokens *int64          `json:"max_context_window_tokens"`
	MaxOutputTokens        *int64          `json:"max_output_tokens"`
	EffectiveInputPercent  *int64          `json:"effective_input_percent"`
	Counting               TokenCountKind  `json:"counting"`
	Lifecycle              string          `json:"lifecycle,omitempty"`
	Capabilities           json.RawMessage `json:"capabilities,omitempty"`
	ReasoningEfforts       []string        `json:"reasoning_efforts"`
	ThinkingTypes          []string        `json:"thinking_types"`
	Native                 json.RawMessage `json:"native"`
}

type ModelInspector interface {
	DescribeModel(context.Context, string, Credential) (ModelInfo, error)
}

type ModelCatalog struct {
	Provider Name            `json:"provider"`
	Auth     AuthMode        `json:"auth"`
	Source   string          `json:"source"`
	Models   []ModelInfo     `json:"models"`
	Native   json.RawMessage `json:"native"`
}

type ModelCataloger interface {
	ModelCatalog(context.Context, Credential) (ModelCatalog, error)
}

type NameDescriber interface {
	DescribeName(model string) ModelInfo
}

type ToolResultLimiter interface {
	MaxToolResultBytes() int
}

func (info ModelInfo) Validate() error {
	if info.Model == "" || info.RequestedModel == "" || !json.Valid(info.Native) {
		return fmt.Errorf("%w: invalid model metadata", ErrInvalidInput)
	}
	for _, value := range []*int64{info.ContextWindowTokens, info.MaxContextWindowTokens, info.MaxOutputTokens} {
		if value != nil && (*value < 1 || *value > 1<<30) {
			return fmt.Errorf("%w: invalid reported model limit", ErrInvalidInput)
		}
	}
	if info.ContextWindowTokens != nil && info.MaxContextWindowTokens != nil &&
		*info.ContextWindowTokens > *info.MaxContextWindowTokens {
		return fmt.Errorf("%w: inconsistent model context limits", ErrInvalidInput)
	}
	if info.EffectiveInputPercent != nil && (*info.EffectiveInputPercent < 1 || *info.EffectiveInputPercent > 100) {
		return fmt.Errorf("%w: invalid effective input percentage", ErrInvalidInput)
	}
	return nil
}
