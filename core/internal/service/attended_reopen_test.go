package service_test

import (
	"context"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func reopenedScreen(t *testing.T, f *memoryLife) context.Context {
	t.Helper()
	c := service.WithAttendanceConnection(f.tctx, f.task)
	service.EnablePairing(c, nil)
	if err := f.leavePair(c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestReopenedScreenSteersAsThePerson(t *testing.T) {
	m := &depthModel{started: make(chan struct{}, 1), release: make(chan struct{})}
	f := memoryLifeWithBackend(t, true, m)
	result, err := f.s.StartTurn(f.tctx, f.task, p.TurnStartParams{RequestKey: "running", Thread: f.thread, Text: "fixture:pause", InputSource: p.InputPasted})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-m.started:
	case <-f.tctx.Done():
		t.Fatal(f.tctx.Err())
	}
	c := reopenedScreen(t, f)
	cut, err := f.s.Cut(c, f.task, f.thread)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Read(c, f.task, p.ThreadReadParams{Thread: f.thread}, cut); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Steer(c, f.task, p.TurnSteerParams{RequestKey: "steer", Turn: result.Turn.ID, Text: "short answers", InputSource: p.InputTyped}); err != nil {
		t.Fatal(err)
	}
	close(m.release)
	id := core.RunID(result.Turn.ID)
	f.awaitTurn(t, id, "fixture:pause")
	_, events, _, err := f.s.Engine.Snapshot(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Kind == "instruction_queued" {
			if ev.Owner == nil {
				t.Fatal("the reopened screen's typed message is not the person's own")
			}
			return
		}
	}
	t.Fatal("no steered message")
}

func reopenTurn(t *testing.T, f *memoryLife, c context.Context, key, text string) (core.Run, uint64) {
	t.Helper()
	res, err := f.s.StartTurn(c, f.task, p.TurnStartParams{RequestKey: key, Thread: f.thread, Text: text, InputSource: p.InputTyped})
	if err != nil {
		t.Fatal(err)
	}
	return f.awaitTurn(t, core.RunID(res.Turn.ID), text)
}

func TestReopenedScreenAnswerBecomesPreference(t *testing.T) {
	for _, tc := range []string{"replaced-subscription", "reopened-screen"} {
		t.Run(tc, func(t *testing.T) {
			f := memoryLifeWithBackend(t, true, typedAnswerBackend{})
			c := f.tctx
			if tc == "reopened-screen" {
				c = reopenedScreen(t, f)
			}
			res, err := f.s.StartTurn(c, f.task, p.TurnStartParams{RequestKey: "first", Thread: f.thread, Text: "lookup paper", InputSource: p.InputTyped})
			if err != nil {
				t.Fatal(err)
			}
			asker := core.RunID(res.Turn.ID)
			q := typedAnswerWait(t, f, asker, func(ev core.Event) bool { return ev.Kind == "question_requested" })
			if tc == "replaced-subscription" {
				service.ForgetAttendanceBindings(c)
			}
			if _, err := f.s.Answer(c, f.task, p.QuestionAnswerParams{RequestKey: "answer", ID: q.Question.ID, Revision: q.Sequence,
				SHA256: q.Question.SHA256, Answer: p.Answer{Choices: []string{"linen"}}}); err != nil {
				t.Fatal(err)
			}
			answered := typedAnswerWait(t, f, asker, func(ev core.Event) bool { return ev.Kind == "question_answered" })
			if answered.Owner == nil {
				t.Fatal("the answer is not the person's own")
			}
			f.awaitTurn(t, asker, "lookup paper")
			snap, err := f.s.Engine.SearchMemory(f.tctx, memory.Query{Scope: "all", Workspace: f.ws})
			if err != nil {
				t.Fatal(err)
			}
			if len(snap.Entries) != 1 || snap.Entries[0].ID != "preference-paper" || snap.Entries[0].Content != "linen" {
				t.Fatalf("entries=%v", snap.Entries)
			}
		})
	}
}

func TestReopenedScreenControlsMemory(t *testing.T) {
	f := newMemoryLife(t, true)
	first, firstSeq := f.turn(t, "Remember short paragraphs", p.InputTyped)
	c := reopenedScreen(t, f)
	if _, err := f.m.List(c, f.task, ref(first)); err != nil {
		t.Fatalf("list from the reopened screen: %v", err)
	}
	service.ForgetAttendanceBindings(f.tctx)
	kept, err := f.m.Save(f.tctx, f.task, change(first, firstSeq, "preference-wording", "short paragraphs", 0))
	if err != nil || kept.Revision == 0 {
		t.Fatalf("save after a replaced subscription %+v %v", kept, err)
	}
	r, seq := reopenTurn(t, f, c, "reopened", "Remember numbered lists")
	saved, err := f.m.Save(c, f.task, change(r, seq, "preference-lists", "numbered lists", 0))
	if err != nil || saved.Revision == 0 {
		t.Fatalf("save from the reopened screen %+v %v", saved, err)
	}
	got, err := f.m.List(c, f.task, ref(r))
	if err != nil || len(got.Notes) != 2 {
		t.Fatalf("list %+v %v", got, err)
	}
}
