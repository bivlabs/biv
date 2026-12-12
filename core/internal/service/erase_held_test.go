package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

const (
	eraseHeldWord   = "Zephyrine"
	eraseHeldPrompt = "lookup paper for " + eraseHeldWord + " cards"
)

type eraseHeldBackend struct{ turnFixture }

func (eraseHeldBackend) Complete(ctx context.Context, in provider.Input, emit func(string) error) (provider.Turn, error) {
	last := in.Messages[len(in.Messages)-1]
	if last.Role == provider.User && last.Content == eraseHeldPrompt {
		in.Messages = append(slices.Clone(in.Messages[:len(in.Messages)-1]), provider.Message{Role: provider.User, Content: "lookup paper"})
		return typedAnswerBackend{}.Complete(ctx, in, emit)
	}
	return provider.Turn{Text: "Done."}, nil
}

func eraseHeldJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func eraseHeldUntil(t *testing.T, f *memoryLife, id core.RunID, want core.State) core.Run {
	t.Helper()
	for {
		run, changed, err := f.s.Engine.Status(id)
		if err != nil || run.State == want {
			if err != nil {
				t.Fatal(err)
			}
			return run
		}
		select {
		case <-changed:
		case <-f.tctx.Done():
			t.Fatalf("%s while waiting for %s: %v", run.State, want, f.tctx.Err())
		}
	}
}

func TestEraseRefusesAHeldRunWhileItsWorkerLives(t *testing.T) {
	for _, settle := range []string{"answered", "stopped"} {
		t.Run(settle, func(t *testing.T) {
			f := memoryLifeWithBackend(t, true, eraseHeldBackend{})
			th, err := f.s.Start(f.tctx, f.task, p.ThreadStartParams{Workspace: f.ws, Attendance: p.Unattended, RequestKey: "offline"})
			if err != nil {
				t.Fatal(err)
			}
			res, err := f.s.StartTurn(f.tctx, f.task, p.TurnStartParams{RequestKey: "held", Thread: th.Thread.ID, Text: eraseHeldPrompt, InputSource: p.InputTyped})
			if err != nil {
				t.Fatal(err)
			}
			held := core.RunID(res.Turn.ID)
			q := typedAnswerWait(t, f, held, func(ev core.Event) bool { return ev.Kind == "question_requested" })
			asked := typedAnswerWait(t, f, held, func(ev core.Event) bool {
				return ev.Message != nil && ev.Message.Role == provider.User && ev.Message.Content == eraseHeldPrompt
			})
			eraseHeldUntil(t, f, held, core.NeedsAnswer)
			start := utf8.RuneCountInString(eraseHeldPrompt[:strings.Index(eraseHeldPrompt, eraseHeldWord)])
			mark, err := f.s.Engine.Forget(f.tctx, core.ForgetRequest{RequestID: "forget-held", Key: memory.Key{Scope: "workspace", Workspace: f.ws},
				Source: &core.ForgetSource{RunID: held, Sequence: asked.Sequence, Start: start, End: start + len(eraseHeldWord)}})
			if err != nil {
				t.Fatal(err)
			}
			journal := func() string {
				run, events, _, err := f.s.Engine.Snapshot(held, 0)
				if err != nil {
					t.Fatal(err)
				}
				return eraseHeldJSON(t, run) + eraseHeldJSON(t, events)
			}
			erase := func() error {
				request := core.EraseRequest{Records: []memory.Key{mark.Entry.Key}}
				scope, err := f.s.Engine.EraseScope(f.tctx, request)
				if err != nil {
					t.Fatal(err)
				}
				request.RequestID, request.Token, request.OwnerInput = "erase-held", scope.Token, &core.OwnerInput{}
				_, err = f.s.Engine.Erase(f.tctx, request)
				if blocked := slices.Contains(scope.BlockedBy, held); blocked != (err != nil) {
					t.Fatalf("blocked by %v, erase %v", scope.BlockedBy, err)
				}
				return err
			}
			before := journal()
			if err := erase(); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("erasure while the worker waits: %v", err)
			}
			if journal() != before {
				t.Fatal("a refused erasure rewrote the held run")
			}
			if settle == "answered" {
				if _, err := f.s.Answer(f.tctx, f.task, p.QuestionAnswerParams{RequestKey: "answer", ID: q.Question.ID, Revision: q.Sequence,
					SHA256: q.Question.SHA256, Answer: p.Answer{Choices: []string{"linen"}}, InputSource: p.InputTyped}); err != nil {
					t.Fatal(err)
				}
				eraseHeldUntil(t, f, held, core.AnswerReady)
				if !errors.Is(erase(), core.ErrConflict) {
					t.Fatal("erasure while the answered worker waits to continue")
				}
				if _, err := f.s.Resume(f.tctx, f.task, p.TurnResumeParams{Turn: p.TurnID(held), Mode: p.ResumeContinue, RequestKey: "continue"}); err != nil {
					t.Fatal(err)
				}
				eraseHeldUntil(t, f, held, core.Completed)
			} else {
				if err := f.s.Engine.Cancel(held); err != nil {
					t.Fatal(err)
				}
				eraseHeldUntil(t, f, held, core.Cancelled)
			}
			if err := erase(); err != nil {
				t.Fatalf("erasure after the work settled: %v", err)
			}
			run, _, err := f.s.Engine.Status(held)
			if err != nil || strings.Contains(eraseHeldJSON(t, run), eraseHeldWord) {
				t.Fatalf("settled run after erasure: %s %v", eraseHeldJSON(t, run), err)
			}
		})
	}
}
