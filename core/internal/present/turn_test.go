package present

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

func journal(events ...core.Event) []core.Event {
	start := time.Unix(1000, 0).UTC()
	for i := range events {
		e := &events[i]
		e.RunID, e.Sequence, e.Time = "run1", uint64(i+1), start.Add(time.Duration(i)*time.Second)
		if e.Run != nil {
			r := *e.Run
			r.ID, r.SessionID, r.CreatedAt, r.UpdatedAt, r.Sequence = e.RunID, "thread1", start, e.Time, e.Sequence
			e.Run = &r
		}
	}
	return events
}

func checked(t *testing.T, lang Lang, events []core.Event) (protocol.Turn, []protocol.Approval) {
	t.Helper()
	turn, approvals, questions := Convert(lang, events, nil)
	check := func(d protocol.Display) {
		t.Helper()
		checkFixtureDisplay(t, d)
	}
	check(turn.Display)
	seen := map[protocol.ItemID]bool{}
	for _, item := range turn.Items {
		check(item.Display)
		if item.ID == "" || seen[item.ID] || item.Turn != turn.ID {
			t.Fatalf("item identity: %+v", item)
		}
		seen[item.ID] = true
	}
	for _, a := range approvals {
		check(a.Display)
		if !seen[a.Item] || a.Turn != turn.ID {
			t.Fatalf("unlinked approval: %+v", a)
		}
	}
	for _, q := range questions {
		check(q.Display)
		if q.Turn != turn.ID {
			t.Fatalf("unlinked question: %+v", q)
		}
	}
	return turn, approvals
}

func state(s core.State) core.Event { return core.Event{Kind: "state", Run: &core.Run{State: s}} }

func TestJournalConversation(t *testing.T) {
	call := provider.ToolCall{ID: "read", Name: "read_file", Arguments: []byte(`{"path":"TASK.json"}`)}
	events := journal(state(core.Running),
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.User, Content: "What does TASK.json say?"}},
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, ToolCalls: []provider.ToolCall{call}}},
		core.Event{Kind: "tool_started", ToolCall: &call},
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: call.ID, Content: `{"answer":"PASS"}`}},
		core.Event{Kind: "usage"},
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "It says PASS."}},
		state(core.Completed))
	for _, tc := range []struct {
		lang                            Lang
		user, doing, done, reply, title string
	}{
		{English, "Your message", "I'm reading the file.", "I read the file.", "Biv's reply", "Read a file"},
		{Korean, "내가 보낸 말", "파일을 읽고 있어요.", "파일을 읽었어요.", "Biv의 답", "파일 읽기"},
	} {
		open, _ := checked(t, tc.lang, events[:4])
		if open.State != protocol.TurnRunning || len(open.Items) != 2 || open.Items[1].State != protocol.ItemRunning ||
			open.Items[1].Display.Doing != tc.doing || open.Items[1].Display.Done != "" || open.EndedAt != nil {
			t.Fatalf("while reading: %+v", open)
		}
		turn, approvals := checked(t, tc.lang, events)
		if turn.ID != "run1" || turn.Thread != "thread1" || turn.State != protocol.TurnCompleted ||
			!turn.StartedAt.Equal(events[0].Time) || turn.EndedAt == nil || !turn.EndedAt.Equal(events[7].Time) ||
			len(turn.Items) != 3 || len(approvals) != 0 {
			t.Fatalf("completed turn: %+v", turn)
		}
		user, tool, reply := turn.Items[0], turn.Items[1], turn.Items[2]
		if user.Kind != protocol.ItemMessage || user.Role != protocol.RoleUser || user.Text != events[1].Message.Content || user.Display.Title != tc.user ||
			reply.Kind != protocol.ItemMessage || reply.Role != protocol.RoleBiv || reply.Text != events[6].Message.Content || reply.Display.Title != tc.reply ||
			user.State != protocol.ItemCompleted || reply.State != protocol.ItemCompleted {
			t.Fatalf("messages: %+v, %+v", user, reply)
		}
		want := &protocol.ItemDetail{Tool: "read_file", Paths: []string{"TASK.json"}, Output: `{"answer":"PASS"}`}
		if tool.Kind != protocol.ItemTool || tool.ID != open.Items[1].ID || tool.State != protocol.ItemCompleted ||
			tool.Display.Title != tc.title || tool.Display.Done != tc.done || !reflect.DeepEqual(tool.Detail, want) {
			t.Fatalf("file item: %+v, detail: %+v", tool, tool.Detail)
		}
	}
}

