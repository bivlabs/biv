package protocol

import (
	"fmt"
	"strings"
	"unicode"
)

type Readiness struct {
	Ready  bool          `json:"ready"`
	Basis  string        `json:"basis"`
	Gaps   []PlanningGap `json:"gaps"`
	Design DesignChoice  `json:"design"`
}

type PlanningGap struct {
	Kind     string `json:"kind"`
	Question string `json:"question"`
	Impact   string `json:"impact"`
}

type DesignChoice struct {
	Approach    string `json:"approach"`
	Reason      string `json:"reason"`
	Alternative string `json:"alternative"`
	Tradeoff    string `json:"tradeoff"`
}

func (r Readiness) Validate() error {
	text := func(s string) bool {
		return strings.TrimSpace(s) != "" && len(s) <= 2048 && strings.IndexFunc(s, unicode.IsControl) < 0
	}
	if !text(r.Basis) || len(r.Gaps) > 8 || r.Ready != (len(r.Gaps) == 0) ||
		!text(r.Design.Approach) || !text(r.Design.Reason) || !text(r.Design.Alternative) || !text(r.Design.Tradeoff) {
		return fmt.Errorf("%w: readiness needs a design choice, basis and no unresolved gaps when ready", ErrPlan)
	}
	for _, gap := range r.Gaps {
		if gap.Kind != "technical" && gap.Kind != "preference" && gap.Kind != "authority" ||
			!text(gap.Question) || !text(gap.Impact) {
			return fmt.Errorf("%w: planning gaps must distinguish technical facts, preferences and authority", ErrPlan)
		}
	}
	return nil
}
