package rpc

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/testfixture/computerflow"
)

func TestRecordedComputerLoop(t *testing.T) {
	recordLoop(t, "loop-computer", "turn-computer", func(t *testing.T, _ present.Lang, run core.Run) []core.Event {
		events := []core.Event{{Kind: "state", Run: &run}}
		for _, path := range []string{"testdata/computer-browser.jsonl", "testdata/computer-helper.jsonl"} {
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			scan := bufio.NewScanner(f)
			for scan.Scan() {
				var s computerflow.Step
				if err := json.Unmarshal(scan.Bytes(), &s); err != nil {
					t.Fatal(err)
				}
				seq := uint64(len(events) + 1)
				switch {
				case s.Question != nil:
					call := s.Notice.Event
					hash, err := decisions.QuestionDigest(run.ID, call, *s.Question, nil)
					if err != nil {
						t.Fatal(err)
					}
					q := core.QuestionRequest{ID: "question-" + call, ToolCallID: call, Spec: *s.Question, SHA256: hash}
					a := core.QuestionAnswer{RequestID: "answer-" + call, QuestionID: q.ID, RequestedSequence: seq, SHA256: hash, Choices: []string{s.Choice}}
					events = append(events, core.Event{Kind: "question_requested", Question: &q, Computer: s.Notice}, core.Event{Kind: "question_answered", Answer: &a})
				case s.Danger != nil:
					hash, err := decisions.ApprovalDigest(run.Request.Workspace, *s.Call)
					if err != nil {
						t.Fatal(err)
					}
					q := core.ApprovalRequest{ID: "confirm-" + s.Call.ID, Workspace: run.Request.Workspace, ToolCall: *s.Call, Danger: s.Danger, SHA256: hash}
					a := core.ApprovalDecision{RequestID: "allow-" + s.Call.ID, ApprovalID: q.ID, RequestedSequence: seq, SHA256: hash, Decision: "approve"}
					events = append(events, core.Event{Kind: "approval_requested", Approval: &q, Computer: s.Notice}, core.Event{Kind: "approval_decided", ApprovalDecision: &a})
				case s.Notice != nil:
					events = append(events, core.Event{Kind: "computer_notice", Computer: s.Notice})
				case s.Call != nil:
					events = append(events, core.Event{Kind: "tool_started", ToolCall: s.Call})
				case s.Result != nil:
					events = append(events, core.Event{Kind: "message", Message: s.Result})
				default:
					t.Fatalf("empty step in %s", path)
				}
			}
			if err := scan.Err(); err != nil {
				t.Fatal(err)
			}
		}
		end := run
		end.State = core.Completed
		return append(events, core.Event{Kind: "state", Run: &end})
	})
}
