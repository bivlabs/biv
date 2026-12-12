package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestReadOnlyResearchRecordsFailuresAndBoundsAttempts(t *testing.T) {
	for _, selected := range []bool{false, true} {
		t.Run(fmt.Sprintf("selected=%t", selected), func(t *testing.T) {
			engine := budgetEngine(t, backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
				advertised := false
				for _, definition := range input.Tools {
					if definition.Name == "read_source" {
						advertised = true
					}
				}
				if advertised != selected {
					t.Errorf("research capability changed: advertised=%t selected=%t", advertised, selected)
				}
				if len(input.Messages) == 1 {
					calls := []provider.ToolCall{}
					for index := range core.MaxSourceReads + 1 {
						calls = append(calls, provider.ToolCall{ID: fmt.Sprintf("source-%d", index), Name: "read_source",
							Arguments: json.RawMessage(`{"url":"https://127.0.0.1/private"}`)})
					}
					return provider.Turn{ToolCalls: calls}, nil
				}
				return provider.Turn{Text: "The requested sources were unavailable."}, nil
			}})
			input := request(t)
			input.Mode, input.Research = "plan", selected
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if final.State != core.Completed || final.Request.AllowWrite || final.Request.AllowExec {
				t.Fatalf("read-only research changed execution permissions: %+v", final)
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			reads, errors, limited := 0, 0, false
			for _, event := range events {
				if event.Kind == "source_read" {
					reads++
					if event.SourceRead == nil || event.SourceRead.Error == "" || event.SourceRead.Result.Complete ||
						event.SourceRead.Result.RequestedURL != "https://127.0.0.1/private" {
						t.Fatalf("blocked source appeared successful: %+v", event)
					}
				}
				if event.Message != nil && event.Message.Role == provider.ToolRole {
					if event.Message.IsError {
						errors++
					}
					limited = limited || strings.Contains(event.Message.Content, "source read limit reached")
				}
			}
			want := 0
			if selected {
				want = core.MaxSourceReads
			}
			if reads != want || errors != core.MaxSourceReads+1 || limited != selected {
				t.Fatalf("source permission/budget failed: reads=%d errors=%d limited=%t", reads, errors, limited)
			}
		})
	}
}

func TestInvestigationCommandsUseTheExistingExecutorWithoutChangingLegacyRecce(t *testing.T) {
	for _, investigation := range []bool{false, true} {
		t.Run(fmt.Sprintf("investigation=%t", investigation), func(t *testing.T) {
			result := make(chan provider.Message, 1)
			engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if len(in.Messages) == 1 {
					command := false
					for _, definition := range in.Tools {
						command = command || definition.Name == "run_command"
						if definition.Name == "write_file" || definition.Name == "edit_file" || definition.Name == "memory_write" {
							return provider.Turn{}, fmt.Errorf("investigation received a write tool")
						}
					}
					if command != investigation {
						return provider.Turn{}, fmt.Errorf("command availability does not match the investigation grant")
					}
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "inspect", Name: "run_command",
						Arguments: json.RawMessage(`{"argv":["/usr/bin/printf","investigation-command-result"]}`)}}}, nil
				}
				for _, message := range in.Messages {
					if message.ToolCallID == "inspect" && message.Role == provider.ToolRole {
						result <- message
					}
				}
				return provider.Turn{Text: "Investigation finished."}, nil
			}})
			input := request(t)
			input.Mode, input.AllowExec = "plan", investigation
			data, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			if investigation {
				data = append(data[:len(data)-1], []byte(`,"investigation":true}`)...)
			}
			if err := json.Unmarshal(data, &input); err != nil {
				t.Fatal(err)
			}
			input, err = core.ParseRequest(input)
			if err != nil {
				t.Fatal(err)
			}
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("investigation did not finish: %+v", final)
			}
			message := <-result
			if investigation {
				if message.IsError || !strings.Contains(message.Content, "investigation-command-result") {
					t.Fatalf("the real command result did not reach the model: %+v", message)
				}
			} else if !message.IsError || strings.Contains(message.Content, "investigation-command-result") {
				t.Fatalf("an old read-only request executed the command: %+v", message)
			}
		})
	}
}

func TestInvestigationRequiresAnExplicitExecGrantOutsideGoalAndReviewRuns(t *testing.T) {
	base := request(t)
	base.Mode, base.AllowExec, base.Investigation = "plan", true, true
	for _, mutation := range []string{"no-exec", "no-marker", "write", "memory-write", "build", "goal", "review"} {
		t.Run(mutation, func(t *testing.T) {
			input := base
			switch mutation {
			case "no-exec":
				input.AllowExec = false
			case "no-marker":
				input.Investigation = false
			case "write":
				input.AllowWrite = true
			case "memory-write":
				input.MemoryScope, input.AllowMemoryWrite = "workspace", true
			case "build":
				input.Mode = "work"
			case "goal":
				input.Goal = &core.GoalReference{ID: "goal-fixture", OperationID: "operation-fixture"}
			case "review":
				input.ReviewReference = &core.ReviewReference{RunID: "review-fixture", Sequence: 1, TargetSHA256: strings.Repeat("a", 64)}
			}
			if _, err := core.ParseRequest(input); !errors.Is(err, core.ErrInvalid) {
				t.Fatalf("%s widened investigation permissions: %v", mutation, err)
			}
		})
	}
}
