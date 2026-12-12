package present

import (
	"encoding/base64"
	"reflect"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

type screen struct {
	turn      protocol.Turn
	approvals []protocol.Approval
	questions []protocol.Question
}

func (s *screen) accept(t *testing.T, c Change) {
	t.Helper()
	if s.turn.EndedAt != nil {
		t.Fatalf("change after turn completion: %s", c.Kind)
	}
	idx := func(id protocol.ItemID) int {
		return slices.IndexFunc(s.turn.Items, func(i protocol.Item) bool { return i.ID == id })
	}
	var d protocol.Display
	switch c.Kind {
	case TurnStarted, TurnUpdated, TurnCompleted:
		if c.Turn.Items != nil {
			t.Fatal("turn change repeated the item history")
		}
		items := s.turn.Items
		s.turn = *c.Turn
		s.turn.Items = items
		d = c.Turn.Display
	case ItemStarted:
		if idx(c.Item.ID) >= 0 || c.Item.State != protocol.ItemRunning {
			t.Fatalf("invalid start: %+v", c.Item)
		}
		s.turn.Items = append(s.turn.Items, *c.Item)
		d = c.Item.Display
	case ItemDelta:
		i := idx(c.Delta.Item)
		if i < 0 || s.turn.Items[i].State != protocol.ItemRunning || (c.Delta.Text == "") == (c.Delta.Output == "") {
			t.Fatalf("invalid delta: %+v", c.Delta)
		}
		item := &s.turn.Items[i]
		item.Text += c.Delta.Text
		if c.Delta.Output != "" {
			detail := *item.Detail
			detail.Output += c.Delta.Output
			item.Detail = &detail
		}
	case ItemCompleted:
		i := idx(c.Item.ID)
		if i < 0 || s.turn.Items[i].State != protocol.ItemRunning || c.Item.State == protocol.ItemRunning {
			t.Fatalf("invalid completion: %+v", c.Item)
		}
		s.turn.Items[i] = *c.Item
		d = c.Item.Display
	case ApprovalRequested:
		s.approvals = append(s.approvals, *c.Approval)
		d = c.Approval.Display
	case ApprovalResolved:
		i := slices.IndexFunc(s.approvals, func(a protocol.Approval) bool { return a.ID == c.Approval.ID })
		s.approvals[i] = *c.Approval
		d = c.Approval.Display
	case QuestionRequested:
		s.questions = append(s.questions, *c.Question)
		d = c.Question.Display
	case QuestionAnswered:
		i := slices.IndexFunc(s.questions, func(q protocol.Question) bool { return q.ID == c.Question.ID })
		s.questions[i] = *c.Question
		d = c.Question.Display
	default:
		t.Fatalf("unrecognized change: %s", c.Kind)
	}
	checkFixtureDisplay(t, d)
}

func assistant(text string) core.Event {
	return core.Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: text}}
}

func commandTail(id, text string, end int64) core.Event {
	return core.Event{Kind: "command_output", CommandOutput: &core.CommandOutput{ToolCallID: id, Tail: text, Bytes: end}}
}

func commandChunk(id string, offset int64, data string) core.Event {
	return core.Event{Kind: "command_output_chunk", OutputChunk: &core.CommandOutputChunk{
		ToolCallID: id, Offset: offset, Size: len(data), Data: base64.StdEncoding.EncodeToString([]byte(data)),
	}}
}

