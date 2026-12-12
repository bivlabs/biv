package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/policy"
)

func TestGoalCapabilityPeer(t *testing.T) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-2] != "goal-capability-peer" {
		return
	}
	mode := os.Args[len(os.Args)-1]
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(2)
	}
	var in GoalPolicyInput
	if json.Unmarshal(input, &in) != nil {
		os.Exit(3)
	}
	fd, err := strconv.Atoi(os.Getenv(policy.CapabilityFDEnv))
	if err != nil || fd != 3 {
		os.Exit(4)
	}
	file := os.NewFile(uintptr(fd), "private capability")
	token, err := io.ReadAll(io.LimitReader(file, policy.MaxCapabilityBytes+1))
	closeErr := file.Close()
	if err != nil || closeErr != nil || len(token) == 0 || len(token) > policy.MaxCapabilityBytes {
		os.Exit(5)
	}
	if bytes.Contains(input, token) || strings.Contains(strings.Join(os.Environ(), "\n"), string(token)) ||
		strings.Contains(strings.Join(os.Args, "\n"), string(token)) {
		os.Exit(6)
	}
	if mode == "race-options" {
		if _, err := io.WriteString(os.Stdout, os.Getenv("GORACE")); err != nil {
			os.Exit(12)
		}
		os.Exit(0)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	checks := []struct {
		path string
		code int
	}{
		{"/read", http.StatusOK},
		{"/memory", http.StatusOK},
		{"/write", http.StatusForbidden},
		{"/other-goal", http.StatusForbidden},
		{"/other-workspace", http.StatusForbidden},
		{"/user-memory", http.StatusForbidden},
	}
	if mode == "wait" {
		checks = checks[:1]
		checks[0].path = "/wait"
	}
	if mode == "expired" {
		checks = checks[:1]
		checks[0].code = http.StatusUnauthorized
	}
	for _, check := range checks {
		req, err := http.NewRequest(http.MethodGet, in.CoreSocket+check.path, nil)
		if err != nil {
			os.Exit(7)
		}
		req.Header.Set("Authorization", "Bearer "+string(token))
		response, err := client.Do(req)
		if err != nil {
			os.Exit(8)
		}
		_ = response.Body.Close()
		if response.StatusCode != check.code {
			os.Exit(9)
		}
	}
	switch mode {
	case "fail":
		_, _ = fmt.Fprintln(os.Stderr, "ordinary helper failure")
		os.Exit(10)
	case "expose":
		_, _ = os.Stderr.Write(token)
		os.Exit(11)
	default:
		_ = json.NewEncoder(os.Stdout).Encode(GoalDecision{Sequence: in.Goal.Sequence,
			PolicySHA: in.Goal.Policy.SHA256, Kind: "hold", Payload: json.RawMessage(`{"reason":"fixture complete"}`)})
	}
	os.Exit(0)
}

func goalCapabilityEngine(t *testing.T) (*Engine, Goal) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "authority")
	if err := control.Initialize(dir); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	registry, err := policy.Open(filepath.Join(t.TempDir(), "policies"))
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := registry.Install(executable)
	if err != nil {
		t.Fatal(err)
	}
	goal := goalJournalFixture(t).goal
	goal.Policy = policy.Selection{SHA256: artifact.SHA256}
	return &Engine{config: Config{Control: store, PolicyRaceExitDelay: new(time.Duration)}, Policies: registry}, goal
}

func TestPolicyRaceExitDelayConfigIsCopiedAndValidated(t *testing.T) {
	delay := time.Duration(0)
	engine, err := newTestEngine(t, t.Context(), Config{Directory: t.TempDir(), PolicyRaceExitDelay: &delay})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	delay = time.Second
	if engine.config.PolicyRaceExitDelay == nil || *engine.config.PolicyRaceExitDelay != 0 {
		t.Fatal("policy race delay aliases the caller's mutable configuration")
	}
	delay = -time.Millisecond
	if _, err := newTestEngine(t, t.Context(), Config{Directory: t.TempDir(), PolicyRaceExitDelay: &delay}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("negative policy race delay was admitted: %v", err)
	}
}

func TestGoalPolicyRaceExitDelayReachesTheChild(t *testing.T) {
	engine, goal := goalCapabilityEngine(t)
	goal.Policy.Args = []string{"-test.run=^TestGoalCapabilityPeer$", "--", "goal-capability-peer", "race-options"}
	input, err := json.Marshal(GoalPolicyInput{Version: 1, Goal: goal})
	if err != nil {
		t.Fatal(err)
	}
	result, err := invokeGoalPolicy(engine.config.goalPolicyIssuer(), engine.Policies, engine.config.PolicyRaceExitDelay, t.Context(), goal, input)
	if err != nil || result.Outcome != "exited" || result.ExitCode == nil || *result.ExitCode != 0 || string(result.Output) != "atexit_sleep_ms=0" {
		t.Fatalf("engine did not apply its policy exit delay: %+v %v", result, err)
	}
}

