package processes

import (
	"time"
	"unicode"
	"unicode/utf8"
)

const MaxSecretBytes = 1023

type SecretPrompt struct {
	ID        string    `json:"id"`
	ProcessID string    `json:"process_id"`
	Owner     Owner     `json:"owner"`
	Sequence  uint64    `json:"sequence"`
	SHA256    string    `json:"sha256"`
	Preview   []byte    `json:"preview"`
	ExpiresAt time.Time `json:"expires_at"`
}

type SecretInput struct {
	RequestID string `json:"request_id"`
	PromptID  string `json:"prompt_id"`
	Sequence  uint64 `json:"sequence"`
	SHA256    string `json:"sha256"`
	Data      []byte `json:"data"`
}

func (input SecretInput) Validate() error {
	if !safeID.MatchString(input.RequestID) || !safeID.MatchString(input.PromptID) ||
		input.Sequence == 0 || len(input.SHA256) != 64 || len(input.Data) == 0 ||
		len(input.Data) > MaxSecretBytes || !utf8.Valid(input.Data) {
		return ErrInvalid
	}
	for data := input.Data; len(data) != 0; {
		r, n := utf8.DecodeRune(data)
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ErrInvalid
		}
		data = data[n:]
	}
	return nil
}

type SecretReceipt struct {
	RequestID string `json:"request_id"`
	PromptID  string `json:"prompt_id"`
	Sequence  uint64 `json:"prompt_sequence"`
	SHA256    string `json:"prompt_sha256"`
	State     string `json:"state"`
}