func TestCommandResults(t *testing.T) {
	call := provider.ToolCall{ID: "check", Name: "run_command", Arguments: []byte(`{"argv":["check","two words"]}`)}
	result := provider.Message{Role: provider.ToolRole, ToolCallID: call.ID, Content: `{"exit_code":0,"output":"ok\n","truncated":false}`}
	events := journal(state(core.Running), core.Event{Kind: "tool_started", ToolCall: &call},
		core.Event{Kind: "message", Message: &result})
	turn, _ := checked(t, English, events)
	item := turn.Items[0]
	if item.State != protocol.ItemCompleted || item.Detail.Command != `check "two words"` || item.Detail.Output != "ok\n" ||
		item.Detail.ExitCode == nil || *item.Detail.ExitCode != 0 {
		t.Fatalf("without receipt: %+v %+v", item, item.Detail)
	}
	receipt := tools.CommandReceipt{ToolCallID: call.ID, Argv: []string{"check", "two words"}, CWD: "/work",
		Outcome: "exited", ExitCode: new(2), Output: []byte("FAIL: check\n")}
	read := provider.ToolCall{ID: "read", Name: "read_file", Arguments: []byte(`{"path":"note"}`)}
	events = journal(events[0], events[1], core.Event{Kind: "tool_started", ToolCall: &read},
		core.Event{Kind: "command_finished", Command: &core.CommandEvidence{Receipt: receipt}},
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: call.ID, IsError: true, Content: `{"tool_error":"command exited with status 2"}`}})
	for _, prefix := range []int{4, 5} {
		turn, _ := checked(t, Korean, events[:prefix])
		item := turn.Items[0]
		if len(turn.Items) != 2 || turn.Items[1].State != protocol.ItemRunning || item.State != protocol.ItemFailed ||
			item.Display.Done == "" || item.Display.Next == "" || item.Detail.Command != `check "two words"` ||
			!reflect.DeepEqual(item.Detail.Paths, []string{"/work"}) || item.Detail.Output != "FAIL: check\n" || item.Detail.ExitCode == nil || *item.Detail.ExitCode != 2 {
			t.Fatalf("with receipt: %+v %+v", turn.Items, item.Detail)
		}
		*item.Detail.ExitCode = 5
		if *receipt.ExitCode != 2 {
			t.Fatal("returned item aliases the run journal")
		}
	}
}

func TestStoppedAndFailed(t *testing.T) {
	call := provider.ToolCall{ID: "uncertain", Name: "write_file"}
	for _, s := range []core.State{core.Cancelled, core.Interrupted} {
		turn, _ := checked(t, Korean, journal(state(core.Running), core.Event{Kind: "tool_started", ToolCall: &call}, state(s)))
		if turn.State != protocol.TurnStopped || turn.EndedAt == nil || len(turn.Items) != 1 ||
			turn.Items[0].State != protocol.ItemResultUnknown || turn.Items[0].Display != ko[unfinished] {
			t.Fatalf("%s: %+v", s, turn)
		}
	}
	for _, tc := range []struct {
		lang Lang
		safe bool
		next string
	}{
		{English, true, "You can ask me to try again."},
		{Korean, true, "다시 해 달라고 말씀해 주세요."},
		{English, false, "Check what changed, then ask me to continue from there."},
	} {
		end := core.Event{Kind: "state", Run: &core.Run{State: core.Failed, Failure: &core.RunFailure{Category: "deadline", RetrySafe: tc.safe}, Error: "FAIL"}}
		turn, _ := checked(t, tc.lang, journal(state(core.Running), end))
		if turn.State != protocol.TurnFailed || len(turn.Items) != 1 || turn.Items[0].Kind != protocol.ItemError ||
			turn.Items[0].State != protocol.ItemFailed || turn.Display.Next != tc.next || turn.Items[0].Display != turn.Display {
			t.Fatalf("failed: %+v", turn)
		}
	}
	for lang, next := range map[Lang]string{English: "Update Claude Code to its latest version, then ask me again.", Korean: "Claude Code를 최신 버전으로 업데이트한 뒤 다시 요청해 주세요."} {
		end := core.Event{Kind: "state", Run: &core.Run{State: core.Failed, Failure: &core.RunFailure{Category: "invalid_input", RetrySafe: true,
			Reason: provider.ClaudeCodeTooOld, FailureReason: "model_entitlement"}, Error: "FAIL"}}
		turn, _ := checked(t, lang, journal(state(core.Running), end))
		if turn.State != protocol.TurnFailed || turn.Display.Next != next || !strings.Contains(turn.Display.Done, "Claude Code") || turn.Items[0].Display != turn.Display {
			t.Fatalf("an older Claude Code: %+v", turn)
		}
	}
}

