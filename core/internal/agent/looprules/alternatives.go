package looprules

import (
	"errors"
	"fmt"
	"strings"
)

type Alternatives struct {
	Options     []Alternative `json:"options"`
	Recommended string        `json:"recommended"`
	Why         string        `json:"why"`
	By          string        `json:"by"`
	Trial       bool          `json:"trial,omitempty"`
}

type Alternative struct {
	ID       string `json:"id"`
	Approach string `json:"approach"`
	TradeOff string `json:"trade_off"`
}

const (
	ByBiv    = "biv"
	ByPerson = "person"
)

var errAlternatives = errors.New("invalid alternatives")

func (a Alternatives) PickedByPerson() bool { return a.By == ByPerson }

func (b Brief) validateAlternatives() error {
	a := b.Alternatives
	sized := b.Scale == Feature || b.Scale == NewProduct
	switch {
	case a == nil && sized:
		return fmt.Errorf("%w: a feature or new product brief gives the 2 or 3 ways you weighed, the one you go ahead with and why", errAlternatives)
	case a == nil:
		return nil
	case !sized:
		return fmt.Errorf("%w: only a feature or new product change or plan brief carries alternatives", errAlternatives)
	case len(a.Options) < 2 || len(a.Options) > 3:
		return fmt.Errorf("%w: give 2 or 3 alternatives, only real ones", errAlternatives)
	}
	ids, approaches := map[string]bool{}, map[string]bool{}
	for _, o := range a.Options {
		approach := strings.ToLower(strings.Join(strings.Fields(o.Approach), " "))
		if !decisionID.MatchString(o.ID) || ids[o.ID] || approaches[approach] || !boundedText(o.Approach, 80) || !boundedText(o.TradeOff, 120) {
			return fmt.Errorf("%w: alternative %q needs a distinct ID, a distinct approach of 1 to 80 characters and a trade-off of 1 to 120", errAlternatives, o.ID)
		}
		ids[o.ID], approaches[approach] = true, true
	}
	if !ids[a.Recommended] || !boundedText(a.Why, 160) || a.By != ByBiv && a.By != ByPerson {
		return fmt.Errorf("%w: recommended names one of the options, why has 1 to 160 characters and by is biv or person", errAlternatives)
	}
	return nil
}

func (b Brief) checkAlternativesRevision(previous Brief) error {
	if p := previous.Alternatives; p != nil && p.By == ByPerson && (b.Alternatives == nil || b.Alternatives.By != ByPerson) {
		return fmt.Errorf("%w: the person picked %q; keep by person, or record the option their words now pick", errAlternatives, p.Recommended)
	}
	return nil
}
