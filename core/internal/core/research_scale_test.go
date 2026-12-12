package core

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestResearchReadsFollowBriefScale(t *testing.T) {
	ceiling := map[int]int{8: 24, 2: 2, 0: 0}
	for _, tc := range []struct {
		admitted int
		scale    looprules.Scale
		reads    int
	}{
		{8, looprules.NewProduct, 24}, {8, looprules.Feature, 12}, {8, looprules.SmallChange, 8}, {8, "", 8},
		{2, looprules.NewProduct, 2}, {2, looprules.Feature, 2}, {2, "", 2},
		{0, looprules.NewProduct, 0}, {0, looprules.Feature, 0}, {0, "", 0},
	} {
		t.Run(fmt.Sprintf("%d-%s", tc.admitted, cmp.Or(string(tc.scale), "unstated")), func(t *testing.T) {
			j, err := openJournal(filepath.Join(t.TempDir(), "turn.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := j.close(); err != nil {
					t.Error(err)
				}
			})
			q := Request{Workspace: t.TempDir(), AllowWrite: true, Loop: LoopRequest{Version: 1, Reads: tc.admitted}}
			interactiveReadCap(&q, tc.admitted)
			got := 0
			if q.Browser != nil {
				if err := q.Browser.Validate(); err != nil {
					t.Fatal(err)
				}
				got = q.Browser.MaxReads
			}
			if got != ceiling[tc.admitted] {
				t.Fatalf("browser ceiling %d, want %d", got, ceiling[tc.admitted])
			}
			run := Run{ID: "turn", State: Running, Request: q}
			if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
				t.Fatal(err)
			}
			b := looprules.Brief{Kind: looprules.Change, Goal: "Build", ForWhom: "owner", DoneWhen: []string{"tested"},
				Unfamiliar: []string{"a", "b"}, Scale: tc.scale, PlanPage: "Build and check."}
			if err := appendLoopEventLocked(j, Event{Kind: "brief", Brief: &b}); err != nil {
				t.Fatal(err)
			}
			for i := range tc.reads {
				if err := reserveLookupLocked(j, provider.ToolCall{Name: "read_source", ID: fmt.Sprint(i)}); err != nil {
					t.Fatalf("read %d refused: %v", i+1, err)
				}
			}
			if err := reserveLookupLocked(j, provider.ToolCall{Name: "read_source", ID: "over"}); !errors.Is(err, tools.ErrPermission) {
				t.Fatalf("read %d past the cap: %v", tc.reads+1, err)
			}
			if tc.admitted == 0 {
				if w := researchRequirements(j).Waiver; w != looprules.NearLimit {
					t.Fatalf("waiver %q, want %q", w, looprules.NearLimit)
				}
				if err := researchGateLocked(j); err != nil {
					t.Fatalf("near-limit gate: %v", err)
				}
			}
		})
	}
}
