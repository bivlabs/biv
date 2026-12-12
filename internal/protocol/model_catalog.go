package protocol

import (
	"encoding/json"
	"fmt"
)

type ModelCatalogQuery struct {
	Provider string
	Auth     string
}

func (q ModelCatalogQuery) Validate() error {
	if ValidateAuthRoute(q.Provider, q.Auth) != nil {
		return fmt.Errorf("%w: model catalog requires openai or anthropic and oauth or api-key", ErrInvalid)
	}
	return nil
}

type ModelCatalog struct {
	Provider string          `json:"provider"`
	Auth     string          `json:"auth"`
	Source   string          `json:"source"`
	Models   []ModelInfo     `json:"models"`
	Native   json.RawMessage `json:"native"`
	Roster   []string        `json:"roster"`
	raw      json.RawMessage
}

func (c *ModelCatalog) UnmarshalJSON(data []byte) error {
	type fields ModelCatalog
	var decoded fields
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("%w: model catalog: %w", ErrProtocol, err)
	}
	if ValidateAuthRoute(decoded.Provider, decoded.Auth) != nil ||
		decoded.Models == nil || decoded.Source == "" || !json.Valid(decoded.Native) {
		return fmt.Errorf("%w: incomplete model catalog", ErrProtocol)
	}
	seen := make(map[string]bool, len(decoded.Models))
	for _, model := range decoded.Models {
		if model.Provider != decoded.Provider || model.Auth != decoded.Auth || seen[model.Model] {
			return fmt.Errorf("%w: inconsistent model catalog identity", ErrProtocol)
		}
		seen[model.Model] = true
	}
	rostered := make(map[string]bool, len(decoded.Roster))
	for _, model := range decoded.Roster {
		if model == "" || rostered[model] {
			return fmt.Errorf("%w: invalid model roster", ErrProtocol)
		}
		rostered[model] = true
	}
	*c = ModelCatalog(decoded)
	c.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (c ModelCatalog) MarshalJSON() ([]byte, error) {
	if len(c.raw) == 0 {
		return nil, fmt.Errorf("%w: missing model catalog receipt", ErrProtocol)
	}
	return c.raw, nil
}
