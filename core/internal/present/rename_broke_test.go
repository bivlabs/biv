package present

import (
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRenameBrokeLineIsAFailedLineWithItsPlace(t *testing.T) {
	const detail = "pkg/side.go:3: undefined: Old (fixture)"
	gaps := []looprules.Gap{{Code: "audit_finding", Detail: detail}}
	for _, lang := range []Lang{English, Korean} {
		words := NewRun(lang, nil).words
		for _, tc := range []struct {
			broken []string
			want   p.EvidenceLine
		}{
			{[]string{detail}, p.EvidenceLine{Text: words[renameBroke].Title + ": " + detail, Mark: "failed"}},
			{nil, p.EvidenceLine{Text: prose(words[unconfirmedClaim].Title, words[unconfirmedClaim].Next), Mark: "unchecked"}},
		} {
			verdict := &looprules.CompletionVerdict{Gaps: gaps, RenameBroken: tc.broken}
			turn, _ := checked(t, lang, journal(loopStart(), core.Event{Kind: "completion_verdict", CompletionVerdict: verdict}))
			d := turn.Items[len(turn.Items)-1].Detail.Evidence
			wantGaps := []p.EvidenceGap{{Code: "audit_finding", Detail: detail}}
			if !slices.Contains(d.Lines, tc.want) || !slices.Equal(d.Gaps, wantGaps) {
				t.Fatalf("%v: lines %+v gaps %+v", tc.broken, d.Lines, d.Gaps)
			}
		}
	}
}