func TestGoalPolicyCapabilityScopeReleaseAndCancellation(t *testing.T) {
	for _, mode := range []string{"success", "fail", "expose", "wait"} {
		t.Run(mode, func(t *testing.T) {
			engine, goal := goalCapabilityEngine(t)
			goal.Policy.Args = []string{"-test.run=^TestGoalCapabilityPeer$", "--", "goal-capability-peer", mode}
			type observed struct {
				token     string
				principal control.Principal
			}
			seen := make(chan observed, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				principal, err := engine.config.Control.Authenticate(token)
				if err != nil {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				if r.URL.Path == "/read" || r.URL.Path == "/wait" {
					seen <- observed{token, principal}
				}
				workspace, goalID, grant := goal.Spec.Template.Workspace, goal.ID, "read"
				switch r.URL.Path {
				case "/memory":
					grant = "memory.workspace.read"
				case "/write":
					grant = "write"
				case "/other-goal":
					goalID = "another-goal"
				case "/other-workspace":
					workspace = filepath.Join(workspace, "another")
				case "/user-memory":
					grant = "memory.user.read"
				case "/wait":
					<-r.Context().Done()
					return
				}
				if !principal.Allows(workspace, goalID, grant) {
					http.Error(w, "forbidden", http.StatusForbidden)
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()
			input, err := json.Marshal(GoalPolicyInput{Version: 1, CoreSocket: server.URL, Goal: goal})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			type finished struct {
				result policy.Result
				err    error
			}
			done := make(chan finished, 1)
			go func() {
				result, err := invokeGoalPolicy(engine.config.goalPolicyIssuer(), engine.Policies, engine.config.PolicyRaceExitDelay, ctx, goal, input)
				done <- finished{result, err}
			}()
			var credential observed
			select {
			case credential = <-seen:
			case result := <-done:
				t.Fatalf("child exited before its scoped request: outcome=%s err=%v", result.result.Outcome, result.err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if mode == "wait" {
				cancel()
			}
			var result finished
			select {
			case result = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("policy invocation did not finish")
			}
			switch mode {
			case "success":
				if result.err != nil || result.result.Outcome != "exited" {
					t.Fatalf("scoped policy failed: %v", result.err)
				}
			case "wait":
				if !errors.Is(result.err, context.Canceled) || result.result.Outcome != "cancelled" {
					t.Fatalf("cancelled policy was not stopped: %v", result.err)
				}
			default:
				if result.err == nil || result.result.Outcome != "failed" {
					t.Fatal("failed helper was accepted")
				}
			}
			if credential.principal.Valid() {
				t.Fatal("finished invocation retained authority")
			}
			if _, err := engine.config.Control.Authenticate(credential.token); err == nil {
				t.Fatal("released token still authenticated")
			}
			select {
			case <-credential.principal.Done():
			default:
				t.Fatal("release did not close the authority signal")
			}
			encoded, err := json.Marshal(result.result)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(input, []byte(credential.token)) || bytes.Contains(encoded, []byte(credential.token)) ||
				result.err != nil && strings.Contains(result.err.Error(), credential.token) {
				t.Fatal("private token entered serialized input, result, or diagnostic")
			}
		})
	}
}

func TestGoalPolicyWithoutAuthorityHoldsBeforeLaunching(t *testing.T) {
	journal := goalJournalFixture(t)
	engine := &Engine{ctx: t.Context()}
	if engine.decideGoal(journal) {
		t.Fatal("goal without authority remained runnable")
	}
	if journal.goal.State != GoalHeld || !strings.Contains(journal.goal.Reason, "authority is unavailable") {
		t.Fatalf("missing authority did not hold the goal: state=%s", journal.goal.State)
	}
	last := journal.events[len(journal.events)-1]
	if last.Invocation == nil || last.Invocation.Outcome != "not_started" || !last.Invocation.StartedAt.IsZero() {
		t.Fatal("missing authority reached a policy process")
	}
}

func TestGoalPolicyCapabilityExpiryRejectsBeforeLaunch(t *testing.T) {
	engine, goal := goalCapabilityEngine(t)
	goal.Limits.Deadline = time.Now().Add(-time.Second)
	result, err := invokeGoalPolicy(engine.config.goalPolicyIssuer(), engine.Policies, engine.config.PolicyRaceExitDelay, t.Context(), goal, nil)
	if !errors.Is(err, context.DeadlineExceeded) || result.Outcome != "not_started" {
		t.Fatalf("expired goal launched a policy: %v", err)
	}
	issued, release, err := engine.config.Control.IssuePolicy(goal.Spec.Template.Workspace, goal.ID, time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := engine.config.Control.Authenticate(issued.Token); err == nil {
		t.Fatal("expired policy capability authenticated")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := engine.config.Control.Authenticate(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")); err == nil {
			t.Error("expired child capability passed the fixture boundary")
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer server.Close()
	goal.Policy.Args = []string{"-test.run=^TestGoalCapabilityPeer$", "--", "goal-capability-peer", "expired"}
	input, err := json.Marshal(GoalPolicyInput{Version: 1, CoreSocket: server.URL, Goal: goal})
	if err != nil {
		t.Fatal(err)
	}
	result, err = engine.Policies.InvokeWithCapability(t.Context(), goal.Policy, input, issued.Token, nil)
	if err != nil || result.Outcome != "exited" {
		t.Fatalf("child did not observe expired authority rejection: %v", err)
	}
}