func TestChangesReconstructEveryPrefix(t *testing.T) {
	call := &provider.ToolCall{ID: "work", Name: "run_command"}
	toolStart := core.Event{Kind: "tool_started", ToolCall: call}
	a := core.Event{Kind: "approval_requested", Approval: &core.ApprovalRequest{ID: "allow", ToolCall: *call, SHA256: "digest"}}
	q := questionEvent()
	for name, events := range map[string][]core.Event{
		"reply": journal(state(core.Running), core.Event{Kind: "thinking_delta", Text: "one"},
			core.Event{Kind: "thinking_delta", Text: " two"}, core.Event{Kind: "text_delta", Text: "hi"},
			core.Event{Kind: "text_delta", Text: "!"}, assistant("Hello."), state(core.Completed)),
		"retry": journal(state(core.Running), core.Event{Kind: "model_request", ModelRequest: &core.ModelRequest{Attempt: 1}},
			core.Event{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{CallID: "work", Name: "read_file"}},
			core.Event{Kind: "model_request", ModelRequest: &core.ModelRequest{Attempt: 2}},
			assistant("No preview was executed."), state(core.Completed)),
		"command": journal(state(core.Running), toolStart, core.Event{Kind: "command_started"},
			a, core.Event{Kind: "approval_decided", ApprovalDecision: &core.ApprovalDecision{ApprovalID: "allow", SHA256: "digest", RequestedSequence: 4, Decision: "approve"}},
			commandTail("work", "one", 3), commandChunk("work", 0, "one two"), core.Event{Kind: "command_finished", Command: &core.CommandEvidence{
				Receipt: tools.CommandReceipt{ToolCallID: "work", Outcome: "exited", Output: []byte("done"), ExitCode: new(0)}}},
			core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: "work", Content: "late"}}, state(core.Completed)),
		"expire": journal(state(core.Running), toolStart, q, a, state(core.Interrupted)),
		"answer": journal(state(core.Running), q, core.Event{Kind: "question_answered",
			Answer: &core.QuestionAnswer{QuestionID: q.Question.ID, SHA256: q.Question.SHA256, RequestedSequence: 2, Text: "Other"}}, state(core.Completed)),
	} {
		for _, lang := range []Lang{English, Korean} {
			t.Run(name+"/"+string(lang), func(t *testing.T) {
				run := NewRun(lang, nil)
				changes := make([][]Change, len(events)+1)
				for i, e := range events {
					changes[i+1] = run.Apply(e)
				}
				var live screen
				for i, batch := range changes {
					for _, c := range batch {
						live.accept(t, c)
					}
					turn, approvals, questions := Convert(lang, events[:i], nil)
					if !reflect.DeepEqual(live, screen{turn, approvals, questions}) {
						t.Fatalf("prefix %d: changes yield %+v; replay yields %+v, %+v, %+v", i, live, turn, approvals, questions)
					}
				}
			})
		}
	}
}

func TestReplyIdentityAndAuthoritativeCompletion(t *testing.T) {
	run := NewRun(English, nil)
	events := journal(state(core.Running), core.Event{Kind: "text_delta", Text: "pre"},
		core.Event{Kind: "text_delta", Text: "view"}, assistant("final"), assistant("one step"))
	run.Apply(events[0])
	first := run.Apply(events[1])
	next := run.Apply(events[2])
	end := run.Apply(events[3])
	single := run.Apply(events[4])
	if len(first) != 1 || first[0].Kind != ItemStarted || first[0].Item.ID != "run1:2" || first[0].Item.Text != "pre" ||
		len(next) != 1 || next[0].Kind != ItemDelta || next[0].Delta.Item != "run1:2" || next[0].Delta.Text != "view" ||
		len(end) != 1 || end[0].Kind != ItemCompleted || end[0].Item.ID != "run1:2" || end[0].Item.Text != "final" ||
		len(single) != 2 || single[0].Kind != ItemStarted || single[1].Kind != ItemCompleted ||
		single[0].Item.ID != "run1:5" || single[1].Item.ID != "run1:5" || single[1].Item.Text != "one step" {
		t.Fatal("streamed or one-step reply lost its originating record or final text")
	}
}

