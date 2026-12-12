package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestSelectionEraseProbe(t *testing.T) {
	for _, ids := range [][]string{{"x"}, {"x", "y"}} {
		t.Run(strings.Join(ids, "+"), func(t *testing.T) {
			f := newApplicabilityFixture(t)
			ctx := t.Context()
			ws := f.key.Workspace
			r := Run{ID: "selection", SessionID: "selection", SessionIndex: 1, State: Completed, Request: Request{Workspace: ws, MemoryScope: "workspace", Loop: LoopRequest{Version: 1}}}
			a := QuestionAnswer{RequestID: "owner-answer", QuestionID: "card", Choices: ids}
			result, err := encodeRunTool(a, nil)
			if err != nil {
				t.Fatal(err)
			}
			j := aarJournal(t, r, Event{Kind: "question_answered", Answer: &a, Owner: &OwnerMark{}}, Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: "pick", Content: result}})
			f.e.runs[r.ID] = &activeRun{journal: j}
			facts, err := f.e.sourceFactsLocked(ctx, memory.Source{RunID: string(r.ID), Sequence: 2})
			if err != nil {
				t.Fatal(err)
			}
			want := strings.Join(ids, ", ")
			src := memory.Source{Workspace: ws, RunID: string(r.ID), Sequence: 2, Speaker: "owner", Quote: want, End: len(want), SHA256: facts.sha256}
			key := memory.Key{Workspace: ws, Scope: "workspace", ID: "preference-marks"}
			entry, err := f.e.Memory.Apply(ctx, memory.Change{Key: key, RequestID: "selection-note", Content: want, Metadata: &memory.Metadata{V: 1, Type: "preference", Kind: "explicit", State: "active", UID: "m-aaaaaaaaaaaaaaaaaaaa", Project: "p-aaaaaaaaaaaaaaaa", Reason: "Selection", Detail: result, Sources: []memory.Source{src}}}, memory.Origin{Kind: "memory_policy", RunID: string(r.ID)})
			if err != nil {
				t.Fatal(err)
			}
			req := EraseRequest{Records: []memory.Key{key}}
			other := memory.Key{Workspace: ws, Scope: "workspace", ID: "fact-card"}
			_, err = f.e.Memory.Apply(ctx, memory.Change{Key: other, RequestID: "card-fact", Content: "Card was answered.", Metadata: &memory.Metadata{V: 1, Type: "fact", Kind: "explicit", State: "active", UID: "m-bbbbbbbbbbbbbbbbbbbb", Project: "p-aaaaaaaaaaaaaaaa", Reason: "Card", Sources: []memory.Source{src}}}, memory.Origin{Kind: "memory_policy", RunID: string(r.ID)})
			if err != nil {
				t.Fatal(err)
			}
			preview, err := f.e.EraseScope(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			path := "/answer/choices"
			if len(ids) == 1 {
				path += "/0"
			}
			if !slices.Contains(preview.Affected, other) || !slices.ContainsFunc(preview.Events, func(ev ErasedEvent) bool {
				return ev.RunID == r.ID && ev.Sequence == src.Sequence && ev.Source && slices.Contains(ev.Fields, ErasedRange{Path: path, End: len(want)})
			}) {
				t.Fatalf("missing span over %d selected IDs: %+v", len(ids), preview.Events)
			}
			req.RequestID, req.Token, req.OwnerInput = "erase-selection", preview.Token, &OwnerInput{}
			receipt, err := f.e.Erase(ctx, req)
			if err != nil || receipt.Events != len(preview.Events) {
				t.Fatal(receipt, err)
			}
			_, stored, _, err := f.e.Snapshot(r.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(stored[1].Answer.Choices) != len(ids) || stored[1].Redaction == nil || stored[2].Redaction == nil {
				t.Fatal("source or tool result not erased")
			}
			for _, v := range stored[1].Answer.Choices {
				if v != "*" {
					t.Fatalf("persisted ID %q", v)
				}
			}
			if strings.Contains(stored[2].Message.Content, `"choices"`) {
				t.Fatal("original receipt persisted")
			}
			requoted, err := f.e.MemorySource(ctx, other, 0, 0)
			if err != nil || requoted.Source.Quote != memory.Mask(want) {
				t.Fatal(requoted.Source, err)
			}
			msgs := []provider.Message{{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "pick", Name: "ask_user"}, {ID: "recall", Name: "ask_user"}}}, *stored[2].Message, {Role: provider.ToolRole, ToolCallID: "recall", Content: fmt.Sprintf(`{"revision":%d,"earlier_choice":%q}`, entry.Revision, want)}}
			var recall *memoryRecall
			frame := &memoryFrame{recall: &recall, state: &contextState{messages: msgs}}
			call := context.WithValue(ctx, memoryFrameKey{}, frame)
			in, err := f.e.memoryModelInput(call, j, provider.Input{}, memoryInputBudget, nil)
			if err != nil {
				t.Fatal(err)
			}
			in, err = f.e.memoryModelInput(call, j, in, memoryInputGenerate, nil)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(in.System, `"text":"`+want+`"`) || strings.Contains(in.Messages[1].Content, `"choices"`) || strings.Contains(in.Messages[2].Content, `"earlier_choice"`) {
				t.Fatal("erased selection reached model input")
			}
		})
	}
}

