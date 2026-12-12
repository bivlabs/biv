package protocol

import (
	"fmt"
	"regexp"
	"time"
)

const MaxModelSlots = 16

var modelSlotName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

type ModelSlot struct {
	Name     string        `json:"name"`
	Primary  ModelDefault  `json:"primary"`
	Fallback *ModelDefault `json:"fallback,omitempty"`
	SwitchAt int           `json:"switch_at_percent"`
	StopAt   int           `json:"stop_at_percent"`
}

type ModelChoice struct {
	Slot         string   `json:"slot"`
	Candidate    string   `json:"candidate"`
	Reason       string   `json:"reason"`
	PrimaryLeft  *float64 `json:"primary_left_percent,omitempty"`
	FallbackLeft *float64 `json:"fallback_left_percent,omitempty"`
}

type PlanRouteLeft struct {
	Role        string     `json:"role"`
	Provider    string     `json:"provider"`
	Auth        string     `json:"auth"`
	Model       string     `json:"model"`
	LeftPercent *float64   `json:"left_percent,omitempty"`
	ResetAt     *time.Time `json:"reset_at,omitempty"`
}

type PlanLimitWait struct {
	Slot    string          `json:"slot"`
	StopAt  int             `json:"stop_at_percent"`
	ResetAt *time.Time      `json:"reset_at,omitempty"`
	Routes  []PlanRouteLeft `json:"routes"`
}

type SlotRouteOff struct {
	Role     string `json:"role"`
	Provider string `json:"provider"`
	Auth     string `json:"auth"`
	Model    string `json:"model"`
	Reason   string `json:"reason"`
}

type SlotUnavailable struct {
	Slot      string         `json:"slot"`
	Routes    []SlotRouteOff `json:"routes"`
	CheckedAt time.Time      `json:"checked_at"`
}

func ValidateModelSlots(slots []ModelSlot) error {
	if len(slots) > MaxModelSlots {
		return fmt.Errorf("%w: at most %d model slots", ErrInvalid, MaxModelSlots)
	}
	seen := make(map[string]bool, len(slots))
	for _, slot := range slots {
		if !modelSlotName.MatchString(slot.Name) || seen[slot.Name] {
			return fmt.Errorf("%w: model slot names are distinct, lowercase and at most 32 bytes", ErrInvalid)
		}
		seen[slot.Name] = true
		if err := slot.Primary.Validate(); err != nil {
			return err
		}
		if slot.Fallback != nil {
			if err := slot.Fallback.Validate(); err != nil {
				return err
			}
			if slot.Fallback.Provider == slot.Primary.Provider {
				return fmt.Errorf("%w: model slot %s falls back to another provider", ErrInvalid, slot.Name)
			}
		}
		if slot.StopAt < 0 || slot.StopAt > slot.SwitchAt || slot.SwitchAt > 100 {
			return fmt.Errorf("%w: model slot %s needs 0 <= stop line <= switch line <= 100", ErrInvalid, slot.Name)
		}
	}
	return nil
}