func TestLoopThoughtSpansEachModelStep(t *testing.T) {
	request := core.Event{Kind: "model_request", ModelRequest: &core.ModelRequest{Attempt: 1}}
	call := provider.ToolCall{ID: "read", Name: "read_file"}
	events := journal(loopStart(), request,
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, ToolCalls: []provider.ToolCall{call}}},
		core.Event{Kind: "tool_started", ToolCall: &call},
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: call.ID}},
		request, core.Event{Kind: "thinking_delta", Text: "one"}, core.Event{Kind: "thinking_delta", Text: " two"},
		core.Event{Kind: "text_delta", Text: "reply"}, assistant("reply"))
	p := NewRun(Korean, nil)
	var live screen
	for _, event := range events {
		for _, change := range p.Apply(event) {
			live.accept(t, change)
		}
		items := live.turn.Items
		switch event.Sequence {
		case 2, 6:
			count, id := 1, protocol.ItemID("run1:2")
			if event.Sequence == 6 {
				count, id = 3, "run1:6"
			}
			if len(items) != count {
				t.Fatalf("request %d: items %+v", event.Sequence, items)
			}
			if item := items[count-1]; item.ID != id || item.Kind != protocol.ItemThinking || item.State != protocol.ItemRunning || item.Text != "" {
				t.Fatalf("request %d: items %+v", event.Sequence, items)
			}
		case 3:
			if len(items) != 1 || items[0].State != protocol.ItemCompleted {
				t.Fatalf("assistant tool proposal: %+v", items)
			}
		case 4:
			if len(items) != 2 || items[1].Kind != protocol.ItemTool || items[1].State != protocol.ItemRunning {
				t.Fatalf("tool start: %+v", items)
			}
		case 8:
			if len(items) != 3 || items[2].ID != "run1:6" || items[2].State != protocol.ItemRunning || items[2].Text != "one two" {
				t.Fatalf("thinking deltas: %+v", items)
			}
		case 9:
			if len(items) != 3 || items[2].State != protocol.ItemRunning {
				t.Fatalf("answer fragment changed the screen: %+v", items)
			}
		case 10:
			if len(items) != 4 || items[2].State != protocol.ItemCompleted || items[3].Kind != protocol.ItemMessage || items[3].State != protocol.ItemRunning {
				t.Fatalf("checked reply start: %+v", items)
			}
		}
	}
}

func TestNonLoopModelRequestDoesNotStartThought(t *testing.T) {
	p := NewRun(English, nil)
	events := journal(state(core.Running), core.Event{Kind: "model_request", ModelRequest: &core.ModelRequest{Attempt: 1}})
	p.Apply(events[0])
	if changes := p.Apply(events[1]); len(changes) != 0 {
		t.Fatalf("request produced changes: %+v", changes)
	}
}

func TestToolItemKindStreamAndReplay(t *testing.T) {
	start := func(call provider.ToolCall) core.Event { return core.Event{Kind: "tool_started", ToolCall: &call} }
	result := func(id, text string, failed bool) core.Event {
		return core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: text, IsError: failed}}
	}
	q := questionEvent()
	cmd := provider.ToolCall{ID: "cmd", Name: "run_command"}
	a := core.ApprovalRequest{ID: "allow", SHA256: "digest", ToolCall: cmd,
		Danger: &tools.Danger{Action: tools.Action{Class: "git_push"}}}
	events := journal(state(core.Running),
		start(provider.ToolCall{ID: "ask", Name: "ask_user"}), q,
		core.Event{Kind: "question_answered", Answer: &core.QuestionAnswer{
			QuestionID: q.Question.ID, RequestedSequence: 3, SHA256: q.Question.SHA256, Text: "Both"}},
		result("ask", "Both", false), start(cmd),
		core.Event{Kind: "approval_requested", Approval: &a},
		core.Event{Kind: "approval_decided", ApprovalDecision: &core.ApprovalDecision{
			ApprovalID: a.ID, RequestedSequence: 7, SHA256: a.SHA256, Decision: "deny"}},
		result(cmd.ID, "denied", true),
		core.Event{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{CallID: "reused", Name: "read_file"}},
		start(provider.ToolCall{ID: "reused", Name: "read_file"}),
		core.Event{Kind: "model_request", ModelRequest: &core.ModelRequest{Attempt: 2}},
		start(provider.ToolCall{ID: "reused", Name: "web_search", Hosted: true}), result("reused", "hosted result", false),
		start(provider.ToolCall{ID: "old", Name: "retired_tool"}), result("old", "old result", false),
		state(core.Interrupted))

	lookup := func(name string) protocol.ItemKind {
		if name == "read_file" {
			return protocol.ItemEvidence
		}
		return protocol.ItemTool
	}
	for _, lang := range []Lang{English, Korean} {
		run := NewRun(lang, lookup)
		var live screen
		for i, event := range events {
			for _, c := range run.Apply(event) {
				live.accept(t, c)
			}
			prefix := events[:i+1]
			turn, approvals, questions := Convert(lang, prefix, lookup)
			if !reflect.DeepEqual(live, screen{turn, approvals, questions}) {
				t.Fatalf("%s prefix %d: streamed changes differ from replay: %+v vs %+v", lang, i+1, live, turn)
			}
			plain, pa, pq := Convert(lang, prefix, nil)
			for j, item := range plain.Items {
				if item.ID == "run1:11" {
					if item.Kind != protocol.ItemTool {
						t.Fatalf("nil lookup yielded %q for the read", item.Kind)
					}
					plain.Items[j].Kind = protocol.ItemEvidence
				}
			}
			if !reflect.DeepEqual(live, screen{plain, pa, pq}) {
				t.Fatalf("%s prefix %d: metadata changed more or less than the read's kind", lang, i+1)
			}
		}
		items := live.turn.Items
		var kinds []protocol.ItemKind
		for _, item := range items {
			kinds = append(kinds, item.Kind)
		}
		if !slices.Equal(kinds, []protocol.ItemKind{protocol.ItemTool, protocol.ItemQuestion, protocol.ItemTool, protocol.ItemApproval,
			protocol.ItemNotice, protocol.ItemEvidence, protocol.ItemTool, protocol.ItemTool}) {
			t.Fatalf("unexpected cards: %v", kinds)
		}
		if len(live.questions) != 1 || len(live.approvals) != 1 || live.approvals[0].Effect != protocol.EffectOutbound ||
			live.approvals[0].Decision == nil || *live.approvals[0].Decision != protocol.DecisionDeny || items[2].State != protocol.ItemFailed {
			t.Fatalf("unexpected gate outcome: %+v", live)
		}
		if items[5].State != protocol.ItemResultUnknown || items[5].Detail.Output != "" ||
			items[6].State != protocol.ItemCompleted || items[6].Detail.Output != "hosted result" || items[7].Detail.Output != "old result" {
			t.Fatalf("unexpected call outcomes: %+v", items[5:])
		}
	}
}

