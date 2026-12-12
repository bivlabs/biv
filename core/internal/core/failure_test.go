package core_test

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestFailedRunCarriesItsFailureOnTheTerminalEventAndAfterRestart(t *testing.T) {
	write := provider.ToolCall{ID: "write", Name: "write_file", Arguments: []byte(`{"path":"marker","content":"x"}`)}
	list := provider.ToolCall{ID: "list", Name: "list_files", Arguments: []byte(`{"path":"."}`)}
	reset := time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)
	for _, test := range []struct {
		name     string
		prepare  func(*core.Request)
		complete func(context.Context, int32) (provider.Turn, error)
		want     core.RunFailure
	}{
		{"provider failure after a write", func(r *core.Request) { r.AllowWrite = true },
			func(_ context.Context, call int32) (provider.Turn, error) {
				if call == 1 {
					return provider.Turn{ToolCalls: []provider.ToolCall{write}}, nil
				}
				return provider.Turn{}, &provider.HTTPError{Status: 529}
			},
			core.RunFailure{Category: "unavailable", Action: "stop", Turn: 2, Attempt: 1, Status: 529,
				Effects: core.RunEffects{Writes: 1}, Transient: true,
				FailureReason: "overloaded", FailureAction: "wait_retry", Outcome: "exhausted"}},
		{"output limit", func(*core.Request) {},
			func(context.Context, int32) (provider.Turn, error) { return provider.Turn{}, provider.ErrOutputLimit },
			core.RunFailure{Category: "output_limit", Action: "stop", Turn: 1, Attempt: 1, RetrySafe: true,
				Limit:         &core.RunLimit{Name: "max_tokens", Value: 100},
				FailureReason: "bad_request", FailureAction: "stop_owner", Outcome: "stopped"}},
		{"usage limit", func(*core.Request) {},
			func(context.Context, int32) (provider.Turn, error) {
				return provider.Turn{}, &provider.HTTPError{Status: 429, Code: "usage_limit_reached", ResetAt: reset}
			},
			core.RunFailure{Category: "rate_limit", Action: "stop", Turn: 1, Attempt: 1, Status: 429, RetrySafe: true,
				Reason: "usage_limit_reached", ResetAt: &reset,
				FailureReason: "plan_window_used", FailureAction: "stop_owner", Outcome: "stopped"}},
		{"turn limit", func(r *core.Request) { r.MaxTurns = 1 },
			func(context.Context, int32) (provider.Turn, error) {
				return provider.Turn{ToolCalls: []provider.ToolCall{list}}, nil
			},
			core.RunFailure{Category: "turn_limit", Turn: 1, RetrySafe: true,
				Limit: &core.RunLimit{Name: "max_turns", Value: 1}}},
		{"deadline", func(r *core.Request) { r.Timeout = 1 },
			func(ctx context.Context, _ int32) (provider.Turn, error) {
				<-ctx.Done()
				return provider.Turn{}, ctx.Err()
			},
			core.RunFailure{Category: "deadline", Action: "stop", Turn: 1, Attempt: 1, RetrySafe: true,
				Limit: &core.RunLimit{Name: "timeout_seconds", Value: 1}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			test.prepare(&input)
			var calls atomic.Int32
			adapter := backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
				return test.complete(ctx, calls.Add(1))
			}}
			config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
			engine, err := newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				_ = engine.Close()
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			terminal := runEvent(t, engine, run.ID, func(e core.Event) bool {
				return e.Kind == "state" && e.Run != nil && e.Run.State != core.Running
			})
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
			restarted, err := newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := restarted.Close(); err != nil {
					t.Error(err)
				}
			})
			replayed, _, _, err := restarted.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			for name, got := range map[string]*core.RunFailure{
				"snapshot": final.Failure, "terminal event": terminal.Run.Failure, "after restart": replayed.Failure} {
				if final.State != core.Failed || got == nil || !reflect.DeepEqual(*got, test.want) {
					t.Fatalf("%s: state %s failure %+v, want %+v", name, final.State, got, test.want)
				}
			}
		})
	}
}