func TestHandled(t *testing.T) {
	for _, k := range strings.Fields("state message model_request text_delta thinking_delta tool_call_preview tool_started command_output command_output_chunk command_finished approval_requested approval_decided question_requested question_answered") {
		if !Handled(k) {
			t.Errorf("not handled: %s", k)
		}
	}
	for _, k := range strings.Fields("command_started usage future_event") {
		if Handled(k) {
			t.Errorf("unexpectedly handled: %s", k)
		}
		turn, _ := checked(t, Korean, journal(state(core.Running), core.Event{Kind: k, Run: &core.Run{State: core.Failed}}))
		if turn.State != protocol.TurnRunning || len(turn.Items) != 0 {
			t.Errorf("kind %s changed turn: %+v", k, turn)
		}
	}
}

func TestAttemptPreviewsNeverBecomeExecutedTools(t *testing.T) {
	call := &provider.ToolCall{ID: "shared", Name: "read_file", Arguments: []byte(`{"path":"actual"}`)}
	preview := func(path string) core.Event {
		return core.Event{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{
			CallID: call.ID, Name: call.Name, Arguments: []byte(`{"path":"` + path + `"}`),
		}}
	}
	events := journal(state(core.Running), core.Event{Kind: "thinking_delta", Text: "one"},
		core.Event{Kind: "thinking_delta", Text: " two"}, preview("draft"), preview("latest draft"),
		core.Event{Kind: "model_request", ModelRequest: &core.ModelRequest{Attempt: 2}},
		preview("new draft"), core.Event{Kind: "tool_started", ToolCall: call}, state(core.Interrupted))
	for _, lang := range []Lang{Korean, English} {
		turn, _ := checked(t, lang, events)
		if len(turn.Items) != 4 {
			t.Fatalf("attempts conflated: %+v", turn.Items)
		}
		thought, draft, next, tool := turn.Items[0], turn.Items[1], turn.Items[2], turn.Items[3]
		if thought.Kind != protocol.ItemThinking || thought.ID != "run1:2" || thought.Text != "one two" || thought.State != protocol.ItemCompleted ||
			draft.Kind != protocol.ItemNotice || draft.State != protocol.ItemCompleted || draft.Detail.Paths[0] != "latest draft" ||
			next.Kind != protocol.ItemNotice || next.State != protocol.ItemCompleted || next.ID == draft.ID || next.Detail.Paths[0] != "new draft" ||
			tool.Kind != protocol.ItemTool || tool.State != protocol.ItemResultUnknown || tool.Detail.Paths[0] != "actual" {
			t.Fatalf("thinking, proposed and executed steps: %+v", turn.Items)
		}
	}
}

func TestLateReceiptCannotFinishReusedCallID(t *testing.T) {
	start := core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "same", Name: "run_command"}}
	result := core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: "same", Content: "first"}}
	late := core.Event{Kind: "command_finished", Command: &core.CommandEvidence{StartedSequence: 3,
		Receipt: tools.CommandReceipt{ToolCallID: "same", Outcome: "exited", ExitCode: new(0), Output: []byte("stale")}}}
	turn, _ := checked(t, English, journal(state(core.Running), start, core.Event{Kind: "command_started"}, result,
		core.Event{Kind: "model_request", ModelRequest: &core.ModelRequest{Turn: 2, Attempt: 1}}, start, late, state(core.Interrupted)))
	if len(turn.Items) != 2 || turn.Items[0].Detail.Output != "first" ||
		turn.Items[1].Detail.Output != "" || turn.Items[1].State != protocol.ItemResultUnknown {
		t.Fatalf("old receipt claimed the new command: %+v", turn.Items)
	}
}
