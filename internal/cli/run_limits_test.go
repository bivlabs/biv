package cli_test

import (
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

func submittedLimits(t *testing.T, core *agentCore) (turns, seconds string) {
	t.Helper()
	core.mu.Lock()
	defer core.mu.Unlock()
	if len(core.requests) != 1 {
		t.Fatalf("%d submissions, want 1", len(core.requests))
	}
	return string(core.requests[0]["max_turns"]), string(core.requests[0]["timeout_seconds"])
}

func TestRunForwardsItsTurnAndTimeLimitsToTheEngine(t *testing.T) {
	for _, tc := range []struct {
		name         string
		flags        []string
		turns, times int
	}{
		{"flags", []string{"--max-turns", "7", "--timeout", "43"}, 7, 43},
		{"defaults", nil, protocol.DefaultMaxTurns, protocol.DefaultTimeoutSeconds},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := completedCore()
			if _, err := core.serve(t).run(bounded(t), append(append([]string{}, runArgs...), append(tc.flags, "--detach")...)...); err != nil {
				t.Fatal(err)
			}
			turns, seconds := submittedLimits(t, core)
			if turns != strconv.Itoa(tc.turns) || seconds != strconv.Itoa(tc.times) {
				t.Fatalf("engine received max_turns %s, timeout_seconds %s", turns, seconds)
			}
		})
	}
}

func TestRunEndedAtALimitIsFailedWithItsCategoryAndExitsSix(t *testing.T) {
	for _, tc := range []struct {
		category, flag, value, limit string
	}{
		{"turn_limit", "--max-turns", "7", "max_turns"},
		{"deadline", "--timeout", "43", "timeout_seconds"},
	} {
		t.Run(tc.category, func(t *testing.T) {
			core := completedCore()
			core.events = []string{agentState, agentToolUse, agentUsage1}
			core.snapshot = `{"id":"run_1","session_id":"session_1","state":"failed","sequence":3,"error":"limit reached",` +
				`"failure":{"category":"` + tc.category + `","effects":{"writes":0,"commands":0,"tasks":0},` +
				`"limit":{"name":"` + tc.limit + `","value":` + tc.value + `}}}`
			output, err := core.serve(t).run(bounded(t), append(append([]string{}, runArgs...), tc.flag, tc.value, "--output", "json")...)
			var ended *cli.RunError
			if !errors.As(err, &ended) || cli.ExitCode(err) != cli.ExitRunEnded || cli.ExitRunEnded != 6 {
				t.Fatalf("ended run: %v (exit %d)", err, cli.ExitCode(err))
			}
			var result struct {
				State   string
				Failure struct{ Category string }
			}
			if err := json.Unmarshal(output, &result); err != nil || result.State != "failed" || result.Failure.Category != tc.category {
				t.Fatalf("result state %q category %q: %v", result.State, result.Failure.Category, err)
			}
			turns, seconds := submittedLimits(t, core)
			want := map[string]string{"--max-turns": turns, "--timeout": seconds}[tc.flag]
			if want != tc.value {
				t.Fatalf("engine received %s for %s, want %s", want, tc.flag, tc.value)
			}
		})
	}
}
