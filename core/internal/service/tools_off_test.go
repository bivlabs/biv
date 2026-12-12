package service_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestToolsOffLimitsOnlyItsTurn(t *testing.T) {
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false)
	var offers maskOffers
	f.s.Engine.SetOAuthBackend(provider.OpenAI, offers.backend())
	limited, _ := maskTurn(t, f, "limited", &p.TurnOptions{ToolsOff: []string{p.ToolGroupChanges}})
	next, _ := maskTurn(t, f, "next", nil)
	for id, want := range map[p.TurnID][]string{limited: {p.ToolGroupChanges}, next: nil} {
		run, _, err := f.s.Engine.Status(core.RunID(id))
		if err != nil || (run.Request.ToolsOff == nil) != (want == nil) || want != nil && !slices.Equal(run.Request.ToolsOff.Groups, want) {
			t.Fatalf("%s left out %+v: %v", id, run.Request.ToolsOff, err)
		}
	}
	few, all := offers.of(limited), offers.of(next)
	if len(few) == 0 || len(all) == 0 {
		t.Fatalf("calls %v then %v", few, all)
	}
	for _, name := range few[0] {
		if !slices.Contains(all[0], name) {
			t.Fatalf("the limited turn offered %s, the next did not", name)
		}
	}
	if !slices.ContainsFunc(all[0], func(name string) bool { return !slices.Contains(few[0], name) }) {
		t.Fatalf("the next turn offered no more than the limited one: %v", all[0])
	}
}

func TestToolsOffUnknownGroupsAreRefusedBeforeAnyRun(t *testing.T) {
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false)
	for i, off := range [][]string{{}, {"nope"}, {p.ToolGroupWeb, p.ToolGroupWeb}} {
		q := f.q
		q.RequestKey, q.Options = fmt.Sprintf("refused-%d", i), &p.TurnOptions{ToolsOff: off}
		if _, err := f.s.StartTurn(f.ctx, f.who, q); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%v: %v", off, err)
		}
	}
	if runs := f.s.Engine.List(); len(runs) != 0 {
		t.Fatalf("a refused turn started %d runs", len(runs))
	}
}
