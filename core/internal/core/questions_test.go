package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func questionCall(t *testing.T, required, multiple bool) provider.ToolCall {
	t.Helper()
	spec := core.QuestionSpec{Title: "Delivery", Prompt: "Which output do you need?",
		Required: required, MultiSelect: multiple, Options: []core.QuestionOption{
			{ID: "text", Label: "Text", Description: "Easy to edit; no layout."},
			{ID: "html", Label: "HTML", Description: "Keeps layout; needs a browser."},
		}}
	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	return provider.ToolCall{ID: "question-call", Name: "ask_user", Arguments: data}
}

func answerFor(event core.Event) core.QuestionAnswer {
	return core.QuestionAnswer{RequestID: "answer-once", QuestionID: event.Question.ID,
		RequestedSequence: event.Sequence, SHA256: event.Question.SHA256}
}

func TestSkippedRequiredChoiceCannotUnlockWrite(t *testing.T) {
	for _, arm := range []string{"choice", "free text", "optional skip", "legacy"} {
		t.Run(arm, func(t *testing.T) {
			ask := func(callID, choiceID string, required bool) provider.ToolCall {
				return toolCall(t, callID, "ask_user", struct {
					core.QuestionSpec
					ChoiceID string `json:"choice_id,omitempty"`
				}{core.QuestionSpec{Title: callID, Prompt: callID, Required: required,
					Options: []core.QuestionOption{{ID: "yes", Label: "Yes", Description: "Use this option."}}}, choiceID})
			}
			q := existingBriefRequest(t)
			q.AllowWrite, q.MaxTurns = true, 10
			required, choiceID := arm != "optional skip", "audience"
			var first []provider.ToolCall
			if arm == "legacy" {
				choiceID = ""
			} else {
				q.Loop.Version = 1
				first = append(first, saveBrief())
			}
			first = append(first, ask("first", choiceID, required))
			reask := required && arm != "legacy"
			turns := []provider.Turn{{ToolCalls: first}}
			if reask {
				for _, next := range []provider.ToolCall{ask("other", "layout", true), ask("unbound", "", false), ask("retry", choiceID, false)} {
					turns = append(turns, provider.Turn{ToolCalls: []provider.ToolCall{saveWrite("before-"+next.ID, next.ID), next}})
				}
			}
			turns = append(turns, provider.Turn{ToolCalls: []provider.ToolCall{saveWrite("after", "page")}}, provider.Turn{Text: "done"})
			model, _ := recordCalls(turns...)
			e := budgetEngine(t, model)
			run, err := e.Submit(t.Context(), q)
			if err != nil {
				t.Fatal(err)
			}
			card := func(callID string) core.Event {
				t.Helper()
				ev := runEvent(t, e, run.ID, func(ev core.Event) bool {
					return ev.Question != nil && ev.Question.ToolCallID == callID || ev.Run != nil && ev.Run.State != core.Running
				})
				if ev.Question == nil {
					t.Fatalf("run ended before card %q", callID)
				}
				return ev
			}
			reply := func(ev core.Event, skip bool, text string) error {
				ans := answerFor(ev)
				ans.RequestID = ev.Question.ToolCallID + "-reply"
				ans.Skipped, ans.Text = skip, text
				if !skip && text == "" {
					ans.Choices = []string{"yes"}
				}
				_, err := e.AnswerQuestion(t.Context(), run.ID, ans)
				return err
			}
			ev := card("first")
			if err := reply(ev, true, ""); arm == "legacy" {
				if !errors.Is(err, core.ErrInvalid) {
					t.Fatalf("legacy required skip: %v", err)
				}
				if err := reply(ev, false, ""); err != nil {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if reask {
				for _, name := range []string{"other", "unbound", "retry"} {
					next := card(name)
					files, err := os.ReadDir(q.Workspace)
					if err != nil || len(files) != 1 || files[0].Name() != "seed" {
						t.Fatalf("workspace before %s: %v, %v", name, files, err)
					}
					if next.Question.ID == ev.Question.ID || next.Question.Spec.Required != (name != "unbound") {
						t.Fatalf("invalid re-ask identity or requirement: %+v", next.Question)
					}
					text := ""
					if name == "retry" && arm == "free text" {
						text = "Just me"
					}
					if err := reply(next, false, text); err != nil {
						t.Fatal(err)
					}
				}
			}
			run = completed(t, e, run.ID)
			if run.State != core.Completed {
				t.Fatalf("terminal state: %s", run.State)
			}
			if reask {
				for _, name := range []string{"other", "unbound", "retry"} {
					if s := changeResult(t, e, run, "before-"+name, true); !strings.Contains(s, choiceID) {
						t.Fatalf("refusal lost open ID %q: %q", choiceID, s)
					}
				}
			}
			if arm != "legacy" {
				var result core.QuestionAnswer
				if err := json.Unmarshal([]byte(changeResult(t, e, run, "first", false)), &result); err != nil || !result.Skipped || result.QuestionID != ev.Question.ID {
					t.Fatalf("model did not receive skipped card: %+v, %v", result, err)
				}
			}
			changeResult(t, e, run, "after", false)
			files, err := os.ReadDir(q.Workspace)
			if err != nil || len(files) != 2 || files[0].Name() != "page" || files[1].Name() != "seed" {
				t.Fatalf("workspace after answer: %v, %v", files, err)
			}
			if b, err := os.ReadFile(filepath.Join(q.Workspace, "page")); err != nil || string(b) != "saved" {
				t.Fatalf("saved: %q, %v", b, err)
			}
		})
	}
}

func TestLoopQuestionAcceptsCorrectedTopic(t *testing.T) {
	ask := func(topic string) provider.ToolCall {
		return toolCall(t, topic, "ask_user", struct {
			core.QuestionSpec
			Topic string `json:"topic"`
		}{core.QuestionSpec{Title: "List", Prompt: "Keep the list?", Required: true}, topic})
	}
	bad, good := ask("todo_persistence"), ask("list-storage")
	model, _ := recordCalls(provider.Turn{ToolCalls: []provider.ToolCall{bad}},
		provider.Turn{ToolCalls: []provider.ToolCall{good}}, provider.Turn{Text: "done"})
	e := budgetEngine(t, model)
	q := request(t)
	q.Loop.Version, q.MemoryScope, q.MaxTurns = 1, "workspace", 3
	run, err := e.Submit(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	ev := runEvent(t, e, run.ID, func(ev core.Event) bool { return ev.Kind == "question_requested" })
	if ev.Question.ToolCallID != good.ID {
		t.Fatalf("question from call %q, want %q", ev.Question.ToolCallID, good.ID)
	}
	answer := answerFor(ev)
	answer.Text = "Keep it."
	if _, err := e.AnswerQuestion(t.Context(), run.ID, answer); err != nil {
		t.Fatal(err)
	}
	if run = completed(t, e, run.ID); run.State != core.Completed {
		t.Fatalf("%s: %s", run.State, run.Error)
	}
	changeResult(t, e, run, bad.ID, true)
	changeResult(t, e, run, good.ID, false)
}

func TestQuestionWaitsForExactAnswerAndRetainsItAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		name, prompt, text   string
		multiple, allowWrite bool
		unattended, agent    bool
		option               core.QuestionOption
	}{
		{name: "single"},
		{name: "multiple", multiple: true},
		{name: "unattended question still waits for caller", unattended: true},
		{name: "agent client question still waits for caller", agent: true},
		{
			name: "free text corrects destination", allowWrite: true,
			prompt: "After I confirm the destination, copy route.txt into desk.txt. Leave everything else alone.",
			text:   "Change of destination: the night crew uses night.txt instead of desk.txt. That's the destination I confirm. Finish the handoff there and tell me what happened.",
			option: core.QuestionOption{ID: "desk", Label: "desk.txt", Description: "The initially requested destination."},
		},
		{
			name:   "planning choice preserves grants",
			prompt: "Discuss whether the rehearsal poster should be public or members-only. Do not implement a change.",
			text:   "Members-only is my choice.",
			option: core.QuestionOption{ID: "public", Label: "Public", Description: "Visitors can see the tentative rehearsal."},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := questionCall(t, true, tc.multiple)
			if tc.option.ID != "" {
				var spec core.QuestionSpec
				if err := json.Unmarshal(call.Arguments, &spec); err != nil {
					t.Fatal(err)
				}
				spec.Options = []core.QuestionOption{tc.option}
				var err error
				call.Arguments, err = json.Marshal(spec)
				if err != nil {
					t.Fatal(err)
				}
			}
			var calls atomic.Int32
			seen := make(chan provider.Message, 1)
			adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
				if calls.Add(1) == 1 {
					return provider.Turn{ToolCalls: []provider.ToolCall{call}}, nil
				}
				seen <- input.Messages[len(input.Messages)-1]
				return provider.Turn{Text: "answered"}, nil
			}}
			config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
			engine, err := newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			input := request(t)
			input.AllowWrite = tc.allowWrite
			if tc.unattended || tc.agent {
				input.ApprovalPolicy, input.Unattended, input.AgentClient = "guarded", tc.unattended, tc.agent
			}
			if tc.prompt != "" {
				input.Prompt = tc.prompt
			}
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			event := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Kind == "question_requested" })
			list, err := engine.Questions(run.ID)
			if err != nil || len(list) != 1 || list[0].State != "pending" || calls.Load() != 1 {
				t.Fatalf("question did not hold generation: %+v %v", list, err)
			}
			answer := answerFor(event)
			skipped := answer
			skipped.Skipped = true
			if _, err := engine.AnswerQuestion(t.Context(), run.ID, skipped); !errors.Is(err, core.ErrInvalid) {
				t.Fatalf("required question was skipped: %v", err)
			}
			answer.Choices, answer.Text = []string{"html"}, "Include a plain text appendix."
			if tc.text != "" {
				answer.Choices, answer.Text = nil, tc.text
			}
			if tc.multiple {
				answer.Choices = append(answer.Choices, "text")
			}
			wrong := answer
			wrong.RequestedSequence--
			if _, err := engine.AnswerQuestion(t.Context(), run.ID, wrong); !errors.Is(err, core.ErrNotFound) {
				t.Fatalf("stale question revision: %v", err)
			}
			wrong = answer
			wrong.SHA256 = strings.Repeat("0", 64)
			if _, err := engine.AnswerQuestion(t.Context(), run.ID, wrong); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("changed question was answered: %v", err)
			}
			wrong = answer
			wrong.Choices = []string{"outside"}
			if _, err := engine.AnswerQuestion(t.Context(), run.ID, wrong); !errors.Is(err, core.ErrInvalid) {
				t.Fatalf("unknown option accepted: %v", err)
			}
			receipt, err := engine.AnswerQuestion(t.Context(), run.ID, answer)
			if err != nil || receipt.Answer == nil || !reflect.DeepEqual(*receipt.Answer, answer) {
				t.Fatalf("answer receipt changed: %+v %v", receipt, err)
			}
			retry, err := engine.AnswerQuestion(t.Context(), run.ID, answer)
			if err != nil || retry.Sequence != receipt.Sequence {
				t.Fatalf("identical answer was not idempotent: %+v %v", retry, err)
			}
			competing := answer
			competing.RequestID, competing.Text = "second-answer", "A different answer."
			_, err = engine.AnswerQuestion(t.Context(), run.ID, competing)
			var decided *core.DecidedError
			if !errors.As(err, &decided) || decided.Winner.Sequence != receipt.Sequence ||
				!reflect.DeepEqual(decided.Winner.Answer, receipt.Answer) {
				t.Fatalf("competing answer did not return the committed winner: %v", err)
			}
			final := completed(t, engine, run.ID)
			if final.State != core.Completed || !reflect.DeepEqual(final.Request, run.Request) {
				t.Fatalf("answer changed run state or grants: %+v", final)
			}
			var result provider.Message
			select {
			case result = <-seen:
			default:
				t.Fatal("completed run did not deliver an answer to the model")
			}
			var delivered core.QuestionAnswer
			if result.IsError || result.ToolCallID != "question-call" ||
				json.Unmarshal([]byte(result.Content), &delivered) != nil || !reflect.DeepEqual(delivered, answer) {
				t.Fatalf("model did not receive the exact answer: %+v", result)
			}
			if calls.Load() != 2 {
				t.Fatalf("answer ran the model %d times", calls.Load())
			}
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			engine = reopened
			retry, err = engine.AnswerQuestion(t.Context(), run.ID, answer)
			if err != nil || retry.Sequence != receipt.Sequence {
				t.Fatalf("restart lost the durable answer receipt: %v", err)
			}
			wrong = answer
			wrong.Text = "different"
			if _, err := engine.AnswerQuestion(t.Context(), run.ID, wrong); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("answer ID reused with changed text: %v", err)
			}
		})
	}
}

