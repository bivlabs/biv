package present

import (
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func TestInterviewWordsMatchInstructions(t *testing.T) {
	for _, word := range append([]string{"(추천)", "(Recommended)"}, delegateLabels...) {
		if !strings.Contains(turnpolicy.InteractiveInstructions, word) {
			t.Errorf("missing %q", word)
		}
	}
}

func TestInterviewCountsOnlyModelQuestionsBeforeChange(t *testing.T) {
	q := questionEvent()
	q.Question.Spec.Required = true
	q.Question.Spec.Options[0].Description = "A compact view."
	ask := core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "ask", Name: "ask_user"}}
	computer, extension := q, q
	computer.Computer = &protocol.ComputerNotice{Event: "site_asked"}
	extension.Extension = &protocol.ExtensionNotice{Event: "tool"}
	for _, loop := range []bool{false, true} {
		start := state(core.Running)
		if loop {
			start = loopStart()
		}
		_, _, qs := Convert(English, journal(start, ask, q, computer, extension, ask, q,
			core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{Path: "page", Outcome: "applied"}}, ask, q), nil)
		for i, n := range []int{1, 0, 0, 2, 0} {
			if !loop {
				n = 0
			}
			if qs[i].Interview != n || qs[i].Required != loop || (qs[i].Choices[0].Description != "") != loop {
				t.Fatalf("loop=%t index=%d: %+v", loop, i, qs[i])
			}
		}
	}
}

func TestQuestionAnswerFacts(t *testing.T) {
	req := questionEvent()
	req.Question.Spec.Options = append(req.Question.Spec.Options, core.QuestionOption{ID: "defer", Label: delegateLabels[0]})
	for _, tc := range []struct {
		ids, labels []string
		text        string
		skip, left  bool
	}{
		{[]string{"s"}, []string{"Small"}, "", false, false},
		{[]string{"l", "s"}, []string{"Small", "Large"}, "note", false, false},
		{nil, nil, "typed", false, false}, {nil, nil, "", true, true},
		{[]string{"defer"}, []string{delegateLabels[0]}, "", false, true},
	} {
		ans := core.Event{Kind: "question_answered", Answer: &core.QuestionAnswer{QuestionID: req.Question.ID, RequestedSequence: 2, SHA256: req.Question.SHA256, Choices: tc.ids, Text: tc.text, Skipped: tc.skip}}
		for _, start := range []core.Event{loopStart(), state(core.Running)} {
			turn, _, qs := Convert(English, journal(start, req, ans), nil)
			d := turn.Items[0].Detail
			if start.Run.Request.Loop.Version != 1 {
				if d != nil {
					t.Fatal(d)
				}
				continue
			}
			want := protocol.AnswerDetail{Labels: tc.labels, Text: tc.text, LeftToBiv: tc.left}
			if qs[0].Required || d == nil || !reflect.DeepEqual(d.Answer, &want) {
				t.Fatalf("q=%+v detail=%+v want=%+v", qs[0], d, want)
			}
		}
	}
	turn, _, _ := Convert(English, journal(loopStart(), req, state(core.Cancelled)), nil)
	if turn.Items[0].Detail != nil {
		t.Fatal("expired question has an answer")
	}
}

func questionEvent() core.Event {
	return core.Event{Kind: "question_requested", Question: &core.QuestionRequest{
		ID: "layout", SHA256: strings.Repeat("ab", 32), ToolCallID: "ask",
		Spec: core.QuestionSpec{Title: "Layout", Prompt: "Which sizes?", MultiSelect: true,
			Options: []core.QuestionOption{{ID: "s", Label: "Small"}, {ID: "l", Label: "Large"}}},
	}}
}

func TestRequiredInterviewSkipIsNotDelegation(t *testing.T) {
	req := questionEvent()
	req.Question.Spec.Required = true
	req.Question.ChoiceID = "layout"
	ask := core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: req.Question.ToolCallID, Name: "ask_user"}}
	skip := core.Event{Kind: "question_answered", Answer: &core.QuestionAnswer{QuestionID: req.Question.ID, RequestedSequence: 3, SHA256: req.Question.SHA256, Skipped: true}}
	turn, _, qs := Convert(English, journal(loopStart(), ask, req, skip), nil)
	item := turn.Items[len(turn.Items)-1]
	if len(qs) != 1 || qs[0].Answer == nil || qs[0].Expired || item.State != protocol.ItemCompleted ||
		item.Detail != nil && item.Detail.Answer != nil {
		t.Fatalf("deferred interview: %+v, %+v", qs, item)
	}
	write := core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{Path: "other", Outcome: "applied"}}
	skip.Answer.RequestedSequence = 4
	turn, _, qs = Convert(English, journal(loopStart(), write, ask, req, skip), nil)
	item = turn.Items[len(turn.Items)-1]
	if qs[0].Interview != 0 || qs[0].Answer == nil || item.Detail != nil && item.Detail.Answer != nil {
		t.Fatalf("skipped required choice after independent edit: %+v", item.Detail)
	}
}

