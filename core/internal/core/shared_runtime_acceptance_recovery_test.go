package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestSharedRuntimeAcceptanceToolFailureAndCrashRecoveryKeepHonestStates(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	broken, slow, healthy := request(t), request(t), request(t)
	broken.RequestID, broken.Prompt, broken.MaxTurns = "tool-failure", "forbidden-read", 1
	slow.RequestID, slow.Prompt = "interrupted", "held-generation"
	healthy.RequestID, healthy.Prompt = "healthy", "independent-progress"
	secret := "other-workspace-private-marker"
	target := filepath.Join(slow.Workspace, "private.txt")
	if err := os.WriteFile(target, []byte(secret), 0600); err != nil {
		t.Fatal(err)
	}
	arguments, err := json.Marshal(map[string]string{"path": target})
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	adapter := backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
		switch input.Messages[len(input.Messages)-1].Content {
		case slow.Prompt:
			close(entered)
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		case broken.Prompt:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "cross-workspace", Name: "read_file", Arguments: arguments}}}, nil
		case healthy.Prompt:
			return provider.Turn{Text: "unrelated progress"}, nil
		default:
			return provider.Turn{}, errors.New("unexpected generation or replay")
		}
	}}
	directory := t.TempDir()
	engine, err := newTestEngine(t, ctx, core.Config{Directory: directory, Credentials: credentials{},
		Backends:         map[provider.Name]provider.Backend{provider.OpenAI: adapter},
		ModelConcurrency: core.ModelConcurrency{Total: 2, PerWorkspace: 1, PerAuthRoute: 2}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if engine != nil {
			if err := engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	slowRun, err := engine.Submit(ctx, slow)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("unrelated held generation did not start", ctx.Err())
	}
	brokenRun, err := engine.Submit(ctx, broken)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, brokenRun.ID); final.State != core.Failed || final.Error != core.ErrTurnLimit.Error() {
		t.Fatal("failed tool turn was mislabeled as success", final)
	}
	_, events, _, err := engine.Snapshot(brokenRun.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range events {
		if event.Message != nil && event.Message.Role == provider.ToolRole && event.Message.ToolCallID == "cross-workspace" {
			found = true
			if !event.Message.IsError || strings.Contains(event.Message.Content, secret) {
				t.Fatal("failed tool read leaked another workspace or lost its error", event.Message)
			}
		}
	}
	if !found {
		t.Fatal("tool failure was not durably recorded")
	}
	healthyRun, err := engine.Submit(ctx, healthy)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, healthyRun.ID); final.State != core.Completed {
		t.Fatal("tool failure blocked unrelated progress", final)
	}
	if active, _, err := engine.Status(slowRun.ID); err != nil || active.State != core.Running {
		t.Fatal("tool failure terminated another active session", active, err)
	}
	if brokenRun.SessionID == slowRun.SessionID || brokenRun.SessionID == healthyRun.SessionID ||
		slowRun.SessionID == healthyRun.SessionID {
		t.Fatal("fixture sessions were not independent")
	}
	recoveryDirectory := t.TempDir()
	if err := os.Mkdir(filepath.Join(recoveryDirectory, "runs"), 0700); err != nil {
		t.Fatal(err)
	}
	originals := make(map[core.RunID][]byte)
	for _, run := range []core.Run{brokenRun, slowRun, healthyRun} {
		raw, err := os.ReadFile(filepath.Join(directory, "runs", string(run.ID)+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		originals[run.ID] = raw
		if err := os.WriteFile(filepath.Join(recoveryDirectory, "runs", string(run.ID)+".jsonl"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	var recoveredCalls atomic.Int32
	recovered, err := newTestEngine(t, ctx, core.Config{Directory: recoveryDirectory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
			recoveredCalls.Add(1)
			if input.Messages[len(input.Messages)-1].Content != "new-work-after-restart" {
				return provider.Turn{}, errors.New("restart replayed an old operation")
			}
			return provider.Turn{Text: "new work completed"}, nil
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := recovered.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, test := range []struct {
		run   core.Run
		input core.Request
		state core.State
	}{{brokenRun, broken, core.Failed}, {slowRun, slow, core.Interrupted}, {healthyRun, healthy, core.Completed}} {
		actual, _, err := recovered.Status(test.run.ID)
		if err != nil || actual.State != test.state || actual.SessionID != test.run.SessionID ||
			actual.Request.Workspace != test.input.Workspace {
			t.Fatal("restart changed a terminal outcome or session ownership", actual, err)
		}
		replayed, err := recovered.Submit(ctx, test.input)
		if err != nil || replayed.ID != test.run.ID || replayed.State != test.state {
			t.Fatal("receipt replay restarted or relabeled recorded work", replayed, err)
		}
		raw, err := os.ReadFile(filepath.Join(recoveryDirectory, "runs", string(test.run.ID)+".jsonl"))
		if err != nil || !bytes.HasPrefix(raw, originals[test.run.ID]) ||
			test.state != core.Interrupted && !bytes.Equal(raw, originals[test.run.ID]) {
			t.Fatal("restart rewrote existing journal bytes", err)
		}
	}
	if recoveredCalls.Load() != 0 {
		t.Fatal("restart made an unrequested provider call")
	}
	next := healthy
	next.RequestID, next.Prompt = "fresh-after-restart", "new-work-after-restart"
	fresh, err := recovered.Submit(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, recovered, fresh.ID); final.State != core.Completed || recoveredCalls.Load() != 1 {
		t.Fatal("independent new work could not progress after restart", final)
	}
	for id, expected := range map[core.RunID]core.State{brokenRun.ID: core.Failed, slowRun.ID: core.Interrupted} {
		if actual, _, err := recovered.Status(id); err != nil || actual.State != expected {
			t.Fatal("unrelated progress rewrote failed or interrupted history", actual, err)
		}
	}
}
