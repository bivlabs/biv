package core

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/memory"
)

type correctionRecords struct{ memory.Snapshot }

func (r correctionRecords) Search(memory.Query) (memory.Snapshot, error) { return r.Snapshot, nil }

func TestCorrectionRecallKeepsLegacyTextUntilNewEvidence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const summary = "Dates use the long form."
	const quote = "날짜를 길게 써 줘"
	entry := memory.Entry{Key: memory.Key{Scope: "workspace", ID: "preference-dates"}, Content: summary,
		Metadata: &memory.Metadata{V: memory.TypedVersion, Kind: "inferred", Type: "preference", Reason: correctionReason,
			Presumption: &memory.Presumption{Sessions: []string{"a", "b"}, ConfirmedIn: "b"}, State: "active",
			Sources: []memory.Source{{Speaker: "owner", Quote: quote, End: len([]rune(quote))}}}}
	check := func(wantBrief, wantText, wantBasis string) {
		t.Helper()
		entries := []memory.Entry{entry}
		brief, err := correctionRecall(correctionRecords{memory.Snapshot{Entries: entries}}, Request{Loop: LoopRequest{Version: 1}},
			&looprules.Brief{Corrected: []looprules.Correction{{Name: "dates"}}}, time.Time{})
		if err != nil || brief["dates"] != wantBrief {
			t.Fatalf("brief=%q err=%v", brief["dates"], err)
		}
		common, err := memory.CommonMemoryLine(entry)
		var projected memory.BundleLine
		if err != nil || json.Unmarshal(common, &projected) != nil || projected.Text != wantBrief {
			t.Fatalf("common=%s err=%v", common, err)
		}
		_, text, err := memory.RenderBundle(entries)
		var line memory.BundleLine
		rows := strings.Split(strings.TrimSpace(text), "\n")
		if err != nil || json.Unmarshal([]byte(rows[len(rows)-1]), &line) != nil || line.Text != wantText || line.Basis != wantBasis {
			t.Fatalf("bundle=%q err=%v", text, err)
		}
	}
	check(summary, summary, "presumed")
	entry.Metadata.Reason = memory.CorrectionLimitReason
	c := memory.Change{Key: entry.Key, Content: summary, Metadata: entry.Metadata}
	if r := c.UseCorrectionWords(); r != nil {
		t.Fatal(r)
	}
	entry.Content = c.Content
	check(memory.CorrectionLimitReason+": "+quote, quote, "user_set_limit")
}

func TestLearnedCorrectionOnlyFromCorrections(t *testing.T) {
	rule := func(kind, reason string, v int) *memory.Metadata {
		return &memory.Metadata{V: v, Type: "preference", Kind: kind, State: "active", Reason: reason}
	}
	for _, tc := range []struct {
		name string
		meta *memory.Metadata
		want bool
	}{
		{"from corrections", rule("inferred", correctionReason, memory.TypedVersion), true},
		{"worked out otherwise", rule("inferred", "Seen in two sessions", memory.TypedVersion), false},
		{"said", rule("explicit", correctionReason, memory.TypedVersion), false},
		{"untyped", rule("inferred", correctionReason, 0), false},
		{"none", nil, false},
	} {
		if got := LearnedCorrection(tc.meta); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}
