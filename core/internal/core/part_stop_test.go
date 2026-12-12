package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

type partStopStep func(ctx context.Context, in provider.Input, round int) (provider.Turn, error)

type partStopScript struct {
	mu     sync.Mutex
	rounds map[string]int
	steps  map[string]partStopStep
}

func (s *partStopScript) backend() backend {
	return backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		s.mu.Lock()
		key := ""
		for _, m := range in.Messages {
			if _, ok := s.steps[m.Content]; ok && m.Role == provider.User {
				key = m.Content
				break
			}
		}
		step := s.steps[key]
		s.rounds[key]++
		round := s.rounds[key]
		s.mu.Unlock()
		if step == nil {
			return provider.Turn{Text: "done"}, nil
		}
		return step(ctx, in, round)
	}}
}

func partStopFixture(t *testing.T, steps map[string]partStopStep) (*core.Engine, core.Request) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	script := &partStopScript{rounds: map[string]int{}, steps: steps}
	engine := budgetEngine(t, script.backend(), core.ModelConcurrency{Total: 4, PerWorkspace: 4, PerAuthRoute: 4})
	q := request(t)
	q.RequestID, q.Prompt, q.Loop, q.Auth = "lead", "lead", core.LoopRequest{Version: 1}, provider.OAuth
	q.MaxTurns, q.MaxTasks, q.TaskTurns, q.Timeout = 12, 3, 11, 30
	if err := engine.Quota.Record(quota.Status{Provider: string(q.Provider), Auth: string(q.Auth), Source: "query",
		ObservedAt: time.Now(), Windows: []quota.Window{{Name: "weekly", UsedPercent: 30}}}); err != nil {
		t.Fatal(err)
	}
	return engine, q
}

func partStopSpawn(id, line string, delegate bool) provider.ToolCall {
	args := fmt.Sprintf(`{"request_id":%q,"prompt":%q,"line":%q,"allow_delegate":%t,"max_turns":3,"max_tokens":64,"timeout_seconds":20}`,
		id, "part-"+id, line, delegate)
	return provider.ToolCall{ID: "spawn-" + id, Name: "task_spawn", Arguments: json.RawMessage(args)}
}

func partStopCall(callID, name string, id core.RunID) provider.Turn {
	return provider.Turn{ToolCalls: []provider.ToolCall{{ID: callID, Name: name, Arguments: json.RawMessage(`{"id":"` + string(id) + `"}`)}}}
}

func partStopResult(in provider.Input, callID string) (provider.Message, error) {
	for _, m := range in.Messages {
		if m.Role == provider.ToolRole && m.ToolCallID == callID {
			return m, nil
		}
	}
	return provider.Message{}, fmt.Errorf("no result for %s", callID)
}

func partStopSpawned(in provider.Input, callID string) (core.RunID, error) {
	m, err := partStopResult(in, callID)
	if err != nil {
		return "", err
	}
	var run struct {
		ID core.RunID `json:"id"`
	}
	if err := json.Unmarshal([]byte(m.Content), &run); err != nil || run.ID == "" {
		return "", fmt.Errorf("spawn %s returned no run: %s", callID, m.Content)
	}
	return run.ID, nil
}

func partStopUntil(ctx context.Context, e *core.Engine, id core.RunID, match func(core.Event) bool) (core.Run, []core.Event, error) {
	for {
		run, events, changed, err := e.Snapshot(id, 0)
		if err != nil {
			return core.Run{}, nil, err
		}
		if match == nil && run.State != core.Running {
			return run, events, nil
		}
		for _, ev := range events {
			if match != nil && match(ev) {
				return run, events, nil
			}
		}
		select {
		case <-ctx.Done():
			return core.Run{}, nil, ctx.Err()
		case <-changed:
		}
	}
}

func partStopReceive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		t.Fatal("expected signal did not arrive")
		var zero T
		return zero
	}
}

func partStopPark(ctx context.Context, parked chan<- string, name string, release <-chan struct{}) (provider.Turn, error) {
	parked <- name
	select {
	case <-release:
		return provider.Turn{Text: name + " finished"}, nil
	case <-ctx.Done():
		return provider.Turn{}, ctx.Err()
	}
}

func partStopParts(t *testing.T, e *core.Engine, lead core.RunID) map[string]core.Run {
	t.Helper()
	list, err := e.Tasks(lead)
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]core.Run{}
	for _, task := range list.Tasks {
		if task.ParentRunID == "" {
			continue
		}
		run, _, _, err := e.Snapshot(task.ID, 0)
		if err != nil || run.TaskRequest == nil {
			t.Fatalf("part %s: %+v %v", task.ID, run, err)
		}
		parts[run.TaskRequest.RequestID] = run
	}
	return parts
}

