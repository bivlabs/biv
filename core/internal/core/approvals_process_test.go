package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestProcessStartInputAndCancelEachNeedTheirOwnApproval(t *testing.T) {
	input := request(t)
	input.AllowExec, input.ApprovalPolicy, input.MaxTurns = true, "ask", 5
	var calls atomic.Int32
	var processID string
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		switch calls.Add(1) {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "start", Name: "process_start",
				Arguments: []byte(`{"request_id":"cat","argv":["/bin/cat"],"timeout_seconds":30}`)}}}, nil
		case 2:
			for _, message := range in.Messages {
				if message.ToolCallID == "start" {
					var process processes.Record
					if err := json.Unmarshal([]byte(message.Content), &process); err != nil || message.IsError {
						return provider.Turn{}, errors.New("process start did not return a receipt")
					}
					processID = process.ID
				}
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "input", Name: "process_input",
				Arguments: []byte(fmt.Sprintf(`{"id":%q,"request_id":"line","text":"approved line\n","eof":false}`, processID))}}}, nil
		case 3:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "cancel", Name: "process_cancel",
				Arguments: []byte(fmt.Sprintf(`{"id":%q}`, processID))}}}, nil
		case 4:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "wait", Name: "process_wait",
				Arguments: []byte(fmt.Sprintf(`{"id":%q,"after":0}`, processID))}}}, nil
		default:
			return provider.Turn{Text: "done"}, nil
		}
	}}
	engine := budgetEngine(t, adapter)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"process_start", "process_input", "process_cancel"} {
		request := runEvent(t, engine, run.ID, func(e core.Event) bool {
			return e.Approval != nil && e.Approval.ToolCall.Name == name
		})
		list := engine.Processes.List()
		if name == "process_start" {
			if len(list) != 0 {
				t.Fatal("process started before approval")
			}
		} else {
			if len(list) != 1 || list[0].State != processes.Running {
				t.Fatalf("process not running while action awaits approval: %+v", list)
			}
			view, _, err := engine.Processes.Snapshot(list[0].ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			queued := 0
			for _, e := range view.Events {
				if e.Kind == "input_queued" {
					queued++
				}
			}
			want := 0
			if name == "process_cancel" {
				want = 1
			}
			if queued != want {
				t.Fatalf("stdin was queued without its own decision: got %d want %d", queued, want)
			}
		}
		decision := approvalInput(request, "approve")
		decision.RequestID = name
		if _, err := engine.DecideApproval(t.Context(), run.ID, decision); err != nil {
			t.Fatal(err)
		}
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("process control run: %+v", final)
	}
	list := engine.Processes.List()
	if len(list) != 1 || list[0].State != processes.Cancelled {
		t.Fatalf("explicit cancellation was not observed: %+v", list)
	}
	approvals, err := engine.Approvals(run.ID)
	if err != nil || len(approvals) != 3 {
		t.Fatalf("read-only wait should not ask for an approval: %+v %v", approvals, err)
	}
}
