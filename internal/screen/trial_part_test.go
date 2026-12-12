package screen

import (
	"slices"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

func TestTrialPartsDrawTheirOwnLines(t *testing.T) {
	m := handoutModel(t, "full")
	rows := handoutParts(p.ItemRunning, p.ItemRunning, p.ItemRunning)
	for k := range rows[1:] {
		rows[k+1].Detail.Trial = &p.TrialDetail{Way: handoutLines[k+1]}
	}
	m.Update(checkTurn(true, rows))
	r := runs(m)
	if !slices.Equal(r.handouts[rows[0].ID], []p.ItemID{rows[0].ID}) || r.handoutHead[rows[1].ID] != "" || r.handoutHead[rows[2].ID] != "" {
		t.Fatalf("trials joined the block: %v", r.handouts)
	}
	f := m.frame
	f.Spin = m.spin
	for _, trial := range rows[1:] {
		want := parts.TrialLine(f, parts.Trial{Way: trial.Detail.Trial.Way, State: parts.TrialMaking})
		if got := r.line(m, trial.ID); got != want || want == "" {
			t.Fatalf("trial %s drew %q, want %q", trial.ID, got, want)
		}
	}
}