func TestQuestionBindingAndLifecycle(t *testing.T) {
	req := questionEvent()
	for _, lang := range []Lang{Korean, English} {
		words := en
		if lang == Korean {
			words = ko
		}
		for _, outcome := range []string{"answered", "skipped", "expired"} {
			t.Run(string(lang)+"/"+outcome, func(t *testing.T) {
				p := NewRun(lang, nil)
				a := core.QuestionAnswer{QuestionID: "layout", RequestedSequence: 2, SHA256: req.Question.SHA256,
					Choices: []string{"s", "l"}, Text: "both sizes"}
				if outcome == "skipped" {
					a.Choices, a.Text, a.Skipped = nil, "", true
				}
				last := core.Event{Kind: "question_answered", Answer: &a}
				if outcome == "expired" {
					last = state(core.Cancelled)
				}
				events := journal(state(core.Running), req, last)
				p.Apply(events[0])
				batch := p.Apply(events[1])
				if len(batch) != 3 || batch[0].Kind != ItemStarted || batch[1].Kind != QuestionRequested || batch[2].Kind != TurnUpdated {
					t.Fatalf("question not opened: %+v", batch)
				}
				q, item := batch[1].Question, batch[0].Item
				if q.ID != "layout" || q.SHA256 != a.SHA256 || q.Revision != 2 || !q.AllowText || !q.Multiple ||
					!reflect.DeepEqual(q.Choices, []protocol.Choice{{ID: "s", Label: "Small"}, {ID: "l", Label: "Large"}}) ||
					q.Answer != nil || q.Expired || item.Kind != protocol.ItemQuestion || item.Turn != q.Turn ||
					item.ID != "run1:2" || q.Display.Title != "Layout" || q.Display.Doing != "Which sizes?" ||
					batch[2].Turn.State != protocol.TurnWaiting || batch[2].Turn.Display != words[waitingAnswer] {
					t.Fatalf("request content: %+v, item %+v", q, item)
				}
				for _, field := range []string{"id", "revision", "digest"} {
					stale := a
					switch field {
					case "id":
						stale.QuestionID = "another"
					case "revision":
						stale.RequestedSequence++
					case "digest":
						stale.SHA256 = strings.Repeat("cd", 32)
					}
					if got := p.Apply(core.Event{Kind: "question_answered", Answer: &stale}); len(got) != 0 {
						t.Fatalf("accepted stale %s: %+v", field, got)
					}
				}
				batch = p.Apply(events[2])
				if len(batch) != 3 || batch[0].Kind != QuestionAnswered || batch[1].Kind != ItemCompleted || batch[1].Item.ID != item.ID {
					t.Fatalf("resolution: %+v", batch)
				}
				resolved := batch[0].Question
				done := words[answered].Done
				if outcome == "expired" {
					done = words[questionExpired].Done
					if !resolved.Expired || resolved.Answer != nil || batch[2].Kind != TurnCompleted {
						t.Fatalf("expiry: %+v", batch)
					}
				} else {
					if outcome == "skipped" {
						done = words[skipped].Done
					}
					if resolved.Expired || !reflect.DeepEqual(resolved.Answer, &protocol.Answer{Choices: a.Choices, Text: a.Text}) ||
						batch[2].Turn.State != protocol.TurnRunning {
						t.Fatalf("answer: %+v", resolved)
					}
				}
				if resolved.Display.Done != done || resolved.Display != batch[1].Item.Display ||
					resolved.Revision != q.Revision || resolved.SHA256 != q.SHA256 {
					t.Fatalf("resolution lost question identity or wording: %+v", resolved)
				}
			})
		}
	}
}

func TestTrustQuestionKeepsWarningWhenProjectNameIsNotDisplayCopy(t *testing.T) {
	start := state(core.Running)
	start.Run.Request.Loop.Version = 1
	n := protocol.ExtensionNotice{Event: "trust_asked", PromptKind: "project", Name: "/work/" + strings.Repeat("a", 64)}
	q := questionEvent()
	q.Extension = &n
	q.Question.Spec = TrustQuestion(English, n)
	turn, _, qs := Convert(Korean, journal(start, q), nil)
	if len(qs) != 1 || CheckDisplay(qs[0].Display) != nil || CheckDisplayWidth(qs[0].Display) != nil || !strings.Contains(qs[0].Display.Summary, "확인하지 않고") || !strings.Contains(turn.Items[0].Text, n.Name) {
		t.Fatalf("project identity or confirmation warning lost: %+v", qs)
	}
}

func TestModelQuestionIsNotWidthFiltered(t *testing.T) {
	q := questionEvent()
	q.Question.Spec.Title = strings.Repeat("가", 25)
	q.Question.Spec.Prompt = "First line\nSecond line"
	turn, _, qs := Convert(English, journal(loopStart(), q), nil)
	want := protocol.Display{Title: q.Question.Spec.Title, Doing: q.Question.Spec.Prompt}
	if turn.Items[0].Display != want || qs[0].Display != want {
		t.Fatalf("model-written question changed: %+v", qs[0].Display)
	}
}

func TestQuotedQuestionIsContentNotDisplayCopy(t *testing.T) {
	q := questionEvent()
	q.Question.Spec.Prompt = `{"TASK":"FAIL"}`
	for _, lang := range []Lang{English, Korean} {
		turn, _, qs := Convert(lang, journal(state(core.Running), q), nil)
		if !strings.Contains(turn.Items[0].Text, q.Question.Spec.Prompt) || qs[0].Display != turn.Items[0].Display ||
			CheckDisplay(qs[0].Display) != nil {
			t.Fatalf("raw question lost or leaked into display: %+v", turn.Items[0])
		}
	}
}
