package protocol

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrSubscriptionRoute = errors.New("the pinned default must be a subscription route; an API-key route is chosen per task")

type ModelDefault struct {
	Provider string `json:"provider"`
	Auth     string `json:"auth"`
	Model    string `json:"model"`
	Effort   string `json:"effort,omitempty"`
}

func (d ModelDefault) Validate() error {
	if d.Provider != "openai" && d.Provider != "anthropic" {
		return fmt.Errorf("%w: pinned default provider must be openai or anthropic", ErrInvalid)
	}
	if d.Auth != "oauth" {
		return ErrSubscriptionRoute
	}
	if d.Model == "" || len(d.Model) > 256 || !utf8.ValidString(d.Model) ||
		strings.ContainsFunc(d.Model, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("%w: pinned default model must be 1-256 bytes without whitespace", ErrInvalid)
	}
	if len(d.Effort) > 64 || strings.ContainsFunc(d.Effort, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_'
	}) {
		return fmt.Errorf("%w: pinned default effort must be a provider effort identifier", ErrInvalid)
	}
	return nil
}
