package service_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

type typedAnswerBackend struct{ turnFixture }

func (typedAnswerBackend) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	last := in.Messages[len(in.Messages)-1]
	if last.Role != provider.User {
		return provider.Turn{Text: "Done."}, nil
	}
	switch last.Content {
	case "delegate paper":
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "delegate", Name: "task_spawn",
			Arguments: []byte(`{"request_id":"paper","prompt":"lookup paper","allow_delegate":false,"max_turns":2}`)}}}, nil
	case "lookup paper":
		args := `{"title":"Paper","prompt":"Paper?","options":[{"id":"linen","label":"Linen","description":"Fiber"},{"id":"use-tabs","label":"Tabs","description":"Indent"}],"required":true,"multi_select":false}`
		for _, tool := range in.Tools {
			if tool.Name == "ask_user" && strings.Contains(string(tool.Parameters), `"topic"`) {
				args = `{"topic":"paper",` + args[1:]
			}
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "pick-paper", Name: "ask_user", Arguments: []byte(args)}}}, nil
	}
	return provider.Turn{Text: "Done."}, nil
}

type typedAnswerCase struct {
	name                                string
	source                              p.InputSource
	answer                              p.Answer
	unpaired, unattended, child, legacy bool
	save                                bool
}

func typedAnswerWait(t *testing.T, f *memoryLife, id core.RunID, match func(core.Event) bool) core.Event {
	t.Helper()
	var cursor uint64
	for {
		r, events, changed, err := f.s.Engine.Snapshot(id, cursor)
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

func typedAnswerFlow(t *testing.T, tc typedAnswerCase) (*memoryLife, core.Event) {
	t.Helper()
	f := memoryLifeWithBackend(t, true, typedAnswerBackend{})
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
	if tc.unpaired {
		f.tctx = service.WithAttendanceConnection(f.tctx, f.task)
		newThread(p.Attended, "not-paired")
	}
	if tc.legacy {
		interactive := f.s.Policy
		f.s.Policy = func(g turnpolicy.Grants, first bool, reads int) turnpolicy.Options {
			o := interactive(g, first, reads)
			o.LoopVersion, o.Reads = 0, 0
			return o
		}
	}
	prompt := "lookup paper"
	if tc.child {
		prompt = "delegate paper"
	}
	res, err := f.s.StartTurn(f.tctx, f.task, p.TurnStartParams{RequestKey: "first", Thread: f.thread, Text: prompt, InputSource: p.InputTyped})
	if err != nil {
		t.Fatal(err)
	}
	asker := core.RunID(res.Turn.ID)
	if tc.child {
		spawned := typedAnswerWait(t, f, asker, func(ev core.Event) bool { return ev.Kind == "task_spawned" && ev.TaskResult != nil })
		asker = spawned.TaskResult.Run.ID
	}
	q := typedAnswerWait(t, f, asker, func(ev core.Event) bool { return ev.Kind == "question_requested" })
	if _, err := f.s.Answer(f.tctx, f.task, p.QuestionAnswerParams{RequestKey: "answer", ID: q.Question.ID, Revision: q.Sequence,
		SHA256: q.Question.SHA256, Answer: tc.answer, InputSource: tc.source}); err != nil {
		t.Fatal(err)
	}
	answered := typedAnswerWait(t, f, asker, func(ev core.Event) bool { return ev.Kind == "question_answered" })
	for {
		r, changed, err := f.s.Engine.Status(asker)
		if err != nil {
			t.Fatal(err)
		}
		if tc.unattended && r.State == core.AnswerReady || !tc.unattended && r.State == core.Completed {
			return f, answered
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

func TestTypedAnswerBecomesInterviewPreference(t *testing.T) {
	typed := p.Answer{Text: "violet paper"}
	for _, tc := range []typedAnswerCase{
		{name: "typed", source: p.InputTyped, answer: typed, save: true},
		{name: "pasted", source: p.InputPasted, answer: typed},
		{name: "no-source", answer: typed},
		{name: "text-with-choice", source: p.InputTyped, answer: p.Answer{Choices: []string{"linen"}, Text: "violet paper"}},
		{name: "unpaired", source: p.InputTyped, answer: typed, unpaired: true},
		{name: "unattended", source: p.InputTyped, answer: typed, unattended: true},
		{name: "sub-agent", source: p.InputTyped, answer: typed, child: true},
		{name: "without-loop-1", source: p.InputTyped, answer: typed, legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, answered := typedAnswerFlow(t, tc)
			a := answered.Answer
			if a.Skipped || a.Text != tc.answer.Text || len(a.Choices) != len(tc.answer.Choices) || (answered.Owner != nil) != tc.save {
				t.Fatalf("answer=%+v owner=%t want %t", a, answered.Owner != nil, tc.save)
			}
			snap, err := f.s.Engine.SearchMemory(f.tctx, memory.Query{Scope: "all", Workspace: f.ws})
			if err != nil {
				t.Fatal(err)
			}
			if !tc.save {
				if len(snap.Entries) != 0 {
					t.Fatalf("saved %v", snap.Entries)
				}
				return
			}
			if len(snap.Entries) != 1 {
				t.Fatalf("entries=%v", snap.Entries)
			}
			entry := snap.Entries[0]
			if entry.ID != "preference-paper" || entry.Content != "violet paper" || len(entry.Metadata.Sources) != 1 {
				t.Fatal(entry)
			}
			src := entry.Metadata.Sources[0]
			if src.Speaker != "owner" || src.Quote != "violet paper" || src.RunID != string(answered.RunID) || src.Sequence != answered.Sequence {
				t.Fatal(src)
			}
		})
	}
}

func TestTypedAnswerKeptInTheOwnersWords(t *testing.T) {
	korean := p.Answer{Text: "보는 사람은 나만이에요"}
	for _, tc := range []struct {
		typedAnswerCase
		content string
	}{
		{typedAnswerCase{name: "typed-korean", source: p.InputTyped, answer: korean}, korean.Text},
		{typedAnswerCase{name: "pasted-korean", source: p.InputPasted, answer: korean}, ""},
		{typedAnswerCase{name: "unmarked-korean", answer: korean}, ""},
		{typedAnswerCase{name: "picked-option", answer: p.Answer{Choices: []string{"linen"}}}, "linen"},
		{typedAnswerCase{name: "picked-instruction-option", answer: p.Answer{Choices: []string{"use-tabs"}}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := typedAnswerFlow(t, tc.typedAnswerCase)
			snap, err := f.s.Engine.SearchMemory(f.tctx, memory.Query{Scope: "all", Workspace: f.ws})
			if err != nil {
				t.Fatal(err)
			}
			if tc.content == "" {
				if len(snap.Entries) != 0 {
					t.Fatalf("saved %v", snap.Entries)
				}
				return
			}
			if len(snap.Entries) != 1 || snap.Entries[0].ID != "preference-paper" || snap.Entries[0].Content != tc.content {
				t.Fatalf("entries=%v", snap.Entries)
			}
			key := snap.Entries[0].Key
			next, _ := f.turnIn(t, f.newThread(t), "make this week's report")
			_, events, _, err := f.s.Engine.Snapshot(next.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(events, func(ev core.Event) bool {
				return ev.Kind == "memory_bundle" && ev.Bundle != nil && slices.ContainsFunc(ev.Bundle.Entries, func(e core.BundleEntry) bool { return e.Key == key })
			}) {
				t.Fatal("the kept answer is not loaded in a new conversation")
			}
		})
	}
}

func TestTypedAnswerSourceSpeaker(t *testing.T) {
	typed := p.Answer{Text: "violet paper"}
	for _, tc := range []struct {
		typedAnswerCase
		speaker string
	}{
		{typedAnswerCase{name: "typed", source: p.InputTyped, answer: typed}, "owner"},
		{typedAnswerCase{name: "pasted", source: p.InputPasted, answer: typed}, "user"},
		{typedAnswerCase{name: "no-source", answer: typed}, "user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, answered := typedAnswerFlow(t, tc.typedAnswerCase)
			raw, err := json.Marshal(answered)
			if err != nil {
				t.Fatal(err)
			}
			text := answered.Answer.Text
			cite := func(id, speaker string) (core.MemorySourceRecord, error) {
				key := memory.Key{Scope: "user", ID: id}
				entry, err := f.s.Engine.Memory.Apply(f.tctx, memory.Change{Key: key, RequestID: id, Content: "Answered about paper",
					Metadata: &memory.Metadata{V: memory.TypedVersion, Type: "fact", UID: "m-" + strings.Repeat(id[len(id)-1:], 20), Kind: "observed", State: "active",
						Reason: "Quoted answer", Sources: []memory.Source{{Workspace: f.ws, RunID: string(answered.RunID), Sequence: answered.Sequence,
							SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Quote: text, Start: 0, End: utf8.RuneCountInString(text), Speaker: speaker}}}},
					memory.Origin{Kind: "memory_policy", RunID: string(answered.RunID)})
				if err != nil {
					t.Fatal(err)
				}
				return f.s.Engine.MemorySource(f.tctx, key, entry.Revision, 0)
			}
			resolved, err := cite("fact-paper-a", tc.speaker)
			if err != nil || resolved.Speaker != tc.speaker || resolved.Event == nil || resolved.Event.Sequence != answered.Sequence {
				t.Fatalf("speaker=%q want %q err=%v", resolved.Speaker, tc.speaker, err)
			}
			other := map[string]string{"owner": "user", "user": "owner"}[tc.speaker]
			if _, err := cite("fact-paper-b", other); err == nil {
				t.Fatalf("source resolved as speaker %q", other)
			}
		})
	}
}