func partStopState(t *testing.T, e *core.Engine, id core.RunID) core.State {
	t.Helper()
	run, _, _, err := e.Snapshot(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	return run.State
}

func partStopAdopted(t *testing.T, e *core.Engine, lead, part core.RunID) core.State {
	t.Helper()
	for _, ev := range runEvents(t, e, lead) {
		if ev.Kind == "task_result" && ev.TaskResult != nil && ev.TaskResult.Run.ID == part {
			return ev.TaskResult.Run.State
		}
	}
	t.Fatalf("lead never took in part %s", part)
	return ""
}

func TestPartStopEndsOnlyThatPartAndItsHelpers(t *testing.T) {
	parked, stopped, release := make(chan string, 3), make(chan struct{}), make(chan struct{})
	engine, q := partStopFixture(t, map[string]partStopStep{
		"lead": func(ctx context.Context, in provider.Input, round int) (provider.Turn, error) {
			switch round {
			case 1:
				return provider.Turn{ToolCalls: []provider.ToolCall{partStopSpawn("a", "fix the login page", true), partStopSpawn("b", "write the guide", false)}}, nil
			case 2:
				for range 3 {
					select {
					case <-parked:
					case <-ctx.Done():
						return provider.Turn{}, ctx.Err()
					}
				}
				a, err := partStopSpawned(in, "spawn-a")
				return partStopCall("stop", "task_cancel", a), err
			case 3:
				close(stopped)
				select {
				case <-release:
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
			}
			return provider.Turn{Text: "done"}, nil
		},
		"part-a": func(ctx context.Context, _ provider.Input, round int) (provider.Turn, error) {
			if round == 1 {
				return provider.Turn{ToolCalls: []provider.ToolCall{partStopSpawn("a1", "", false)}}, nil
			}
			return partStopPark(ctx, parked, "a", nil)
		},
		"part-a1": func(ctx context.Context, _ provider.Input, _ int) (provider.Turn, error) {
			return partStopPark(ctx, parked, "a1", nil)
		},
		"part-b": func(ctx context.Context, _ provider.Input, _ int) (provider.Turn, error) {
			return partStopPark(ctx, parked, "b", release)
		},
	})
	lead, err := engine.Submit(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	partStopReceive(t, stopped)
	parts := partStopParts(t, engine, lead.ID)
	for _, name := range []string{"a", "a1"} {
		if got := completed(t, engine, parts[name].ID); got.State != core.Cancelled {
			t.Fatalf("part %s ended %s, want cancelled", name, got.State)
		}
	}
	if b, l := partStopState(t, engine, parts["b"].ID), partStopState(t, engine, lead.ID); b != core.Running || l != core.Running {
		t.Fatalf("stopping one part reached others: sibling %s, lead %s", b, l)
	}
	close(release)
	if final := completed(t, engine, lead.ID); final.State != core.Completed {
		t.Fatalf("lead ended %s: %s", final.State, final.Error)
	}
	if got := partStopAdopted(t, engine, lead.ID, parts["a"].ID); got != core.Cancelled {
		t.Fatalf("lead took in the stopped part as %s", got)
	}
	if got := partStopAdopted(t, engine, lead.ID, parts["b"].ID); got != core.Completed {
		t.Fatalf("lead took in the sibling as %s", got)
	}
}

func TestPartStopOfFinishedPartChangesNothing(t *testing.T) {
	type before struct {
		run    core.Run
		events int
	}
	parked, stopped, release := make(chan string, 1), make(chan struct{}), make(chan struct{})
	seen := make(chan before, 1)
	var engine *core.Engine
	engine, q := partStopFixture(t, map[string]partStopStep{
		"lead": func(ctx context.Context, in provider.Input, round int) (provider.Turn, error) {
			switch round {
			case 1:
				return provider.Turn{ToolCalls: []provider.ToolCall{partStopSpawn("a", "fix the login page", false), partStopSpawn("b", "write the guide", false)}}, nil
			case 2:
				select {
				case <-parked:
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
				a, err := partStopSpawned(in, "spawn-a")
				if err != nil {
					return provider.Turn{}, err
				}
				run, events, err := partStopUntil(ctx, engine, a, nil)
				seen <- before{run, len(events)}
				return partStopCall("stop", "task_cancel", a), err
			case 3:
				close(stopped)
				select {
				case <-release:
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
			}
			return provider.Turn{Text: "done"}, nil
		},
		"part-a": func(context.Context, provider.Input, int) (provider.Turn, error) {
			return provider.Turn{Text: "login page fixed"}, nil
		},
		"part-b": func(ctx context.Context, _ provider.Input, _ int) (provider.Turn, error) {
			return partStopPark(ctx, parked, "b", release)
		},
	})
	lead, err := engine.Submit(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	was := partStopReceive(t, seen)
	partStopReceive(t, stopped)
	parts := partStopParts(t, engine, lead.ID)
	now, events, _, err := engine.Snapshot(parts["a"].ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if was.run.State != core.Completed || now.State != core.Completed || now.Sequence != was.run.Sequence || len(events) != was.events {
		t.Fatalf("stopping a finished part changed it: %s/%d/%d -> %s/%d/%d",
			was.run.State, was.run.Sequence, was.events, now.State, now.Sequence, len(events))
	}
	if b, l := partStopState(t, engine, parts["b"].ID), partStopState(t, engine, lead.ID); b != core.Running || l != core.Running {
		t.Fatalf("stopping a finished part reached others: sibling %s, lead %s", b, l)
	}
	close(release)
	if final := completed(t, engine, lead.ID); final.State != core.Completed {
		t.Fatalf("lead ended %s: %s", final.State, final.Error)
	}
}

func TestPartStopEndsAPartWaitingOnItsQuestion(t *testing.T) {
	parked, stopped, release := make(chan string, 1), make(chan struct{}), make(chan struct{})
	var engine *core.Engine
	engine, q := partStopFixture(t, map[string]partStopStep{
		"lead": func(ctx context.Context, in provider.Input, round int) (provider.Turn, error) {
			switch round {
			case 1:
				return provider.Turn{ToolCalls: []provider.ToolCall{partStopSpawn("a", "fix the login page", false), partStopSpawn("b", "write the guide", false)}}, nil
			case 2:
				select {
				case <-parked:
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
				a, err := partStopSpawned(in, "spawn-a")
				if err != nil {
					return provider.Turn{}, err
				}
				_, _, err = partStopUntil(ctx, engine, a, func(ev core.Event) bool { return ev.Kind == "question_requested" })
				return partStopCall("stop", "task_cancel", a), err
			case 3:
				close(stopped)
				select {
				case <-release:
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
			}
			return provider.Turn{Text: "done"}, nil
		},
		"part-a": func(context.Context, provider.Input, int) (provider.Turn, error) {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "ask", Name: "ask_user",
				Arguments: json.RawMessage(`{"title":"Page","prompt":"Which login page?","options":[],"multi_select":false,"required":true}`)}}}, nil
		},
		"part-b": func(ctx context.Context, _ provider.Input, _ int) (provider.Turn, error) {
			return partStopPark(ctx, parked, "b", release)
		},
	})
	lead, err := engine.Submit(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	partStopReceive(t, stopped)
	parts := partStopParts(t, engine, lead.ID)
	a := parts["a"].ID
	if got := completed(t, engine, a); got.State != core.Cancelled {
		t.Fatalf("asking part ended %s, want cancelled", got.State)
	}
	questions, err := engine.Questions(a)
	if err != nil || len(questions) != 1 || questions[0].State != "expired" {
		t.Fatalf("the stopped part's question still waits: %+v %v", questions, err)
	}
	if b, l := partStopState(t, engine, parts["b"].ID), partStopState(t, engine, lead.ID); b != core.Running || l != core.Running {
		t.Fatalf("stopping an asking part reached others: sibling %s, lead %s", b, l)
	}
	close(release)
	if final := completed(t, engine, lead.ID); final.State != core.Completed {
		t.Fatalf("lead ended %s: %s", final.State, final.Error)
	}
	if got := partStopAdopted(t, engine, lead.ID, a); got != core.Cancelled {
		t.Fatalf("lead took in the asking part as %s", got)
	}
}

type partStopWaitSeen struct {
	result  core.TaskResult
	isError bool
	words   int
	err     error
}

func partStopWaitResult(in provider.Input, callID, words string) partStopWaitSeen {
	var seen partStopWaitSeen
	m, err := partStopResult(in, callID)
	if err != nil {
		return partStopWaitSeen{err: err}
	}
	seen.isError = m.IsError
	seen.err = json.Unmarshal([]byte(m.Content), &seen.result)
	for _, msg := range in.Messages {
		if msg.Role == provider.User && msg.Content == words {
			seen.words++
		}
	}
	return seen
}

func partStopToolStarted(t *testing.T, e *core.Engine, run core.RunID, callID string) {
	t.Helper()
	runEvent(t, e, run, func(ev core.Event) bool {
		return ev.Kind == "tool_started" && ev.ToolCall != nil && ev.ToolCall.ID == callID
	})
}

func TestPartStopWaitReturnsOnceForThePerson(t *testing.T) {
	const words = "who is working on what?"
	parked, release := make(chan string, 1), make(chan struct{})
	waits := make(chan partStopWaitSeen, 2)
	lists := make(chan core.TaskList, 1)
	helperLists := make(chan string, 1)
	engine, q := partStopFixture(t, map[string]partStopStep{
		"lead": func(_ context.Context, in provider.Input, round int) (provider.Turn, error) {
			switch round {
			case 1:
				return provider.Turn{ToolCalls: []provider.ToolCall{partStopSpawn("b", "write the guide", false)}}, nil
			case 2:
				b, err := partStopSpawned(in, "spawn-b")
				return partStopCall("wait-1", "task_wait", b), err
			case 3:
				waits <- partStopWaitResult(in, "wait-1", words)
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "list", Name: "task_list", Arguments: json.RawMessage(`{}`)}}}, nil
			case 4:
				m, err := partStopResult(in, "list")
				var list core.TaskList
				if err == nil {
					err = json.Unmarshal([]byte(m.Content), &list)
				}
				lists <- list
				b, spawnErr := partStopSpawned(in, "spawn-b")
				return partStopCall("wait-2", "task_wait", b), errors.Join(err, spawnErr)
			case 5:
				waits <- partStopWaitResult(in, "wait-2", words)
			}
			return provider.Turn{Text: "done"}, nil
		},
		"part-b": func(ctx context.Context, in provider.Input, round int) (provider.Turn, error) {
			if round == 1 {
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "own-list", Name: "task_list", Arguments: json.RawMessage(`{}`)}}}, nil
			}
			m, err := partStopResult(in, "own-list")
			if err != nil {
				return provider.Turn{}, err
			}
			helperLists <- m.Content
			return partStopPark(ctx, parked, "b", release)
		},
	})
	lead, err := engine.Submit(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	partStopReceive(t, parked)
	partStopToolStarted(t, engine, lead.ID, "wait-1")
	if _, err := engine.Steer(t.Context(), lead.ID, core.Instruction{RequestID: "who", Text: words}); err != nil {
		t.Fatal(err)
	}
	first := partStopReceive(t, waits)
	if first.err != nil || first.isError || !first.result.PersonMessageWaiting || first.result.Run.State != core.Running || first.words != 1 {
		t.Fatalf("wait did not return once for the person: %+v", first)
	}
	list := partStopReceive(t, lists)
	parts := partStopParts(t, engine, lead.ID)
	listed := map[core.RunID]core.TaskSummary{}
	for _, task := range list.Tasks {
		listed[task.ID] = task
	}
	if part := listed[parts["b"].ID]; part.Line != "write the guide" || part.State != core.Running || listed[lead.ID].Line != "" {
		t.Fatalf("lead's list: %+v", list.Tasks)
	}
	if own := partStopReceive(t, helperLists); strings.Contains(own, `"line"`) {
		t.Fatalf("a part's own list shows lines: %s", own)
	}
	partStopToolStarted(t, engine, lead.ID, "wait-2")
	close(release)
	second := partStopReceive(t, waits)
	if second.err != nil || second.isError || second.result.PersonMessageWaiting || second.result.Run.State != core.Completed || second.words != 1 {
		t.Fatalf("second wait did not wait for the part: %+v", second)
	}
	if final := completed(t, engine, lead.ID); final.State != core.Completed {
		t.Fatalf("lead ended %s: %s", final.State, final.Error)
	}
}

func TestPartStopWaitKeepsWaitingThroughAHelperMessage(t *testing.T) {
	parked, release, send := make(chan string, 1), make(chan struct{}), make(chan struct{})
	waits := make(chan partStopWaitSeen, 1)
	engine, q := partStopFixture(t, map[string]partStopStep{
		"lead": func(_ context.Context, in provider.Input, round int) (provider.Turn, error) {
			switch round {
			case 1:
				return provider.Turn{ToolCalls: []provider.ToolCall{partStopSpawn("b", "write the guide", false)}}, nil
			case 2:
				b, err := partStopSpawned(in, "spawn-b")
				return partStopCall("wait-1", "task_wait", b), err
			case 3:
				waits <- partStopWaitResult(in, "wait-1", "")
			}
			return provider.Turn{Text: "done"}, nil
		},
		"part-b": func(ctx context.Context, _ provider.Input, round int) (provider.Turn, error) {
			if round == 1 {
				select {
				case <-send:
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "note", Name: "task_send",
					Arguments: json.RawMessage(`{"request_id":"note","text":"halfway there"}`)}}}, nil
			}
			return partStopPark(ctx, parked, "b", release)
		},
	})
	lead, err := engine.Submit(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	partStopToolStarted(t, engine, lead.ID, "wait-1")
	close(send)
	runEvent(t, engine, lead.ID, func(ev core.Event) bool { return ev.Kind == "instruction_queued" && ev.TaskMessage != nil })
	partStopReceive(t, parked)
	close(release)
	seen := partStopReceive(t, waits)
	if seen.err != nil || seen.isError || seen.result.PersonMessageWaiting || seen.result.Run.State != core.Completed {
		t.Fatalf("a part's message cut the lead's wait short: %+v", seen)
	}
	if final := completed(t, engine, lead.ID); final.State != core.Completed {
		t.Fatalf("lead ended %s: %s", final.State, final.Error)
	}
}
