package present

import (
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/artifactcheck"
	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestSweepGapsReachTheEvidenceOffTheWire(t *testing.T) {
	gaps := []looprules.Gap{{Code: "sweep_fail", Detail: "low_contrast"}, {Code: "sweep_fail", Detail: "overflow"},
		{Code: "sweep_fail", Detail: "unlabeled"}, {Code: "sweep_fail", Detail: "unnamed"}, {Code: "sweep_unchecked"}}
	for _, lang := range []Lang{English, Korean} {
		words := NewRun(lang, nil).words
		turn, _ := checked(t, lang, journal(loopStart(), core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{Gaps: gaps}}))
		d := turn.Items[len(turn.Items)-1].Detail.Evidence
		var want []p.EvidenceLine
		for _, key := range []phrase{sweepContrast, sweepOverflow, sweepLabel, sweepName} {
			want = append(want, p.EvidenceLine{Text: words[key].Title, Mark: "failed"})
		}
		want = append(want, p.EvidenceLine{Text: words[sweepUntried].Title, Mark: "unchecked"})
		if !slices.Equal(d.Lines, want) || len(d.Gaps) != 0 {
			t.Fatalf("lines %+v gaps %+v", d.Lines, d.Gaps)
		}
	}
	for _, kind := range artifactcheck.SweepRepairKinds {
		if _, ok := sweepFound[kind]; !ok {
			t.Fatalf("no words for the repair kind %s", kind)
		}
	}
}
