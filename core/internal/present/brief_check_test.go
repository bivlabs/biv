package present

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func briefCheckEvents(full bool) []core.Event {
	b := &looprules.Brief{Kind: looprules.Change, Goal: "A shop page", ForWhom: "my customers", DoneWhen: []string{"the page opens", "the list shows"}}
	events := []core.Event{loopStart()}
	if full {
		b.Later, b.Assumptions = []string{"phone view"}, []string{"one page"}
	}
	events = append(events, core.Event{Kind: "brief", Brief: b})
	if full {
		events = append(events,
			core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "ask", Name: "ask_user"}},
			core.Event{Kind: "question_requested", Question: &core.QuestionRequest{ID: "audience", ToolCallID: "ask", ChoiceID: "audience", SHA256: strings.Repeat("ab", 32),
				Spec: core.QuestionSpec{Title: "Audience", Prompt: "Who?", Required: true, Options: []core.QuestionOption{
					{ID: "me", Label: "Just me (Recommended)"}, {ID: "team", Label: "My team"}}}}},
			core.Event{Kind: "question_answered", Answer: &core.QuestionAnswer{QuestionID: "audience", RequestedSequence: 4, SHA256: strings.Repeat("ab", 32), Choices: []string{"me"}}})
	}
	return journal(append(events,
		core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "write", Name: "write_file"}},
		core.Event{Kind: "question_requested", Question: &core.QuestionRequest{ID: "card", ToolCallID: "write", Purpose: core.BriefCheck, SHA256: strings.Repeat("cd", 32),
			Spec: core.QuestionSpec{Title: "Did I get this right?", Prompt: "What I'll make: A shop page", Required: true,
				Options: []core.QuestionOption{{ID: protocol.BriefConfirmChoice, Label: "Yes, go ahead"}}}}})...)
}

func TestBriefCheckShowsOneLinePerPart(t *testing.T) {
	for _, tc := range []struct {
		full bool
		want []string
	}{
		{true, []string{"A shop page", "my customers", "the page opens", "phone view", "Just me", "one page"}},
		{false, []string{"A shop page", "my customers", "the page opens"}},
	} {
		titles := map[Lang]string{}
		for _, lang := range []Lang{English, Korean} {
			_, _, qs := Convert(lang, briefCheckEvents(tc.full), nil)
			q := qs[len(qs)-1]
			lines := strings.Split(q.Display.Doing, "\n")
			if len(lines) != len(tc.want) {
				t.Fatalf("%s full=%t: %d lines, want %d: %q", lang, tc.full, len(lines), len(tc.want), lines)
			}
			for i, part := range tc.want {
				if !strings.Contains(lines[i], ": ") || !strings.Contains(lines[i], part) {
					t.Fatalf("%s line %d %q lacks %q", lang, i, lines[i], part)
				}
			}
			if strings.Contains(lines[len(lines)-1], "\n") || len(q.Choices) != 1 || q.Choices[0].ID != protocol.BriefConfirmChoice ||
				q.Choices[0].Label == "" || !q.Required || !q.AllowText || q.Interview != 0 || q.SHA256 != strings.Repeat("cd", 32) {
				t.Fatalf("%s card: %+v", lang, q)
			}
			titles[lang] = q.Display.Title
		}
		if titles[English] == titles[Korean] {
			t.Fatalf("the card's words did not follow the language: %q", titles)
		}
	}
}
