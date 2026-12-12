package protocol

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
	"unicode"
	"unicode/utf8"
)

const MaxSecretBytes = 1023

type SecretPrompt struct {
	ID        string `json:"id"`
	ProcessID string `json:"process_id"`
	Owner     struct {
		RunID     string `json:"run_id"`
		SessionID string `json:"session_id"`
		Workspace string `json:"workspace"`
	} `json:"owner"`
	Sequence  uint64    `json:"sequence"`
	SHA256    string    `json:"sha256"`
	Preview   []byte    `json:"preview"`
	ExpiresAt time.Time `json:"expires_at"`
	raw       json.RawMessage
}

func (p *SecretPrompt) UnmarshalJSON(data []byte) error {
	type fields SecretPrompt
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: private prompt record", ErrProtocol)
	}
	identity := SecretSubmission{RequestID: "validation", PromptID: value.ID, Sequence: value.Sequence, SHA256: value.SHA256}
	if identity.Validate() != nil || ValidateID(value.ProcessID) != nil || ValidateID(value.Owner.RunID) != nil ||
		ValidateID(value.Owner.SessionID) != nil || (DraftKey{Workspace: value.Owner.Workspace}).Validate() != nil ||
		value.ExpiresAt.IsZero() || len(value.Preview) > 4096 {
		return fmt.Errorf("%w: invalid private prompt identity", ErrProtocol)
	}
	*p = SecretPrompt(value)
	p.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (p SecretPrompt) MarshalJSON() ([]byte, error) {
	if len(p.raw) == 0 {
		return nil, fmt.Errorf("%w: missing private prompt receipt", ErrProtocol)
	}
	return p.raw, nil
}

type SecretSubmission struct {
	RequestID string `json:"request_id"`
	PromptID  string `json:"prompt_id"`
	Sequence  uint64 `json:"sequence"`
	SHA256    string `json:"sha256"`
}

func (s SecretSubmission) Validate() error {
	hash, err := hex.DecodeString(s.SHA256)
	if ValidateID(s.RequestID) != nil || ValidateID(s.PromptID) != nil ||
		s.Sequence == 0 || err != nil || len(hash) != 32 {
		return fmt.Errorf("%w: exact private prompt identity is required", ErrInvalid)
	}
	return nil
}

func ValidateSecretValue(data []byte) error {
	if len(data) == 0 || len(data) > MaxSecretBytes || !utf8.Valid(data) {
		return fmt.Errorf("%w: private input must be 1..1023 UTF-8 bytes", ErrInvalid)
	}
	for len(data) != 0 {
		r, n := utf8.DecodeRune(data)
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return fmt.Errorf("%w: private input must be one line without control characters", ErrInvalid)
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

func DecodeSecretReceipt(event ProcessEvent) (SecretReceipt, error) {
	data, err := json.Marshal(event)
	if err != nil {
		return SecretReceipt{}, err
	}
	var fields struct {
		Secret *SecretReceipt  `json:"secret"`
		Input  json.RawMessage `json:"input"`
		Data   json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &fields) != nil || event.Kind != "secret_input" || fields.Secret == nil ||
		len(fields.Input) != 0 || len(fields.Data) != 0 {
		return SecretReceipt{}, fmt.Errorf("%w: invalid private input receipt", ErrProtocol)
	}
	s := *fields.Secret
	if (SecretSubmission{s.RequestID, s.PromptID, s.Sequence, s.SHA256}).Validate() != nil ||
		s.Sequence >= event.Sequence || s.State != "attempted" && s.State != "written" && s.State != "failed" {
		return SecretReceipt{}, fmt.Errorf("%w: private receipt identity or state differs", ErrProtocol)
	}
	return s, nil
}
