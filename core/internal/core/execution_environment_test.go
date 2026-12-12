package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func pathCommand(t *testing.T, directory, name, text string) {
	t.Helper()
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, name), []byte("#!/bin/sh\nprintf '"+text+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

func assertPathCommand(t *testing.T, engine *core.Engine, run core.Run, path, output string) core.Run {
	t.Helper()
	final := completed(t, engine, run.ID)
	if final.State != core.Completed || final.ExecutionPath == nil || *final.ExecutionPath != path {
		t.Fatalf("run lost its execution snapshot: %+v", final)
	}
	for _, event := range runEvents(t, engine, run.ID) {
		if event.Message != nil && event.Message.Role == provider.ToolRole {
			var result struct {
				ExitCode *int   `json:"exit_code"`
				Output   string `json:"output"`
			}
			if err := json.Unmarshal([]byte(event.Message.Content), &result); err != nil ||
				result.ExitCode == nil || *result.ExitCode != 0 || result.Output != output {
				t.Fatalf("wrong command executed: %s", event.Message.Content)
			}
			return final
		}
	}
	t.Fatal("run did not execute its command")
	return final
}

func TestRunPathSnapshotsSurviveCallersContinuationForkAndRestart(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	pathCommand(t, a, "cloudflared", "caller-a")
	pathCommand(t, b, "cloudflared", "caller-b")
	t.Setenv("PATH", a)
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[len(in.Messages)-1].Role == provider.ToolRole {
			return provider.Turn{Text: "done"}, nil
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "probe", Name: "run_command",
			Arguments: json.RawMessage(`{"argv":["cloudflared"]}`)}}}, nil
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
	input.AllowExec = true
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	other := input
	other.RequestID, other.ExecutionPath = "other-caller", &b
	second, err := engine.Submit(t.Context(), other)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", b)
	first = assertPathCommand(t, engine, first, a, "caller-a")
	assertPathCommand(t, engine, second, b, "caller-b")
	if first.Request.ExecutionPath != nil {
		t.Fatal("fallback changed the original request identity")
	}
	*second.ExecutionPath, *second.Request.ExecutionPath = "mutated", "mutated"
	saved, _, err := engine.Status(second.ID)
	if err != nil || saved.ExecutionPath == nil || *saved.ExecutionPath != b ||
		saved.Request.ExecutionPath == nil || *saved.Request.ExecutionPath != b || *other.ExecutionPath != b {
		t.Fatalf("public snapshots shared owned pointers: %+v %v", saved, err)
	}
	again, err := engine.Submit(t.Context(), input)
	if err != nil || again.ID != first.ID || *again.ExecutionPath != a {
		t.Fatalf("retry recaptured runtime PATH: %+v %v", again, err)
	}
	next := input
	next.RequestID, next.SessionID = "follow", first.SessionID
	follow, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	assertPathCommand(t, engine, follow, a, "caller-a")
	branch := input
	branch.RequestID, branch.Fork = "branch", &core.ForkReference{RunID: first.ID, Sequence: first.Sequence}
	fork, err := engine.Submit(t.Context(), branch)
	if err != nil {
		t.Fatal(err)
	}
	assertPathCommand(t, engine, fork, a, "caller-a")
	branch.RequestID, branch.ExecutionPath = "changed-branch", &b
	if _, err := engine.Submit(t.Context(), branch); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("fork overrode the source path: %v", err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	again, err = engine.Submit(t.Context(), input)
	if err != nil || again.ID != first.ID || *again.ExecutionPath != a || again.Request.ExecutionPath != nil {
		t.Fatalf("restart changed retry identity: %+v %v", again, err)
	}
	next.RequestID = "after-restart"
	follow, err = engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	assertPathCommand(t, engine, follow, a, "caller-a")
	pathCommand(t, filepath.Join(input.Workspace, ".venv", "bin"), "cloudflared", "project")
	next.RequestID = "new-install"
	follow, err = engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	assertPathCommand(t, engine, follow, a, "project")
}

func TestExecutionPathValidationOwnershipAndExplicitEmpty(t *testing.T) {
	input := request(t)
	path := "relative::/usr/bin"
	input.ExecutionPath = &path
	parsed, err := core.ParseRequest(input)
	if err != nil {
		t.Fatal(err)
	}
	path = "changed"
	if parsed.ExecutionPath == nil || *parsed.ExecutionPath != "relative::/usr/bin" {
		t.Fatal("ParseRequest retained caller-owned storage")
	}
	for _, value := range []string{"bad\x00path", "bad\npath", "bad\rpath", strings.Repeat("x", (32<<10)+1)} {
		input.ExecutionPath = &value
		if _, err := core.ParseRequest(input); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("invalid execution path accepted: %v", err)
		}
	}
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}})
	empty := ""
	input.ExecutionPath = &empty
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, run.ID)
	if run.ExecutionPath == nil || *run.ExecutionPath != "" || run.Request.ExecutionPath == nil {
		t.Fatalf("explicit empty path became fallback: %+v", run)
	}
	input.ExecutionPath = nil
	if _, err := engine.Submit(t.Context(), input); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("omission and empty were the same request: %v", err)
	}
}

func TestLegacyRunsRemainReadableWithoutInventedEnvironmentHistory(t *testing.T) {
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{
			func(context.Context, provider.Input) (provider.Turn, error) {
				return provider.Turn{Text: "done"}, nil
			},
		}}}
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
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, run.ID)
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(config.Directory, "runs", string(run.ID)+".jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var legacy bytes.Buffer
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var event map[string]json.RawMessage
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal(err)
		}
		if raw, ok := event["run"]; ok {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			delete(fields, "execution_path")
			event["run"], _ = json.Marshal(fields)
		}
		line, err = json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		legacy.Write(line)
		legacy.WriteByte('\n')
	}
	if err := os.WriteFile(path, legacy.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	t.Setenv("PATH", base)
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	again, err := engine.Submit(t.Context(), input)
	if err != nil || again.ID != run.ID || again.ExecutionPath != nil {
		t.Fatalf("legacy retry invented an environment snapshot: %+v %v", again, err)
	}
	input.RequestID, input.SessionID = "new-turn", run.SessionID
	next, err := engine.Submit(t.Context(), input)
	if err != nil || next.ExecutionPath == nil || *next.ExecutionPath != base {
		t.Fatalf("new turn did not select a current snapshot: %+v %v", next, err)
	}
	completed(t, engine, next.ID)
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, legacy.Bytes()) {
		t.Fatalf("legacy journal was rewritten: %v", err)
	}
}
