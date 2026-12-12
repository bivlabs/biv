package modelroster

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"unicode"
	"unicode/utf8"
)

var (
	ErrInvalid       = errors.New("invalid model roster")
	ErrConfiguration = errors.New("model roster configuration unavailable")
)

const (
	ProfileDirectory  = "models-roster"
	stateFile         = "state.json"
	MaxModels         = 32
	MaxModelBytes     = 256
	maxDocumentBytes  = 64 << 10
	initializedMarker = "models-roster-v1\n"
)

var Providers = []string{"openai", "anthropic"}

type Document struct {
	Version   int                 `json:"version"`
	Providers map[string][]string `json:"providers"`
}

func Empty() Document {
	document := Document{Version: 1, Providers: make(map[string][]string, len(Providers))}
	for _, name := range Providers {
		document.Providers[name] = []string{}
	}
	return document
}

func Normalize(input Document) (Document, error) {
	if input.Version != 1 || input.Providers == nil {
		return Document{}, fmt.Errorf("%w: version must be 1 with a providers object", ErrInvalid)
	}
	document := Empty()
	for name, models := range input.Providers {
		if !slices.Contains(Providers, name) {
			return Document{}, fmt.Errorf("%w: unknown provider %q", ErrInvalid, name)
		}
		if len(models) > MaxModels {
			return Document{}, fmt.Errorf("%w: at most %d models per provider", ErrInvalid, MaxModels)
		}
		seen := make(map[string]bool, len(models))
		for _, model := range models {
			if !validModel(model) {
				return Document{}, fmt.Errorf("%w: model ID must be 1-%d bytes of printable UTF-8", ErrInvalid, MaxModelBytes)
			}
			if seen[model] {
				return Document{}, fmt.Errorf("%w: duplicate model %q", ErrInvalid, model)
			}
			seen[model] = true
		}
		document.Providers[name] = append([]string{}, models...)
	}
	return document, nil
}

func validModel(model string) bool {
	if len(model) == 0 || len(model) > MaxModelBytes || !utf8.ValidString(model) {
		return false
	}
	for _, r := range model {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func decodeRoster(data []byte) (Document, error) {
	var stored Document
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&stored); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return Document{}, errors.Join(ErrConfiguration, err)
	}
	document, err := Normalize(stored)
	if err != nil {
		return Document{}, errors.Join(ErrConfiguration, err)
	}
	return document, nil
}

func equal(a, b Document) bool {
	for _, name := range Providers {
		if !slices.Equal(a.Providers[name], b.Providers[name]) {
			return false
		}
	}
	return true
}
