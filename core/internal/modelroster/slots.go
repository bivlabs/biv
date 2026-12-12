package modelroster

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
)

var ErrInvalidSlots = errors.New("invalid model slots")

const (
	slotsFile = "slots.json"
	MaxSlots  = 16
)

var slotName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func ValidSlotName(name string) bool { return slotName.MatchString(name) }

type Choice struct {
	Provider string `json:"provider"`
	Auth     string `json:"auth"`
	Model    string `json:"model"`
	Effort   string `json:"effort,omitempty"`
}

type Slot struct {
	Name     string  `json:"name"`
	Primary  Choice  `json:"primary"`
	Fallback *Choice `json:"fallback,omitempty"`
	SwitchAt int     `json:"switch_at_percent"`
	StopAt   int     `json:"stop_at_percent"`
}

type slotsDocument struct {
	Version int    `json:"version"`
	Slots   []Slot `json:"slots"`
}

func normalizeChoice(choice Choice) (Choice, error) {
	normalized, err := NormalizeDefault(Default(choice))
	if err != nil {
		return Choice{}, fmt.Errorf("%w: %w", ErrInvalidSlots, err)
	}
	return Choice(normalized), nil
}

func NormalizeSlots(input []Slot) ([]Slot, error) {
	if len(input) > MaxSlots {
		return nil, fmt.Errorf("%w: at most %d slots", ErrInvalidSlots, MaxSlots)
	}
	slots := make([]Slot, 0, len(input))
	seen := make(map[string]bool, len(input))
	for _, slot := range input {
		if !ValidSlotName(slot.Name) || seen[slot.Name] {
			return nil, fmt.Errorf("%w: slot names are distinct, lowercase and at most 32 bytes", ErrInvalidSlots)
		}
		seen[slot.Name] = true
		primary, err := normalizeChoice(slot.Primary)
		if err != nil {
			return nil, err
		}
		slot.Primary = primary
		if slot.Fallback != nil {
			fallback, err := normalizeChoice(*slot.Fallback)
			if err != nil {
				return nil, err
			}
			if fallback.Provider == primary.Provider {
				return nil, fmt.Errorf("%w: slot %s falls back to another provider, not another %s model", ErrInvalidSlots, slot.Name, primary.Provider)
			}
			slot.Fallback = &fallback
		}
		if slot.StopAt < 0 || slot.StopAt > slot.SwitchAt || slot.SwitchAt > 100 {
			return nil, fmt.Errorf("%w: slot %s needs 0 <= stop_at_percent <= switch_at_percent <= 100", ErrInvalidSlots, slot.Name)
		}
		slots = append(slots, slot)
	}
	return slots, nil
}

func decodeSlots(data []byte) ([]Slot, error) {
	var stored slotsDocument
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&stored); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || stored.Version != 1 {
		return nil, errors.Join(ErrConfiguration, err)
	}
	slots, err := NormalizeSlots(stored.Slots)
	if err != nil {
		return nil, errors.Join(ErrConfiguration, err)
	}
	return slots, nil
}