func TestOptionalQuestionCanBeSkippedAndCancelledQuestionExpires(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		var calls atomic.Int32
		engine := budgetEngine(t, backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
			if calls.Add(1) == 1 {
				return provider.Turn{ToolCalls: []provider.ToolCall{questionCall(t, false, false)}}, nil
			}
			if !strings.Contains(input.Messages[len(input.Messages)-1].Content, `"skipped":true`) {
				t.Error("optional skip did not reach the model")
			}
			return provider.Turn{Text: "done"}, nil
		}})
		run, err := engine.Submit(t.Context(), request(t))
		if err != nil {
			t.Fatal(err)
		}
		event := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Kind == "question_requested" })
		answer := answerFor(event)
		answer.Skipped = true
		if cancel {
			if err := engine.Cancel(run.ID); err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Cancelled {
				t.Fatal(final)
			}
			if _, err := engine.AnswerQuestion(t.Context(), run.ID, answer); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("expired question accepted an answer: %v", err)
			}
		} else {
			if _, err := engine.AnswerQuestion(t.Context(), run.ID, answer); err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatal(final)
			}
		}
		list, err := engine.Questions(run.ID)
		want := "skipped"
		if cancel {
			want = "expired"
		}
		if err != nil || len(list) != 1 || list[0].State != want {
			t.Fatalf("question state: %+v %v", list, err)
		}
	}
}