func TestCorrectionSupersedesPinnedPreference(t *testing.T) {
	f := newApplicabilityFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const old, newValue = "fixture-A", "fixture-A-long"
	key := memory.Key{Workspace: f.key.Workspace, Scope: "workspace", ID: "preference-paper"}
	a, b := f.source(t, "original", key.Workspace, old), f.source(t, "correction", key.Workspace, newValue)
	write := func(src memory.Source, rev uint64, id string) (memory.Entry, error) {
		return f.e.Memory.Apply(ctx, memory.Change{Key: key, RequestID: id, ExpectedRevision: rev, Content: src.Quote, Metadata: &memory.Metadata{V: 1, Type: "preference", UID: "m-aaaaaaaaaaaaaaaaaaaa", Project: "p-aaaaaaaaaaaaaaaa", Kind: "explicit", State: "active", Reason: "Selected", Sources: []memory.Source{src}}}, memory.Origin{Kind: "memory_policy", RunID: src.RunID})
	}
	first, err := write(a, 0, "first")
	if err != nil {
		t.Fatal(err)
	}
	thread := func(id string, history []provider.Message) (*journal, context.Context, *memoryFrame) {
		r := Run{ID: RunID(id), SessionID: SessionID(id), SessionIndex: 1, State: Running, Request: Request{Workspace: key.Workspace, Prompt: "read", MemoryScope: "workspace"}}
		r.Request.Loop.Version = 1
		j := aarJournal(t, r)
		f.e.runs[r.ID] = &activeRun{journal: j}
		recall, err := f.e.recallMemory(ctx, j, r, r.Request)
		if err != nil {
			t.Fatal(err)
		}
		frame := &memoryFrame{recall: &recall, state: &contextState{messages: history}}
		return j, context.WithValue(ctx, memoryFrameKey{}, frame), frame
	}
	oldResult, _ := json.Marshal(first)
	j, callCtx, frame := thread("reader", []provider.Message{
		{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "get", Name: "memory_get"}, {ID: "file", Name: "read_file"}, {ID: "source", Name: "read_input"}}},
		{Role: provider.ToolRole, ToolCallID: "get", Content: string(oldResult)},
		{Role: provider.ToolRole, ToolCallID: "file", Content: old, Native: &provider.NativeState{Provider: provider.OpenAI}},
		{Role: provider.ToolRole, ToolCallID: "source", Content: `{"source_ref":{"sha256":"` + a.SHA256 + `"},"data_base64":"Zml4dHVyZS1B"}`},
	})
	budget := func(cx context.Context, j *journal) provider.Input {
		t.Helper()
		in, err := f.e.memoryModelInput(cx, j, provider.Input{}, memoryInputBudget, nil)
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	admitted := budget(callCtx, j)
	if !strings.Contains(admitted.System, `"text":"`+old+`"`) {
		t.Fatal("missing initial pin")
	}
	proceed := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		select {
		case <-ctx.Done():
			result <- ctx.Err()
		case <-proceed:
			_, err := f.e.memoryModelInput(callCtx, j, admitted, memoryInputGenerate, nil)
			result <- err
		}
	}()
	second, err := write(b, first.Revision, "second")
	if err != nil || second.Key != first.Key || second.Revision <= first.Revision {
		t.Fatal(second, err)
	}
	if _, err = write(a, first.Revision, "stale"); !errors.Is(err, memory.ErrConflict) {
		t.Fatal("stale CAS", err)
	}
	close(proceed)
	select {
	case err := <-result:
		if !errors.Is(err, errCommonMemoryChanged) {
			t.Fatalf("unbudgeted generation: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check := func(cx context.Context, j *journal, frame *memoryFrame) {
		t.Helper()
		in, err := f.e.memoryModelInput(cx, j, budget(cx, j), memoryInputGenerate, nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(in.System, `"text":"`+old+`"`) || !strings.Contains(in.System, `"text":"`+newValue+`"`) {
			t.Fatalf("incorrect effective bundle: %s", in.System)
		}
		for _, m := range in.Messages {
			if m.ToolCallID == "file" {
				if m.Content != old || m.Native == nil {
					t.Fatal("unrelated file result lost")
				}
				continue
			}
			if strings.Contains(m.Content, old) || strings.Contains(m.Content, a.SHA256) {
				t.Fatalf("superseded evidence in message: %s", m.Content)
			}
		}
		run, _ := j.state()
		entry, err := rememberedTopic(cx, runTools{engine: f.e, run: run}, "paper")
		if err != nil || entry == nil || entry.Revision != second.Revision || len(entry.Metadata.Sources) != 1 || entry.Metadata.Sources[0] != b || (*frame.recall).bundleRevision < second.Revision {
			t.Fatal(entry, err)
		}
	}
	check(callCtx, j, frame)
	fresh, next, newFrame := thread("fresh", nil)
	check(next, fresh, newFrame)
	if frame.state.messages[1].Content != string(oldResult) {
		t.Fatal("audit context mutated")
	}
	rows, err := f.e.Memory.History(key)
	if err != nil || len(rows) != 2 || rows[0].Change.Metadata.Sources[0] != a {
		t.Fatal(rows, err)
	}
}
