package threadindex

import (
	"bytes"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
	"github.com/bivlabs/biv/core/internal/tools"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestItemCursorResumesAtEveryEvent(t *testing.T) {
	at := time.Unix(1, 0)
	r := core.Run{ID: "r", SessionID: "s", State: core.Running, SessionIndex: 1, CreatedAt: at, UpdatedAt: at}
	r.Request.Loop.Version = 1
	ended := r
	ended.State = core.Failed
	call := &provider.ToolCall{ID: "x", Name: "read_file"}
	events := []core.Event{
		{Kind: "state", Run: &r},
		{Kind: "brief", Brief: &looprules.Brief{PlanPage: "private plan"}},
		{Kind: "todo", Todo: []looprules.Todo{{ID: "one", Title: "private step", Status: looprules.Doing}}},
		{Kind: "thinking_delta", Text: "private thought"},
		{Kind: "thinking_delta", Text: "still thinking"},
		{Kind: "text_delta", Text: "private reply"},
		{Kind: "text_delta", Text: "still replying"},
		{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{CallID: "x"}},
		{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{CallID: "y"}},
		{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{CallID: "x", Complete: true}},
		{Kind: "tool_started", ToolCall: call},
		{Kind: "model_request", ModelRequest: &core.ModelRequest{Attempt: 2}},
		{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{CallID: "y"}},
		{Kind: "text_delta", Text: "another attempt"},
		{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "final"}},
		{Kind: "question_requested", Question: &core.QuestionRequest{ID: "q", SHA256: "digest"}},
		{Kind: "approval_requested", Approval: &core.ApprovalRequest{ID: "a", SHA256: "digest"}},
		{Kind: "question_answered", Answer: &core.QuestionAnswer{QuestionID: "q", RequestedSequence: 16, SHA256: "digest"}},
		{Kind: "approval_decided", ApprovalDecision: &core.ApprovalDecision{ApprovalID: "a", RequestedSequence: 17, SHA256: "digest", Decision: "approve"}},
		{Kind: "state", Run: &ended}, {Kind: "text_delta", Text: "ignore after terminal"},
	}
	resumesAtEveryEvent(t, r, events)
	write := func(content string, done bool) core.Event {
		return core.Event{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{CallID: "w", Name: "write_file",
			Arguments: []byte(`{"path":"a.txt","content":"` + content + `"}`), Complete: done}}
	}
	resumesAtEveryEvent(t, r, []core.Event{
		{Kind: "state", Run: &r},
		{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{Repair: true, Gaps: []looprules.Gap{{Code: "missing_check"}}}},
		{Kind: "brief", Brief: &looprules.Brief{Goal: "private recheck"}},
		{Kind: "todo", Todo: []looprules.Todo{{ID: "one", Title: "private step", Status: looprules.Doing}}},
		write("private", false), write("private text", true),
		{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "w", Name: "write_file"}},
		{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "p", Name: "process_read"}},
		{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "b", Name: "set_brief"}},
		{Kind: "state", Run: &ended},
	})
	passed := 0
	resumesAtEveryEvent(t, r, []core.Event{
		{Kind: "state", Run: &r},
		{Kind: "command_finished", Command: &core.CommandEvidence{Receipt: tools.CommandReceipt{
			Argv: []string{"go", "test"}, Outcome: "exited", ExitCode: &passed, OutputState: "complete"}}},
		{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{}},
		{Kind: "state", Run: &ended},
	})
}

func resumesAtEveryEvent(t *testing.T, r core.Run, events []core.Event) {
	t.Helper()
	at := r.CreatedAt
	lookup := func(string) p.ItemKind { return p.ItemTool }
	for i := range events {
		events[i].Sequence = uint64(i + 1)
		events[i].Time = at
	}
	var prior store.Projection
	var got []store.Item
	for i, event := range events {
		run := r
		run.Sequence = event.Sequence
		s, err := begin(run, core.Prefix{Through: event.Sequence}, prior, int64(i), lookup)
		check(t, err)
		check(t, s.apply(event))
		rows, err := s.finish()
		check(t, err)
		prior = rows.Projection
		if bytes.Contains(prior.Continuation, []byte("private")) {
			t.Fatal("checkpoint includes item content")
		}
		got = append(got, rows.Items...)
		want, _, _ := present.Convert(present.English, events[:i+1], lookup)
		if state := s.items.Cursor().State; state != want.State {
			t.Fatalf("after %d: resumed %q, uninterrupted %q", event.Sequence, state, want.State)
		}
		if len(got) != len(want.Items) {
			t.Fatalf("after %d: %v vs %+v", event.Sequence, got, want.Items)
		}
		for j, item := range got {
			if item.Ordinal != int64(j) || item.ItemID != string(want.Items[j].ID) || item.Kind != string(want.Items[j].Kind) {
				t.Fatalf("after %d: %+v vs %+v", event.Sequence, item, want.Items[j])
			}
		}
	}
}
