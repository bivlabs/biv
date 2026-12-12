package core_test

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func alternativesWays(recommended, by string) *looprules.Alternatives {
	return &looprules.Alternatives{Options: []looprules.Alternative{
		{ID: "static", Approach: "One static page", TradeOff: "Quick, but no sign-in"},
		{ID: "app", Approach: "A small web app", TradeOff: "Sign-in, but slower to build"},
	}, Recommended: recommended, Why: "Nothing asks for accounts", By: by}
}

func alternativesBriefCall(t *testing.T, id string, ways *looprules.Alternatives) provider.ToolCall {
	b := looprules.Brief{Kind: looprules.Change, Goal: "Build the shop page", GoalID: "shop", ForWhom: "owner",
		DoneWhen: []string{"list works"}, FinishIDs: []string{"list"}, FilesEstimate: 1, Scale: looprules.Feature, Alternatives: ways}
	return toolCall(t, id, "set_brief", b)
}

func TestAlternativesPickedInWordsAreFollowed(t *testing.T) {
	r := confirmRequest(t, "alpha")
	e := confirmEngine(t, map[string][]provider.ToolCall{"alpha": {
		alternativesBriefCall(t, "bare", nil),
		alternativesBriefCall(t, "brief", alternativesWays("static", looprules.ByBiv)),
		saveWrite("first", "first"),
		alternativesBriefCall(t, "picked", alternativesWays("app", looprules.ByPerson)),
		alternativesBriefCall(t, "overrule", alternativesWays("static", looprules.ByBiv)),
		saveWrite("second", "second"),
	}})
	run, err := e.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	confirmReply(t, e, run.ID, confirmCardFor(t, e, run.ID, "first"), "Make it the small web app")
	confirmReply(t, e, run.ID, confirmCardFor(t, e, run.ID, "second"), "")
	if run = completed(t, e, run.ID); run.State != core.Completed {
		t.Fatalf("%s: %s", run.State, run.Error)
	}
	for _, id := range []string{"bare", "overrule"} {
		if msg := changeResult(t, e, run, id, true); !strings.Contains(msg, tools.ErrArguments.Error()) {
			t.Fatalf("%s was not refused as invalid arguments: %s", id, msg)
		}
	}
	changeResult(t, e, run, "first", true)
	confirmWritten(t, r, "first", false)
	changeResult(t, e, run, "second", false)
	confirmWritten(t, r, "second", true)
	if cards, confirmed := confirmCounts(t, e, run.ID); cards != 2 || confirmed != 1 {
		t.Fatalf("cards=%d confirmed=%d, want 2 and 1", cards, confirmed)
	}
	var last *looprules.Brief
	for _, ev := range runEvents(t, e, run.ID) {
		if ev.Kind == "brief" {
			last = ev.Brief
		}
	}
	if last == nil || last.Alternatives == nil || last.Alternatives.Recommended != "app" || !last.Alternatives.PickedByPerson() {
		t.Fatalf("the person's pick was not kept: %+v", last)
	}
}
