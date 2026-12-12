package artifactcheck

import (
	"maps"
	"slices"
)

type Sweep struct {
	opened, changed bool
	swept           map[string]bool
	failed          map[string][]string
}

type SweepOutcome struct {
	Kind    string `json:"kind,omitempty"`
	Outcome string `json:"outcome"`
}

var SweepRepairKinds = []string{"low_contrast", "overflow", "unlabeled", "unnamed"}

func (s *Sweep) Opened() { s.opened = true }

func (s *Sweep) Changed() { s.changed, s.swept, s.failed = true, nil, nil }

func (s *Sweep) Result(check string, totals map[string]int) {
	if s.swept == nil {
		s.swept, s.failed = map[string]bool{}, map[string][]string{}
	}
	s.swept[check] = true
	s.failed[check] = nil
	for _, kind := range SweepRepairKinds {
		if totals[kind] > 0 {
			s.failed[check] = append(s.failed[check], kind)
		}
	}
}

func (s Sweep) Outcomes() []SweepOutcome {
	var out []SweepOutcome
	kinds := map[string]bool{}
	for _, list := range s.failed {
		for _, kind := range list {
			kinds[kind] = true
		}
	}
	for _, kind := range slices.Sorted(maps.Keys(kinds)) {
		out = append(out, SweepOutcome{kind, "fail"})
	}
	if s.opened && s.changed && !(s.swept["layout"] && s.swept["contrast"]) {
		out = append(out, SweepOutcome{Outcome: "unchecked"})
	}
	return out
}
