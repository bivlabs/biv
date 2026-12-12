package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestChildTimeoutDefaultsStayWithinParentAndPreserveRawReplay(t *testing.T) {
	for _, tc := range []struct {
		name                string
		parent, child, want int
		rejected            bool
	}{
		{"short parent", 300, 0, 300, false},
		{"explicit over parent", 300, 301, 0, true},
		{"long parent", 2 * core.RunTimeoutDefault, 0, core.RunTimeoutDefault, false},
		{"default parent", 0, 0, core.RunTimeoutDefault, false},
		{"explicit shorter", 300, 60, 60, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
				if in.Messages[0].Content == "child" {
					return provider.Turn{Text: "done"}, nil
				}
				<-ctx.Done()
				return provider.Turn{}, ctx.Err()
			}}
			config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
			engine, err := newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			input := request(t)
			input.Timeout, input.MaxTasks, input.TaskTurns = tc.parent, 2, 2
			parent, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			task := core.TaskRequest{RequestID: "child", Prompt: "child", MaxTurns: 1, Timeout: tc.child}
			child, err := engine.Delegate(t.Context(), parent.ID, task)
			if tc.rejected {
				if !errors.Is(err, core.ErrInvalid) || len(engine.List()) != 1 {
					t.Fatalf("explicit timeout exceeded the parent: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if child.Request.Timeout != tc.want || child.Request.TimeoutSeconds() != tc.want ||
				child.Request.MaxTokens != input.MaxTokens || child.TaskRequest == nil ||
				!reflect.DeepEqual(*child.TaskRequest, task) || child.DeadlineAt == nil ||
				parent.DeadlineAt == nil || child.DeadlineAt.After(*parent.DeadlineAt) {
				t.Fatalf("effective limits or raw task changed: %+v", child)
			}
			if final := completed(t, engine, child.ID); final.State != core.Completed {
				t.Fatal(final)
			}
			repeated, err := engine.Delegate(t.Context(), parent.ID, task)
			if err != nil || repeated.ID != child.ID || len(engine.List()) != 2 {
				t.Fatalf("raw retry duplicated or rejected the child: %+v %v", repeated, err)
			}
			if tc.child == 0 {
				changed := task
				changed.Timeout = tc.want
				if _, err := engine.Delegate(t.Context(), parent.ID, changed); !errors.Is(err, core.ErrConflict) {
					t.Fatalf("changed raw request reused the original ID: %v", err)
				}
			}
			if tc.name == "short parent" {
				for i, timeout := range []int{0, tc.want} {
					invalid := task
					invalid.RequestID, invalid.AllowWrite, invalid.Timeout = fmt.Sprint("grant-", i), true, timeout
					if _, err := engine.Delegate(t.Context(), parent.ID, invalid); !errors.Is(err, core.ErrInvalid) {
						t.Fatal(err)
					}
				}
				_, events, _, err := engine.Snapshot(parent.ID, 0)
				if err != nil {
					t.Fatal(err)
				}
				var matching []core.GraphAdmissionFailure
				for _, event := range events {
					if a := event.GraphAdmission; a != nil && (a.RequestID == "grant-0" || a.RequestID == "grant-1") {
						matching = append(matching, *a)
					}
				}
				if len(matching) != 2 || matching[0].Fingerprint != matching[1].Fingerprint || matching[1].Repeated != 2 {
					t.Fatalf("equivalent default and explicit limit reset admission progress: %+v", matching)
				}
			}
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			engine = reopened
			replayed, err := engine.Delegate(t.Context(), parent.ID, task)
			if err != nil || replayed.ID != child.ID || replayed.Request.Timeout != tc.want ||
				replayed.TaskRequest == nil || !reflect.DeepEqual(*replayed.TaskRequest, task) || len(engine.List()) != 2 {
				t.Fatalf("restart changed the accepted raw request or its deadline: %+v %v", replayed, err)
			}
		})
	}
}

func TestNativeTaskLoopAdmitsOmittedTimeoutUnderShortParent(t *testing.T) {
	var parentTurns, childTurns atomic.Int32
	var childID core.RunID
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "child" {
			if in.MaxTokens != 100 {
				return provider.Turn{}, fmt.Errorf("omitted output limit did not inherit: %d", in.MaxTokens)
			}
			if childTurns.Add(1) == 1 {
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "check", Name: "run_command",
					Arguments: json.RawMessage(`{"argv":["/usr/bin/true"]}`)}}}, nil
			}
			if in.Messages[len(in.Messages)-1].IsError {
				return provider.Turn{}, errors.New("child investigation failed")
			}
			return provider.Turn{Text: "checked"}, nil
		}
		switch parentTurns.Add(1) {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "delegate", Name: "task_spawn",
				Arguments: json.RawMessage(`{"request_id":"child","prompt":"child","mode":"plan","investigation":true,"allow_exec":true,"max_turns":4}`)}}}, nil
		case 2:
			var child core.Run
			last := in.Messages[len(in.Messages)-1]
			if last.IsError || json.Unmarshal([]byte(last.Content), &child) != nil || child.ID == "" {
				return provider.Turn{}, fmt.Errorf("default child was not admitted: %s", last.Content)
			}
			childID = child.ID
			args, err := json.Marshal(map[string]core.RunID{"id": child.ID})
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "wait", Name: "task_wait", Arguments: args}}}, err
		default:
			return provider.Turn{Text: "finished"}, nil
		}
	}})
	input := request(t)
	input.Timeout, input.MaxTurns, input.MaxTasks, input.TaskTurns, input.AllowExec = 300, 8, 1, 4, true
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, parent.ID); final.State != core.Completed {
		t.Fatalf("native optional delegation failed: %+v", final)
	}
	child, _, _, err := engine.Snapshot(childID, 0)
	if err != nil || child.State != core.Completed || child.Request.Timeout != 300 || child.Request.MaxTokens != 100 ||
		child.TaskRequest == nil || child.TaskRequest.Timeout != 0 || child.TaskRequest.MaxTokens != 0 ||
		childTurns.Load() != 2 || len(engine.List()) != 2 {
		t.Fatalf("native child defaults or execution changed: %+v %v", child, err)
	}
	_, events, _, err := engine.Snapshot(parent.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	spawned := 0
	for _, event := range events {
		if event.Kind == "task_admission_failed" {
			t.Fatalf("default request needed repair: %+v", event.GraphAdmission)
		}
		if event.Kind == "task_spawned" {
			spawned++
		}
	}
	if spawned != 1 {
		t.Fatalf("native child spawned %d times", spawned)
	}
}
