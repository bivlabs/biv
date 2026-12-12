package protocol

import (
	"errors"
	"testing"
)

func TestRunLimitsLeaveRoundsAndDeadlineToTheEngine(t *testing.T) {
	for _, test := range []struct {
		turns, timeout, retries, tasks, pool int
		ok                                   bool
	}{
		{DefaultMaxTurns, DefaultTimeoutSeconds, DefaultMaxRetries, 0, 0, true},
		{MaxRunTurns, MaxRunTimeoutSeconds, MaxRunRetries, 16, 256, true},
		{0, 0, 0, 2, 0, true},
		{MaxRunTurns + 1, 10, 0, 0, 0, false},
		{-1, 10, 0, 0, 0, false},
		{2, MaxRunTimeoutSeconds + 1, 0, 0, 0, false},
		{2, -1, 0, 0, 0, false},
		{2, 10, MaxRunRetries + 1, 0, 0, false},
		{2, 10, 0, 0, 4, false},
	} {
		request := Request{RequestID: "limits", Provider: "openai", Auth: "oauth", Model: "fixture",
			Prompt: "Build the page", Workspace: t.TempDir(), Mode: "work",
			MaxTurns: test.turns, MaxTokens: DefaultMaxTokens, Timeout: test.timeout,
			MaxRetries: test.retries, MaxTasks: test.tasks, TaskTurns: test.pool}
		err := request.Validate()
		if (err == nil) != test.ok || err != nil && !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: %v, want ok %t", test, err, test.ok)
		}
	}
	if DefaultMaxTurns != 0 || DefaultTimeoutSeconds != 0 || DefaultMaxRetries != MaxRunRetries {
		t.Fatalf("defaults of %d rounds, %d s and %d retries do not leave the limits to the engine",
			DefaultMaxTurns, DefaultTimeoutSeconds, DefaultMaxRetries)
	}
}

func TestInvestigationRequiresOrdinaryPlanAndCommandAuthority(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Request)
		ok     bool
	}{
		{"ordinary investigation", func(*Request) {}, true},
		{"without commands", func(r *Request) { r.AllowExec = false }, false},
		{"unmarked commands", func(r *Request) { r.Investigation = false }, false},
		{"legacy read only", func(r *Request) { r.Investigation, r.AllowExec = false, false }, true},
		{"file writes", func(r *Request) { r.AllowWrite = true }, false},
		{"memory writes", func(r *Request) { r.MemoryScope, r.AllowMemoryWrite = "all", true }, false},
		{"build", func(r *Request) { r.Mode = "work" }, false},
		{"goal lead", func(r *Request) { r.Goal = &GoalReference{ID: "goal"} }, false},
		{"review", func(r *Request) { r.ReviewReference = &ReviewReference{} }, false},
		{"memory gate", func(r *Request) { r.MemoryGate = &RunMemoryGate{Point: "planning"} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Request{RequestID: "inspect", Provider: "openai", Auth: "oauth", Model: "fixture",
				Prompt: "Inspect connected devices", Workspace: t.TempDir(), Mode: "plan", Investigation: true, AllowExec: true}
			tc.change(&r)
			if err := r.Validate(); (err == nil) != tc.ok {
				t.Fatalf("investigation validation: %v, want accepted=%t", err, tc.ok)
			}
		})
	}
}
