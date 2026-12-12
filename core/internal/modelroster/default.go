package modelroster

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

var (
	ErrInvalidDefault   = errors.New("invalid pinned model default")
	ErrSubscriptionOnly = fmt.Errorf("%w: the pinned default must be a subscription route (auth oauth); an API-key route is chosen per task", ErrInvalidDefault)
)

const (
	defaultFile    = "default.json"
	maxEffortBytes = 64
)

type Default struct {
	Provider string `json:"provider"`
	Auth     string `json:"auth"`
	Model    string `json:"model"`
	Effort   string `json:"effort,omitempty"`
}

type defaultDocument struct {
	Version int      `json:"version"`
	Default *Default `json:"default"`
}

func NormalizeDefault(input Default) (Default, error) {
	if !slices.Contains(Providers, input.Provider) {
		return Default{}, fmt.Errorf("%w: unknown provider %q", ErrInvalidDefault, input.Provider)
	}
	if input.Auth != "oauth" {
		return Default{}, ErrSubscriptionOnly
	}
	if !validModel(input.Model) {
		return Default{}, fmt.Errorf("%w: model ID must be 1-%d bytes of printable UTF-8", ErrInvalidDefault, MaxModelBytes)
	}
	if input.Effort != "" && !ValidEffort(input.Effort) {
		return Default{}, fmt.Errorf("%w: effort must be a provider effort identifier of at most %d bytes", ErrInvalidDefault, maxEffortBytes)
	}
	return input, nil
}

func decodeDefault(data []byte) (*Default, error) {
	var stored defaultDocument
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&stored); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || stored.Version != 1 {
		return nil, errors.Join(ErrConfiguration, err)
	}
	if stored.Default == nil {
		return nil, nil
	}
	pinned, err := NormalizeDefault(*stored.Default)
	if err != nil {
		return nil, errors.Join(ErrConfiguration, err)
	}
	return &pinned, nil
}
