package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
)

type ModelQuery struct {
	Provider string
	Auth     string
	Model    string
}

func (q ModelQuery) Validate() error {
	switch q.Provider {
	case "openai", "anthropic":
	default:
		return fmt.Errorf("%w: model inspection requires openai or anthropic", ErrInvalid)
	}
	switch q.Auth {
	case "api-key", "oauth":
	default:
		return fmt.Errorf("%w: model inspection requires api-key or oauth", ErrInvalid)
	}
	if strings.TrimSpace(q.Model) == "" || len(q.Model) > 256 {
		return fmt.Errorf("%w: model inspection requires a model of 1..256 bytes", ErrInvalid)
	}
	return nil
}

type ModelInfo struct {
	Provider               string          `json:"provider"`
	Auth                   string          `json:"auth"`
	RequestedModel         string          `json:"requested_model"`
	Model                  string          `json:"model"`
	DisplayName            string          `json:"display_name,omitempty"`
	Description            string          `json:"description,omitempty"`
	DefaultReasoningEffort string          `json:"default_reasoning_effort,omitempty"`
	Priority               *int            `json:"priority,omitempty"`
	Visibility             string          `json:"visibility,omitempty"`
	Source                 string          `json:"source"`
	ContextWindowTokens    *int64          `json:"context_window_tokens"`
	MaxContextWindowTokens *int64          `json:"max_context_window_tokens"`
	MaxOutputTokens        *int64          `json:"max_output_tokens"`
	EffectiveInputPercent  *int64          `json:"effective_input_percent"`
	Counting               string          `json:"counting"`
	Lifecycle              string          `json:"lifecycle,omitempty"`
	Capabilities           json.RawMessage `json:"capabilities,omitempty"`
	ReasoningEfforts       []string        `json:"reasoning_efforts"`
	ThinkingTypes          []string        `json:"thinking_types"`
	Native                 json.RawMessage `json:"native"`
	raw                    json.RawMessage
}

func (m *ModelInfo) UnmarshalJSON(data []byte) error {
	type fields ModelInfo
	var decoded fields
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("%w: model metadata: %w", ErrProtocol, err)
	}
	if decoded.Model == "" || decoded.RequestedModel == "" || !json.Valid(decoded.Native) {
		return fmt.Errorf("%w: model metadata is missing identity or native data", ErrProtocol)
	}
	for _, value := range []*int64{decoded.ContextWindowTokens, decoded.MaxContextWindowTokens, decoded.MaxOutputTokens} {
		if value != nil && (*value < 1 || *value > 1<<30) {
			return fmt.Errorf("%w: invalid model limit", ErrProtocol)
		}
	}
	if decoded.ContextWindowTokens != nil && decoded.MaxContextWindowTokens != nil &&
		*decoded.ContextWindowTokens > *decoded.MaxContextWindowTokens {
		return fmt.Errorf("%w: inconsistent model context limits", ErrProtocol)
	}
	if decoded.EffectiveInputPercent != nil && (*decoded.EffectiveInputPercent < 1 || *decoded.EffectiveInputPercent > 100) {
		return fmt.Errorf("%w: invalid effective input percentage", ErrProtocol)
	}
	*m = ModelInfo(decoded)
	m.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (m ModelInfo) MarshalJSON() ([]byte, error) {
	if len(m.raw) == 0 {
		return nil, fmt.Errorf("%w: missing model metadata receipt", ErrProtocol)
	}
	return m.raw, nil
}
