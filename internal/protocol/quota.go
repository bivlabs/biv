package protocol

import (
	"fmt"
	"time"
)

type QuotaWindow struct {
	Name        string     `json:"name"`
	UsedPercent float64    `json:"used_percent"`
	Minutes     int        `json:"window_minutes,omitempty"`
	ResetAt     *time.Time `json:"reset_at,omitempty"`
}

type QuotaStatus struct {
	Provider   string        `json:"provider"`
	Auth       string        `json:"auth"`
	BindingID  string        `json:"auth_binding_id,omitempty"`
	Windows    []QuotaWindow `json:"windows"`
	ObservedAt time.Time     `json:"observed_at"`
	Source     string        `json:"source"`
}

func (s QuotaStatus) Validate() error {
	if s.Provider == "" || s.Auth == "" || s.Source == "" || s.ObservedAt.IsZero() || len(s.Windows) == 0 {
		return fmt.Errorf("%w: quota status without a route, source, time or window", ErrProtocol)
	}
	for _, window := range s.Windows {
		if window.Name == "" || !(window.UsedPercent >= 0 && window.UsedPercent <= 100) || window.Minutes < 0 {
			return fmt.Errorf("%w: quota window without a name or with an impossible share", ErrProtocol)
		}
	}
	return nil
}
