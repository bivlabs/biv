package present

import (
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func TestItemStartsReportEndsAndReleases(t *testing.T) {
	call := func(id, name string) provider.ToolCall {
		return provider.ToolCall{ID: id, Name: name, Arguments: []byte(`{}`)}
	}
	result := func(id string) core.Event {
		return core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: "ok"}}
	}
	a, b, q, c := call("a", "read_file"), call("b", "run_command"), call("q", "ask_user"), call("c", "read_file")
	sum := strings.Repeat("ab", 32)
	ask := core.ApprovalRequest{ID: "ask", SHA256: sum, Workspace: "/work", ToolCall: b}
	question := core.QuestionRequest{ID: "pick", ToolCallID: q.ID, SHA256: sum,
		Spec: decisions.QuestionSpec{Title: "Pick", Prompt: "Which one?"}}
	events := journal(state(core.Running),
		core.Event{Kind: "tool_started", ToolCall: &a}, result(a.ID),
		core.Event{Kind: "tool_started", ToolCall: &b},
		core.Event{Kind: "approval_requested", Approval: &ask},
		core.Event{Kind: "approval_decided", ApprovalDecision: &core.ApprovalDecision{ApprovalID: ask.ID, RequestedSequence: 5, SHA256: sum, Decision: "approve"}},
		result(b.ID),
		core.Event{Kind: "tool_started", ToolCall: &q},
		core.Event{Kind: "question_requested", Question: &question},
		core.Event{Kind: "question_answered", Answer: &core.QuestionAnswer{QuestionID: question.ID, RequestedSequence: 9, SHA256: sum, Text: "this"}},
		result(q.ID),
		core.Event{Kind: "tool_started", ToolCall: &c})
	starts := ResumeItems("run1", ItemCursor{}, nil)
	var got []string
	mark := func(word string) func(protocol.ItemID) {
		return func(id protocol.ItemID) { got = append(got, word+" "+string(id)) }
	}
	for _, e := range events {
		starts.ApplyEnds(e, func(id protocol.ItemID, _ protocol.ItemKind) { mark("start")(id) }, mark("resume"), mark("end"))
	}
	want := []string{
		"start run1:2", "end run1:2",
		"start run1:4", "start run1:5", "resume run1:5", "resume run1:4", "end run1:5", "end run1:4",
		"start run1:8", "start run1:9", "resume run1:9", "resume run1:8", "end run1:9", "end run1:8",
		"start run1:12",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("marks:\n got %q\nwant %q", got, want)
	}
}
