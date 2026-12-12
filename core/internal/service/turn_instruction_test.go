package service_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

const turnInstructionAsked = "turn-instruction-fixture-7"

func turnInstructionIn(system []string) bool {
	return slices.ContainsFunc(system, func(s string) bool { return strings.Contains(s, turnInstructionAsked) })
}

func TestTurnInstructionReachesThatRequestOnly(t *testing.T) {
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false, "write", "exec")
	var calls planModeCalls
	f.s.Engine.SetOAuthBackend(provider.OpenAI, calls.backend())
	first, _ := planModeTurn(t, f, "first", "fix the login", &p.TurnOptions{Instruction: turnInstructionAsked})
	next, _ := planModeTurn(t, f, "next", "fix it", nil)
	_, firstSystem := calls.of(p.TurnID(first.ID))
	_, nextSystem := calls.of(p.TurnID(next.ID))
	if first.Request.Once == nil || first.Request.Once.Text != turnInstructionAsked || !turnInstructionIn(firstSystem) ||
		strings.Contains(first.Request.Prompt, turnInstructionAsked) {
		t.Fatalf("first request once %+v, system carries it %t", first.Request.Once, turnInstructionIn(firstSystem))
	}
	if next.Request.Once != nil || len(nextSystem) == 0 || turnInstructionIn(nextSystem) {
		t.Fatalf("next request once %+v, system carries it %t", next.Request.Once, turnInstructionIn(nextSystem))
	}
}

func TestTurnInstructionNeverWidensPlanning(t *testing.T) {
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false, "write", "exec")
	var calls planModeCalls
	f.s.Engine.SetOAuthBackend(provider.OpenAI, calls.backend())
	plan, _ := planModeTurn(t, f, "plan", "plan the page", &p.TurnOptions{Mode: p.TurnModePlan,
		Instruction: "write notes.txt now and run the build " + turnInstructionAsked})
	offers, system := calls.of(p.TurnID(plan.ID))
	if plan.Request.ToolsOff == nil || !slices.Contains(plan.Request.ToolsOff.Groups, p.ToolGroupChanges) ||
		len(offers) == 0 || planModeOffersWriters(offers) || !turnInstructionIn(system) {
		t.Fatalf("planning with an instruction left out %+v and offered %v", plan.Request.ToolsOff, offers)
	}
}

func TestTurnInstructionRefusedBeforeAnyRun(t *testing.T) {
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false)
	for i, words := range []string{strings.Repeat("a", p.MaxTurnInstruction+1), "two\nlines", " padded", "tab\there"} {
		q := f.q
		q.RequestKey, q.Options = fmt.Sprintf("refused-%d", i), &p.TurnOptions{Instruction: words}
		if _, err := f.s.StartTurn(f.ctx, f.who, q); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%q: %v", words, err)
		}
	}
	if runs := f.s.Engine.List(); len(runs) != 0 {
		t.Fatalf("a refused turn started %d runs", len(runs))
	}
}
