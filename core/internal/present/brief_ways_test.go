package present

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func briefWaysEvents(ways *looprules.Alternatives) []core.Event {
	b := &looprules.Brief{Kind: looprules.Change, Goal: "A shop page", ForWhom: "my customers", DoneWhen: []string{"the page opens"},
		Scale: looprules.Feature, Alternatives: ways}
	if ways == nil {
		b.Scale = looprules.SmallChange
	}
	return journal(loopStart(), core.Event{Kind: "brief", Brief: b},
		core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "write", Name: "write_file"}},
		core.Event{Kind: "question_requested", Question: &core.QuestionRequest{ID: "card", ToolCallID: "write", Purpose: core.BriefCheck, SHA256: strings.Repeat("cd", 32),
			Spec: core.QuestionSpec{Title: "Did I get this right?", Prompt: "What I'll make: A shop page", Required: true,
				Options: []core.QuestionOption{{ID: protocol.BriefConfirmChoice, Label: "Yes, go ahead"}}}}})
}

func briefWaysFixture(by string) *looprules.Alternatives {
	return &looprules.Alternatives{Options: []looprules.Alternative{
		{ID: "static", Approach: "One static page", TradeOff: "quick"},
		{ID: "app", Approach: "A small web app", TradeOff: "slower"},
		{ID: "sheet", Approach: "A shared sheet", TradeOff: "plain"},
	}, Recommended: "app", Why: "orders need sign-in", By: by}
}

func TestBriefWaysOnTheCard(t *testing.T) {
	for _, lang := range []Lang{English, Korean} {
		words := map[Lang]*phrases{English: &en, Korean: &ko}[lang]
		for _, tc := range []struct {
			by          string
			taken       phrase
			withReason  bool
			othersIndex int
		}{
			{looprules.ByBiv, briefApproach, true, 4},
			{looprules.ByPerson, briefChosen, false, 3},
		} {
			_, _, qs := Convert(lang, briefWaysEvents(briefWaysFixture(tc.by)), nil)
			lines := strings.Split(qs[len(qs)-1].Display.Doing, "\n")
			if len(lines) != 5 {
				t.Fatalf("%s %s: %d lines, want 5: %q", lang, tc.by, len(lines), lines)
			}
			takenLine := lines[3]
			if tc.by == looprules.ByPerson {
				takenLine = lines[4]
			}
			if !strings.HasPrefix(takenLine, words[tc.taken].Title+": ") || !strings.Contains(takenLine, "A small web app (slower)") ||
				strings.Contains(takenLine, "orders need sign-in") != tc.withReason {
				t.Fatalf("%s %s: taken line %q", lang, tc.by, takenLine)
			}
			others := lines[tc.othersIndex]
			if !strings.HasPrefix(others, words[briefOthers].Title+": ") || !strings.Contains(others, "One static page (quick)") ||
				!strings.Contains(others, "A shared sheet (plain)") || strings.Contains(others, "A small web app") {
				t.Fatalf("%s %s: others line %q", lang, tc.by, others)
			}
		}
		_, _, qs := Convert(lang, briefWaysEvents(nil), nil)
		for _, line := range strings.Split(qs[len(qs)-1].Display.Doing, "\n") {
			if strings.HasPrefix(line, words[briefApproach].Title) || strings.HasPrefix(line, words[briefOthers].Title) {
				t.Fatalf("%s: a small change shows ways: %q", lang, line)
			}
		}
	}
}

func TestBriefWaysInThePlan(t *testing.T) {
	for _, lang := range []Lang{English, Korean} {
		words := map[Lang]*phrases{English: &en, Korean: &ko}[lang]
		for _, tc := range []struct {
			ways  *looprules.Alternatives
			lines int
			label phrase
		}{
			{briefWaysFixture(looprules.ByBiv), 3, briefApproach},
			{briefWaysFixture(looprules.ByPerson), 3, briefChosen},
			{nil, 2, briefApproach},
		} {
			p := NewRun(lang, nil)
			for _, e := range briefWaysEvents(tc.ways) {
				p.Apply(e)
			}
			plan := p.turn.Items[p.loop.index]
			lines := strings.Split(plan.Text, "\n")
			if plan.Kind != protocol.ItemPlan || len(lines) != tc.lines {
				t.Fatalf("%s: plan text %q, want %d lines", lang, plan.Text, tc.lines)
			}
			if tc.ways != nil && lines[2] != words[tc.label].Title+": A small web app (slower)" {
				t.Fatalf("%s: way line %q", lang, lines[2])
			}
		}
	}
}

func TestBriefTrialsOnTheCard(t *testing.T) {
	for _, lang := range []Lang{English, Korean} {
		words := map[Lang]*phrases{English: &en, Korean: &ko}[lang]
		ways := briefWaysFixture(looprules.ByBiv)
		ways.Trial = true
		_, _, qs := Convert(lang, briefWaysEvents(ways), nil)
		lines := strings.Split(qs[len(qs)-1].Display.Doing, "\n")
		if want := words[briefTrials].Title + ": " + words[briefTrials].Doing; len(lines) != 6 || lines[5] != want || words[briefTrials].Doing == "" {
			t.Fatalf("%s: lines %q", lang, lines)
		}
	}
}
