package core_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestGoalStopRulesHoldARepeatedFailureAndAStalledRelay(t *testing.T) {
	const failing = `["/bin/sh","-c","echo checking; echo 'task.txt:1: want changed'; exit 1"]`
	const stopped = "operator direction required"
	for _, tc := range []struct {
		prompt, argv, stop, reason string
		checkpoints, repairs       int
	}{
		{"stop-repeat", failing, "repeated_failure", stopped, 2, 1},
		{"stop-stall", `["/usr/bin/printf","checked"]`, "no_progress", stopped, 3, 2},
		{"stop-stall-advised", `["/usr/bin/printf","checked"]`, "no_progress", stopped, 4, 3},
		{"stop-advised", failing, "repeated_failure", stopped, 3, 2},
		{"stop-advised-reuse", failing, "", "cited by an earlier repair", 2, 2},
		{"stop-advised-stale", failing, "", "started before the previous repair", 1, 1},
		{"stop-advised-writer", failing, "", "advice runs must be distinct completed read-only runs", 1, 1},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			t.Parallel()
			adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if slices.ContainsFunc(in.Messages, func(m provider.Message) bool { return strings.Contains(m.Content, "give-advice") }) {
					return provider.Turn{Text: "Advice: task.txt must change."}, nil
				}
				if len(in.Messages) == 1 {
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "check", Name: "run_command",
						Arguments: json.RawMessage(`{"argv":` + tc.argv + `,"timeout_seconds":5}`)}}}, nil
				}
				return provider.Turn{Text: "The check ran."}, nil
			}}
			directory, err := os.MkdirTemp("/tmp", "goal-stop-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(directory); err != nil {
					t.Error(err)
				}
			})
			config := core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: filepath.Join(directory, "core"), Credentials: credentials{},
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
			listener, release, err := server.Listen(config.Directory)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			ready, done := make(chan struct{}), make(chan error, 1)
			go func() {
				done <- (&server.Server{Engine: engine, Control: config.Control}).Serve(ctx, listener, func() error { close(ready); return nil })
			}()
			t.Cleanup(func() {
				cancel()
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(5 * time.Second):
					t.Error("goal core server did not stop")
				}
				if err := release(); err != nil {
					t.Error(err)
				}
			})
			select {
			case <-ready:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			input := request(t)
			input.Prompt, input.AllowExec = tc.prompt, true
			input.Evidence = &evidence.Scope{Paths: []string{"task.txt"}}
			if err := os.WriteFile(filepath.Join(input.Workspace, "task.txt"), []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			spec := goalSpec(t, engine, input)
			spec.Limits.Repairs, spec.Limits.Runs, spec.Limits.ModelCalls, spec.Limits.Decisions = 4, 6, 12, 12
			var argv []string
			if err := json.Unmarshal([]byte(tc.argv), &argv); err != nil {
				t.Fatal(err)
			}
			spec.Commands = []core.GoalCommandGrant{{Argv: argv}}
			admitted, err := engine.CreateGoal(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			changeGoal(t, engine, *admitted.Goal, "resume")
			stopped := func(g core.Goal) bool { return g.State != core.GoalActive }
			held := waitGoal(t, engine, admitted.GoalID, stopped)
			if held.State != core.GoalHeld || held.Progress == nil || held.Progress.Stop != tc.stop ||
				held.Progress.Checkpoints != tc.checkpoints || held.Usage.Repairs != tc.repairs ||
				!strings.Contains(held.Reason, tc.reason) {
				t.Fatalf("the relay did not stop by %q: %+v %+v", tc.reason, held, held.Progress)
			}
			advised, advice := map[string][2]int{"stop-advised": {1, 2}, "stop-advised-reuse": {1, 1}, "stop-stall-advised": {0, 2}}[tc.prompt], held.Progress
			if len(advice.Advised) != advised[0] || len(advice.AdviceRuns) != advised[1] ||
				advice.StallAdvised != (tc.prompt == "stop-stall-advised") {
				t.Fatalf("advice record %+v, want %d advised checks and %d advice runs", advice, advised[0], advised[1])
			}
			if tc.stop == core.GoalStopRepeatedFailure && (len(held.Progress.Failed) != 1 ||
				held.Progress.Failed[0].FirstError != "task.txt:1: want changed") {
				t.Fatalf("the stopped check did not name its first error line: %+v", held.Progress.Failed)
			}
			if tc.prompt != "stop-repeat" {
				return
			}
			changeGoal(t, engine, held, "resume")
			again := waitGoal(t, engine, admitted.GoalID, stopped)
			if again.State != core.GoalHeld || again.Progress == nil || again.Progress.Stop != tc.stop ||
				again.Progress.Checkpoints != 3 || again.Usage.Repairs != 2 {
				t.Fatalf("a resumed relay did not repair once and stop again: %+v %+v", again, again.Progress)
			}
		})
	}
}

func TestAPolicyHoldNamesItsRelayStop(t *testing.T) {
	for _, code := range []string{core.GoalStopBeyondIntent, core.GoalStopConsequentialAction, core.GoalStopPolicyError, "later"} {
		t.Run(code, func(t *testing.T) {
			adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
				return provider.Turn{Text: "done"}, nil
			}}
			config := core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: t.TempDir(), Credentials: credentials{},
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
			input.Prompt = "hold-code-" + code
			admitted, err := engine.CreateGoal(t.Context(), goalSpec(t, engine, input))
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
				t.Fatal(err)
			}
			goal := changeGoal(t, engine, *admitted.Goal, "resume")
			held := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State != core.GoalActive })
			if code == "later" {
				if held.State != core.GoalHeld || held.Progress != nil && held.Progress.Stop != "" ||
					!strings.Contains(held.Reason, "hold code") {
					t.Fatalf("an unknown hold code was taken: %+v %+v", held, held.Progress)
				}
				return
			}
			if held.State != core.GoalHeld || held.Progress == nil || held.Progress.Stop != code ||
				held.Reason != "fixture needs the owner" {
				t.Fatalf("the hold did not name %s: %+v %+v", code, held, held.Progress)
			}
			resumed := changeGoal(t, engine, held, "resume")
			if resumed.Progress != nil && resumed.Progress.Stop != "" {
				t.Fatalf("a resume kept the stop: %+v", resumed.Progress)
			}
		})
	}
}
