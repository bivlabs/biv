package service_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestPreferenceUsedInFreshThread(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		paired, unbound, unattended, save bool
		answer                            p.Answer
	}{
		{name: "typed", paired: true, save: true},
		{name: "selected", paired: true, save: true, answer: p.Answer{Choices: []string{"linen"}}},
		{name: "unpaired", answer: p.Answer{Choices: []string{"linen"}}},
		{name: "different-wire", paired: true, unbound: true, answer: p.Answer{Choices: []string{"linen"}}},
		{name: "unattended", paired: true, unattended: true, answer: p.Answer{Choices: []string{"linen"}}},
		{name: "free-text", paired: true, answer: p.Answer{Text: "linen"}},
		{name: "mixed", paired: true, answer: p.Answer{Choices: []string{"linen"}, Text: "other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemoryLife(t, true)
			pairedCtx := f.tctx
			newThread := func(att p.Attendance, key string) {
				th, err := f.s.Start(f.tctx, f.task, p.ThreadStartParams{Workspace: f.ws, Attendance: att, RequestKey: key})
				if err != nil {
					t.Fatal(err)
				}
				f.thread = th.Thread.ID
			}
			if tc.unattended {
				newThread(p.Unattended, "offline")
			}
			if !tc.paired {
				f.tctx = service.WithAttendanceConnection(pairedCtx, f.task)
				newThread(p.Attended, "not-paired")
			}
			var sourceRun core.RunID
			var sourceSeq uint64
			if tc.name == "typed" {
				r, seq := f.turn(t, "I prefer violet paper", p.InputTyped)
				sourceRun, sourceSeq = r.ID, seq
			} else {
				res, err := f.s.StartTurn(f.tctx, f.task, p.TurnStartParams{RequestKey: "first", Thread: f.thread, Text: "lookup paper", InputSource: p.InputTyped})
				if err != nil {
					t.Fatal(err)
				}
				sourceRun = core.RunID(res.Turn.ID)
				wait := func(match func(core.Event) bool) core.Event {
					t.Helper()
					var cursor uint64
					for {
						r, events, changed, err := f.s.Engine.Snapshot(sourceRun, cursor)
						if err != nil {
							t.Fatal(err)
						}
						for _, ev := range events {
							cursor = ev.Sequence
							if match(ev) {
								return ev
							}
						}
						if r.State != core.Running && r.State != core.NeedsAnswer {
							t.Fatalf("state=%s error=%s", r.State, r.Error)
						}
						select {
						case <-changed:
						case <-f.tctx.Done():
							t.Fatal(f.tctx.Err())
						}
					}
				}
				q := wait(func(ev core.Event) bool { return ev.Kind == "question_requested" })
				answerCtx := f.tctx
				if tc.unbound {
					answerCtx = service.WithAttendanceConnection(f.tctx, f.task)
				}
				_, err = f.s.Answer(answerCtx, f.task, p.QuestionAnswerParams{RequestKey: "answer", ID: q.Question.ID, Revision: q.Sequence, SHA256: q.Question.SHA256, Answer: tc.answer})
				if err != nil {
					t.Fatal(err)
				}
				event := wait(func(ev core.Event) bool { return ev.Kind == "question_answered" })
				sourceSeq = event.Sequence
				if (event.Owner != nil) != tc.save {
					t.Fatalf("owner=%t want %t", event.Owner != nil, tc.save)
				}
				if tc.unattended {
					for {
						r, _, changed, err := f.s.Engine.Snapshot(sourceRun, sourceSeq)
						if err != nil {
							t.Fatal(err)
						}
						if r.State == core.AnswerReady {
							break
						}
						if r.State != core.Running && r.State != core.NeedsAnswer {
							t.Fatalf("state=%s error=%s", r.State, r.Error)
						}
						select {
						case <-changed:
						case <-f.tctx.Done():
							t.Fatal(f.tctx.Err())
						}
					}
				} else {
					wait(func(ev core.Event) bool { return ev.Run != nil && ev.Run.State == core.Completed })
				}
			}
			query := memory.Query{Scope: "all", Workspace: f.ws}
			snap, err := f.s.Engine.SearchMemory(f.tctx, query)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.save {
				if len(snap.Entries) != 0 {
					t.Fatalf("saved %v", snap.Entries)
				}
				f.tctx = pairedCtx
				newThread(p.Attended, "now-owned")
				r, seq := f.turn(t, "I prefer violet paper", p.InputTyped)
				sourceRun, sourceSeq = r.ID, seq
				snap, err = f.s.Engine.SearchMemory(f.tctx, query)
				if err != nil {
					t.Fatal(err)
				}
			}
			if len(snap.Entries) != 1 {
				t.Fatalf("entries=%v", snap.Entries)
			}
			entry := snap.Entries[0]
			want := "linen"
			if tc.name == "typed" || !tc.save {
				want = "violet paper"
			}
			if entry.ID != "preference-paper" || entry.Content != want || entry.Revision == 0 || len(entry.Metadata.Sources) != 1 {
				t.Fatal(entry)
			}
			src := entry.Metadata.Sources[0]
			if src.Speaker != "owner" || src.Quote != want || src.RunID != string(sourceRun) || src.Sequence != sourceSeq {
				t.Fatal(src)
			}
			newThread(p.Attended, "fresh")
			r, _ := f.turn(t, "lookup paper", p.InputTyped)
			if r.Request.AllowMemoryWrite {
				t.Fatal("recall turn acquired a write grant")
			}
			_, events, _, err := f.s.Engine.Snapshot(r.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			recalled, used := 0, false
			for _, ev := range events {
				if ev.Kind == "question_requested" || ev.Approval != nil || ev.ApprovalDecision != nil {
					t.Fatalf("unexpected %s", ev.Kind)
				}
				if ev.Kind == "question_recalled" && ev.Text == entry.ID {
					recalled++
				}
				if ev.Message != nil && ev.Message.Role == provider.Assistant && ev.Message.Content == fmt.Sprintf("%d:%s", entry.Revision, want) {
					used = true
				}
			}
			h, err := f.s.Engine.Memory.History(entry.Key)
			if err != nil || len(h) != 1 || recalled != 1 || !used {
				t.Fatalf("history=%d recalled=%d used=%t err=%v", len(h), recalled, used, err)
			}
			if tc.name == "selected" {
				cut, err := f.m.Preview(f.tctx, f.task, p.MemoryControlRef{Turn: p.TurnID(r.ID), Scope: entry.Scope})
				if err != nil || len(cut.Keys) != 1 || cut.Events == 0 {
					t.Fatal(cut, err)
				}
				out, err := f.m.Confirm(f.mctx, f.manager, p.MemoryEraseConfirmation{SHA256: cut.SHA256})
				if err != nil || len(out.Erased) != 1 || out.Erased[0] != cut.Keys[0] || len(out.Remaining) != 0 {
					t.Fatal(out, err)
				}
				_, source, err := f.s.Engine.Event(sourceRun, sourceSeq)
				if err != nil || source.Redaction == nil || source.Answer.Choices[0] != "*****" {
					t.Fatal(source.Answer, err)
				}
				next, _ := f.turn(t, "list saved notes", p.InputTyped)
				observed := false
				for len(f.calls) > 0 {
					in := <-f.calls
					if in.RunID != string(next.ID) {
						continue
					}
					observed = true
					if strings.Contains(in.System, `"text":"linen"`) {
						t.Fatal("erased preference in system")
					}
					for _, msg := range in.Messages {
						if strings.Contains(msg.Content, `"earlier_choice":"linen"`) || msg.Role == provider.Assistant && msg.Content == fmt.Sprintf("%d:linen", entry.Revision) {
							t.Fatalf("erased recall in generation: %s", msg.Content)
						}
					}
				}
				if !observed {
					t.Fatal("missing post-erasure generation")
				}
			}
		})
	}
}