func TestOutputOverlapGapAndReceipt(t *testing.T) {
	call := &provider.ToolCall{ID: "exec", Name: "run_command"}
	events := journal(state(core.Running), core.Event{Kind: "tool_started", ToolCall: call},
		commandTail("exec", "ab", 2), commandTail("exec", "abc", 3), commandTail("exec", "abc", 3),
		commandTail("exec", "gap", 10), commandChunk("exec", 2, "c\xed"), commandChunk("exec", 4, "\x95\x9c"),
		commandTail("other", "xyz", 3), core.Event{Kind: "command_finished", Command: &core.CommandEvidence{
			Receipt: tools.CommandReceipt{ToolCallID: call.ID, Outcome: "exited", ExitCode: new(0), Output: []byte("receipt")}}},
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: call.ID, Content: "duplicate"}})
	p := NewRun(English, nil)
	var output []string
	var done []protocol.Item
	for _, e := range events {
		for _, c := range p.Apply(e) {
			switch c.Kind {
			case ItemDelta:
				if c.Delta.Item != "run1:2" {
					t.Fatal(c.Delta)
				}
				output = append(output, c.Delta.Output)
			case ItemCompleted:
				done = append(done, *c.Item)
			}
		}
	}
	if !slices.Equal(output, []string{"ab", "c", "한"}) || len(done) != 1 ||
		done[0].State != protocol.ItemCompleted || done[0].Detail.Output != "receipt" {
		t.Fatalf("deltas %q, completions %+v", output, done)
	}
}

func TestResearchNoticesUseRecordedHostsAndLocalizedWaiver(t *testing.T) {
	events := []core.Event{{Kind: "research_waiver", Sequence: 2, ResearchWaiver: "near_limit"}, {Kind: "research_notice", Sequence: 3, ResearchSummary: &core.ResearchSummary{Count: 2, Hosts: []string{"docs.example"}}}}
	for _, lang := range []Lang{English, Korean} {
		turn, _, _ := Convert(lang, events, nil)
		if len(turn.Items) != 2 || turn.Items[0].Kind != protocol.ItemNotice || turn.Items[1].Kind != protocol.ItemNotice || turn.Items[1].State != protocol.ItemCompleted {
			t.Fatalf("notices=%+v", turn.Items)
		}
		want := "Checked 2 sources: docs.example"
		if lang == Korean {
			want = "자료 2개를 확인했어요: docs.example"
		}
		if turn.Items[0].Text == "" || turn.Items[1].Text != want {
			t.Fatal(turn.Items)
		}
	}
}
