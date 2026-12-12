package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
)

type Instruction struct {
	RequestID  string      `json:"request_id"`
	Text       string      `json:"text"`
	Images     []ImageRef  `json:"images,omitempty"`
	OwnerInput *OwnerInput `json:"owner_input,omitempty"`
}

func (i Instruction) Validate() error {
	if err := ValidateImages(i.Images); err != nil {
		return err
	}
	if err := i.OwnerInput.Validate(i.Text); err != nil {
		return err
	}
	if err := ValidateID(i.RequestID); err != nil {
		return err
	}
	if strings.TrimSpace(i.Text) == "" && len(i.Images) == 0 || len(i.Text) > 64<<10 {
		return fmt.Errorf("%w: instruction needs text or images, with text at most 64 KiB", ErrInvalid)
	}
	return nil
}

type InstructionReceipt struct {
	RunID     string `json:"run_id"`
	RequestID string `json:"request_id"`
	Sequence  uint64 `json:"sequence"`
	raw       json.RawMessage
}

func (r *InstructionReceipt) UnmarshalJSON(data []byte) error {
	type fields InstructionReceipt
	var decoded fields
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("%w: instruction receipt: %w", ErrProtocol, err)
	}
	if !safeID.MatchString(decoded.RunID) || !safeID.MatchString(decoded.RequestID) || decoded.Sequence == 0 {
		return fmt.Errorf("%w: missing instruction receipt identity or sequence", ErrProtocol)
	}
	*r = InstructionReceipt(decoded)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r InstructionReceipt) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		return nil, fmt.Errorf("%w: missing instruction receipt", ErrProtocol)
	}
	return r.raw, nil
}
