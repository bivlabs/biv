package browser

import (
	"errors"
	"slices"
)

type Policy struct {
	Caller   string   `json:"caller"`
	Modes    []string `json:"modes"`
	Profile  string   `json:"profile,omitempty"`
	MaxReads int      `json:"max_reads"`
	Priority string   `json:"priority"`
}

func (p Policy) Validate() error {
	if len(p.Caller) < 1 || len(p.Caller) > 80 || p.MaxReads < 1 || p.MaxReads > 24 ||
		p.Priority != "interactive" && p.Priority != "background" || len(p.Modes) < 1 || len(p.Modes) > 5 {
		return errors.New("browser selection requires caller, modes, max_reads 1..24 and interactive/background priority")
	}
	seen := make(map[string]bool)
	for _, mode := range p.Modes {
		if mode != "search" && mode != "fresh" && mode != "profile" && mode != "local" && mode != "dev" || seen[mode] {
			return errors.New("browser modes must be unique search, fresh, profile, local or dev")
		}
		seen[mode] = true
	}
	if seen["profile"] != (p.Profile != "") || p.Profile != "" && !profileName.MatchString(p.Profile) {
		return errors.New("profile mode requires one configured profile name")
	}
	return nil
}

func (p Policy) Allows(mode string) bool { return slices.Contains(p.Modes, mode) }
