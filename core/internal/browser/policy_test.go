package browser

import "testing"

func TestPolicyReadBudgetBounds(t *testing.T) {
	for reads, valid := range map[int]bool{0: false, 1: true, 24: true, 25: false} {
		p := Policy{Caller: "turn", Modes: []string{"fresh"}, MaxReads: reads, Priority: "interactive"}
		if err := p.Validate(); (err == nil) != valid {
			t.Errorf("max_reads %d: error %v, want valid %t", reads, err, valid)
		}
	}
}
