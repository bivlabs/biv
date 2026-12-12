package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestTaskAssignmentHasSeparateContextAndCannotReplacePolicyOrRoute(t *testing.T) {
	const taskBrief = "untrusted-task-brief-sentinel"
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		prompt := in.Messages[0].Content
		if prompt == "parent-only-conversation" {
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		head, data, found := strings.Cut(prompt, core.TaskAssignmentHeader)
		var assignment core.TaskAssignment
		if !found || head != "Inspect the boundary defect" || json.Unmarshal([]byte(data), &assignment) != nil ||
			assignment.Role != "debugging" || assignment.Context != "Original intent: repair the boundary in source.go only." ||
			assignment.Instructions != taskBrief || strings.Contains(in.System, taskBrief) ||
			!strings.Contains(in.System, "native-application-policy") || len(in.Messages) != 1 ||
			strings.Contains(prompt, "parent-only-conversation") {
			return provider.Turn{}, fmt.Errorf("assignment lost its own context or promoted agent text to policy")
		}
		return provider.Turn{Text: "Source-bound diagnosis completed."}, nil
	}}
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.Prompt, input.Instructions = "parent-only-conversation", "native-application-policy"
	input.MaxTasks, input.TaskTurns, input.MemoryScope, input.MemoryQuery = 2, 2, "workspace", "parent task"
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	task := core.TaskRequest{RequestID: "assigned", Prompt: "Inspect the boundary defect", Role: "debugging",
		Context: "Original intent: repair the boundary in source.go only.", Instructions: taskBrief,
		MaxTurns: 1, MaxTokens: 64, Timeout: input.Timeout}
	child, err := engine.Delegate(t.Context(), parent.ID, task)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, child.ID); final.State != core.Completed {
		t.Fatal(final)
	}
	if child.TaskRequest == nil || !reflect.DeepEqual(*child.TaskRequest, task) || child.Request.MemoryQuery != task.Prompt ||
		child.Request.Provider != input.Provider || child.Request.Model != input.Model || child.Request.Auth != input.Auth ||
		child.Request.Workspace != input.Workspace || child.Request.AllowWrite || child.Request.AllowExec ||
		child.Request.AllowMemoryWrite || child.Request.Instructions != input.Instructions {
		t.Fatalf("assignment changed authority or lost its recorded source: %+v", child)
	}
	replayed, err := engine.Delegate(t.Context(), parent.ID, task)
	if err != nil || replayed.ID != child.ID {
		t.Fatalf("assignment retry duplicated the child: %+v %v", replayed, err)
	}
	for _, mutation := range []string{"role", "context", "instructions"} {
		changed := task
		switch mutation {
		case "role":
			changed.Role = "review"
		case "context":
			changed.Context += " Changed scope."
		case "instructions":
			changed.Instructions += " Changed work."
		}
		if _, err := engine.Delegate(t.Context(), parent.ID, changed); !errors.Is(err, core.ErrConflict) {
			t.Fatalf("changed %s reused assignment identity: %v", mutation, err)
		}
	}
	for _, mutation := range []string{"missing", "oversized", "write", "turns"} {
		changed := task
		changed.RequestID = mutation
		switch mutation {
		case "missing":
			changed.Context = ""
		case "oversized":
			changed.Instructions = strings.Repeat("x", (8<<10)+1)
		case "write":
			changed.AllowWrite = true
		case "turns":
			changed.MaxTurns = input.MaxTurns + 1
		}
		if _, err := engine.Delegate(t.Context(), parent.ID, changed); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("invalid assignment widened the task: %s %v", mutation, err)
		}
	}
	list, err := engine.Tasks(parent.ID)
	if err != nil || list.ReservedTasks != 1 || list.ReservedTurns != 1 {
		t.Fatalf("rejected assignments consumed or reset reservations: %+v %v", list, err)
	}
}

func TestInvestigationDelegationRequiresEachChildsExplicitSelection(t *testing.T) {
	results := make(chan provider.Message, 1)
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "investigation-parent" {
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		if len(in.Messages) == 1 {
			commands := false
			for _, definition := range in.Tools {
				commands = commands || definition.Name == "run_command"
			}
			if in.Messages[0].Content == "ordinary-child" {
				if commands {
					return provider.Turn{}, fmt.Errorf("child inherited investigation execution")
				}
				return provider.Turn{Text: "Read-only child finished."}, nil
			}
			if !commands {
				return provider.Turn{}, fmt.Errorf("explicit investigation child has no command tool")
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "child-inspect", Name: "run_command",
				Arguments: json.RawMessage(`{"argv":["/usr/bin/printf","child-investigation-result"]}`)}}}, nil
		}
		for _, message := range in.Messages {
			if message.ToolCallID == "child-inspect" && message.Role == provider.ToolRole {
				results <- message
			}
		}
		return provider.Turn{Text: "Command child finished."}, nil
	}})
	input := request(t)
	input.Mode, input.Prompt, input.AllowExec, input.Investigation = "plan", "investigation-parent", true, true
	input.MaxTasks, input.TaskTurns = 2, 4
	input, err := core.ParseRequest(input)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	for _, investigation := range []bool{false, true} {
		task := core.TaskRequest{RequestID: fmt.Sprintf("child-%t", investigation), Prompt: "ordinary-child", Mode: "plan",
			Investigation: investigation, AllowExec: investigation, MaxTurns: 2, MaxTokens: 64, Timeout: input.Timeout}
		if investigation {
			task.Prompt = "investigation-child"
		}
		child, err := engine.Delegate(t.Context(), parent.ID, task)
		if err != nil {
			t.Fatal(err)
		}
		if final := completed(t, engine, child.ID); final.State != core.Completed || final.Request.Investigation != investigation {
			t.Fatalf("child lost its explicit investigation selection: %+v", final)
		}
	}
	if result := <-results; result.IsError || !strings.Contains(result.Content, "child-investigation-result") {
		t.Fatalf("child command result was not delivered: %+v", result)
	}
	restricted := input
	restricted.RequestID, restricted.AllowExec, restricted.Investigation = "restricted-parent", false, false
	restricted, err = core.ParseRequest(restricted)
	if err != nil {
		t.Fatal(err)
	}
	parent, err = engine.Submit(t.Context(), restricted)
	if err != nil {
		t.Fatal(err)
	}
	task := core.TaskRequest{RequestID: "forbidden-child", Prompt: "investigation-child", Mode: "plan",
		Investigation: true, AllowExec: true, MaxTurns: 2, MaxTokens: 64, Timeout: input.Timeout}
	if _, err := engine.Delegate(t.Context(), parent.ID, task); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("investigation bypassed the parent's exec grant: %v", err)
	}
}
