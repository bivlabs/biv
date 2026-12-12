package quota

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
)

var (
	ErrInvalid    = errors.New("invalid quota status")
	ErrUnreadable = errors.New("unreadable quota status store")
)

const (
	profileDirectory = "quota"
	ProfileFile      = profileDirectory + "/" + stateFile
	stateFile        = "state.json"
	maxStatuses      = 32
	maxWindows       = 8
	maxText          = 128
)

type Window struct {
	Name        string     `json:"name"`
	UsedPercent float64    `json:"used_percent"`
	Minutes     int        `json:"window_minutes,omitempty"`
	ResetAt     *time.Time `json:"reset_at,omitempty"`
}

func (w Window) Limits(model string) bool {
	family, found := strings.CutPrefix(w.Name, "seven_day_")
	if !found {
		family, found = strings.CutPrefix(w.Name, "five_hour_")
	}
	if !found || family == "" || strings.Contains(family, "_") {
		return true
	}
	return slices.Contains(strings.Split(model, "-"), family)
}

type Status struct {
	Provider   string    `json:"provider"`
	Auth       string    `json:"auth"`
	BindingID  string    `json:"auth_binding_id,omitempty"`
	Windows    []Window  `json:"windows"`
	ObservedAt time.Time `json:"observed_at"`
	Source     string    `json:"source"`
}

type document struct {
	Version  int      `json:"version"`
	Statuses []Status `json:"statuses"`
	Carried  []Status `json:"carried,omitempty"`
}

func (stored document) routing() []Status {
	statuses := slices.Clone(stored.Statuses)
	for i := range statuses {
		for _, kept := range stored.Carried {
			if sameAccount(kept, statuses[i]) {
				statuses[i].Windows = slices.Concat(statuses[i].Windows, kept.Windows)
			}
		}
	}
	return statuses
}

func sameAccount(a, b Status) bool {
	return a.Provider == b.Provider && a.Auth == b.Auth && a.BindingID == b.BindingID
}

func (stored document) withStatus(status Status) document {
	same := func(other Status) bool { return sameAccount(other, status) }
	var kept []Window
	for _, earlier := range slices.Concat(stored.Statuses, stored.Carried) {
		if !same(earlier) {
			continue
		}
		for _, window := range earlier.Windows {
			named := func(other Window) bool { return other.Name == window.Name }
			if len(kept) < maxWindows && window.ResetAt != nil && window.ResetAt.After(status.ObservedAt) &&
				!slices.ContainsFunc(status.Windows, named) && !slices.ContainsFunc(kept, named) {
				kept = append(kept, window)
			}
		}
	}
	statuses := append(slices.DeleteFunc(stored.Statuses, same), status)
	slices.SortStableFunc(statuses, func(a, b Status) int { return b.ObservedAt.Compare(a.ObservedAt) })
	if len(statuses) > maxStatuses {
		statuses = statuses[:maxStatuses]
	}
	carried := slices.DeleteFunc(stored.Carried, func(other Status) bool {
		return same(other) || !slices.ContainsFunc(statuses, func(latest Status) bool { return sameAccount(latest, other) })
	})
	if len(kept) > 0 {
		carried = append(carried, Status{Provider: status.Provider, Auth: status.Auth, BindingID: status.BindingID,
			Windows: kept, ObservedAt: status.ObservedAt, Source: "carried"})
	}
	return document{Version: 1, Statuses: statuses, Carried: carried}
}

func decodeDocument(data []byte) (document, error) {
	var stored document
	if err := json.Unmarshal(data, &stored); err != nil || stored.Version != 1 {
		return document{}, ErrUnreadable
	}
	for _, status := range stored.Statuses {
		if validate(status) != nil {
			return document{}, ErrUnreadable
		}
	}
	for _, kept := range stored.Carried {
		if check(kept, "carried") != nil {
			return document{}, ErrUnreadable
		}
	}
	return stored, nil
}

func validate(status Status) error {
	return check(status, "response", "failure", "query")
}

func check(status Status, sources ...string) error {
	text := func(value string, required bool) bool {
		return len(value) <= maxText && (value != "" || !required) && !strings.ContainsFunc(value, unicode.IsControl)
	}
	if !text(status.Provider, true) || !text(status.Auth, true) || !text(status.BindingID, false) ||
		!slices.Contains(sources, status.Source) || status.ObservedAt.IsZero() ||
		len(status.Windows) == 0 || len(status.Windows) > maxWindows {
		return fmt.Errorf("%w: route, source, observation time or window count", ErrInvalid)
	}
	for _, window := range status.Windows {
		if !text(window.Name, true) || math.IsNaN(window.UsedPercent) || window.UsedPercent < 0 ||
			window.UsedPercent > 100 || window.Minutes < 0 {
			return fmt.Errorf("%w: window name, used share or length", ErrInvalid)
		}
	}
	return nil
}

func LimitingWindow(statuses []Status, provider, auth, binding, model string, now time.Time) *Window {
	var latest *Status
	for i := range statuses {
		s := &statuses[i]
		if s.Provider == provider && s.Auth == auth && (binding == "" || s.BindingID == binding) && (latest == nil || s.ObservedAt.After(latest.ObservedAt)) {
			latest = s
		}
	}
	if latest == nil {
		return nil
	}
	var low *Window
	for i := range latest.Windows {
		w := latest.Windows[i]
		if w.ResetAt != nil && !w.ResetAt.After(now) {
			w.UsedPercent = 0
		}
		if w.Limits(model) && (low == nil || w.UsedPercent > low.UsedPercent) {
			low = &w
		}
	}
	return low
}
