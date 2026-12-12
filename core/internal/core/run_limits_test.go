package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

const oldTurnCap = 100

func TestRunLimitBoundariesAndDefaults(t *testing.T) {
	base := request(t)
	for _, test := range []struct {
		name                                 string
		turns, timeout, retries, tasks, pool int
		ok                                   bool
	}{
		{"engine defaults", 0, 0, 0, 0, 0, true},
		{"explicit maxima", core.RunTurnsMax, core.RunTimeoutMax, core.RunRetriesMax, 16, 256, true},
		{"delegation without a shared turn pool", 0, 0, 0, 2, 0, true},
		{"turns above the maximum", core.RunTurnsMax + 1, 10, 0, 0, 0, false},
		{"negative turns", -1, 10, 0, 0, 0, false},
		{"timeout above the maximum", 2, core.RunTimeoutMax + 1, 0, 0, 0, false},
		{"negative timeout", 2, -1, 0, 0, 0, false},
		{"too many retries", 2, 10, core.RunRetriesMax + 1, 0, 0, false},
		{"turn pool without delegation", 2, 10, 0, 0, 4, false},
	} {
		input := base
		input.MaxTurns, input.Timeout, input.MaxRetries = test.turns, test.timeout, test.retries
		input.MaxTasks, input.TaskTurns = test.tasks, test.pool
		parsed, err := core.ParseRequest(input)
		if (err == nil) != test.ok {
			t.Fatalf("%s: error %v, want ok %t", test.name, err, test.ok)
		}
		if err == nil && (parsed.MaxTurns != test.turns || parsed.Timeout != test.timeout) {
			t.Fatalf("%s: parsing changed the stored limits to %d and %d", test.name, parsed.MaxTurns, parsed.Timeout)
		}
	}
	zero := base
	zero.MaxTurns, zero.Timeout = 0, 0
	if zero.TimeoutSeconds() != core.RunTimeoutDefault || zero.TurnBound() != core.RunTurnsMax {
		t.Fatalf("zero limits resolve to a %d s deadline and a %d-round child bound", zero.TimeoutSeconds(), zero.TurnBound())
	}
	if base.TimeoutSeconds() != base.Timeout || base.TurnBound() != base.MaxTurns {
		t.Fatalf("explicit limits resolve to %d and %d, want %d and %d",
			base.TimeoutSeconds(), base.TurnBound(), base.Timeout, base.MaxTurns)
	}
}

func TestRunWithZeroLimitsHasNoRoundLimitAndASixHourDeadline(t *testing.T) {
	input := request(t)
	input.MaxTurns, input.Timeout = 0, 0
	const toolTurns = oldTurnCap + 1
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		if n := calls.Add(1); n <= toolTurns {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: fmt.Sprintf("list-%d", n), Name: "list_files",
				Arguments: json.RawMessage(`{"path":"."}`)}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	submitted := time.Now()
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if run.DeadlineAt == nil {
		t.Fatal("submitted run has no deadline")
	}
	if gap := run.DeadlineAt.Sub(submitted) - 6*time.Hour; gap < -time.Minute || gap > time.Minute {
		t.Fatalf("deadline %s is not six hours after submission at %s", run.DeadlineAt, submitted)
	}
	final := terminalWithin(t, engine, run.ID, time.Minute)
	if final.State != core.Completed || calls.Load() != toolTurns+1 {
		t.Fatalf("state %s after %d model calls (%s), want completed after %d", final.State, calls.Load(), final.Error, toolTurns+1)
	}
	if final.Request.MaxTurns != 0 || final.Request.Timeout != 0 {
		t.Fatalf("stored request limits became %d and %d", final.Request.MaxTurns, final.Request.Timeout)
	}
}

func TestChildRoundLimitsFollowTheParentAndTheSharedPool(t *testing.T) {
	for _, test := range []struct {
		name      string
		pool      int
		zeroChild bool
	}{
		{"with a shared turn pool", 256, false},
		{"without a shared turn pool", 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			input.MaxTurns, input.Timeout = 0, 0
			input.MaxTasks, input.TaskTurns = 2, test.pool
			spawn := func(id string, turns, timeout int) provider.Turn {
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: id, Name: "task_spawn", Arguments: json.RawMessage(fmt.Sprintf(
					`{"request_id":%q,"prompt":"child task","max_turns":%d,"max_tokens":0,"timeout_seconds":%d}`, id, turns, timeout))}}}
			}
			var schema atomic.Value
			results := make(chan string, 2)
			var rootCalls atomic.Int32
			engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				last := in.Messages[len(in.Messages)-1].Content
				if last == "child task" {
					return provider.Turn{Text: "child done"}, nil
				}
				switch rootCalls.Add(1) {
				case 1:
					for _, tool := range in.Tools {
						if tool.Name == "task_spawn" {
							schema.Store(string(tool.Parameters))
						}
					}
					return spawn("zero", 0, 0), nil
				case 2:
					results <- last
					return spawn("wide", oldTurnCap+50, 5), nil
				case 3:
					results <- last
				}
				return provider.Turn{Text: "root done"}, nil
			}})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("root ended %s: %s", final.State, final.Error)
			}
			minimum := 1
			if test.zeroChild {
				minimum = 0
			}
			got, _ := schema.Load().(string)
			if !strings.Contains(got, fmt.Sprintf(`"max_turns":{"type":"integer","minimum":%d,"maximum":%d,`, minimum, core.RunTurnsMax)) ||
				!strings.Contains(got, fmt.Sprintf(`"timeout_seconds":{"type":"integer","minimum":0,"maximum":%d,`, core.RunTimeoutDefault)) {
				t.Fatalf("task_spawn schema does not offer the parent's limits: %s", got)
			}
			zero := <-results
			if refused := strings.Contains(zero, "Tool error"); refused == test.zeroChild ||
				refused && !strings.Contains(zero, "explicit max_turns") {
				t.Fatalf("a child with max_turns 0 and timeout_seconds 0: %s", zero)
			}
			if wide := <-results; strings.Contains(wide, "Tool error") {
				t.Fatalf("a child above the old turn cap was refused under a parent without a round limit: %s", wide)
			}
		})
	}
}

func terminalWithin(t *testing.T, engine *core.Engine, id core.RunID, limit time.Duration) core.Run {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	for {
		run, _, changed, err := engine.Snapshot(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		if run.State != core.Running {
			return run
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("run did not end within %s", limit)
		}
	}
}
