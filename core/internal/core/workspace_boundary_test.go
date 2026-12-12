package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestAModelCannotReadTheEnginesDataFolderInItsWorkspace(t *testing.T) {
	home := t.TempDir()
	directory := filepath.Join(home, ".biv", "core")
	if err := os.MkdirAll(filepath.Join(directory, "control"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "control", "operator.root"), []byte("engine-marker"), 0o600); err != nil {
		t.Fatal(err)
	}
	arguments, err := json.Marshal(map[string]string{"path": ".biv/core/control/operator.root"})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	result := make(chan provider.Message, 1)
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "engine", Name: "read_file", Arguments: arguments}}}, nil
		}
		for _, message := range in.Messages {
			if message.ToolCallID == "engine" {
				result <- message
			}
		}
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	input.Workspace = home
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("the run stopped at the refusal: %s %s", final.State, final.Error)
	}
	if message := <-result; !message.IsError || !strings.Contains(message.Content, "protected path") || strings.Contains(message.Content, "engine-marker") {
		t.Fatalf("the model was told %+v", message)
	}
}

func TestSlashIsNoWorkspaceForModelWork(t *testing.T) {
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Control: goalFixtureAuthority(t), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	link := filepath.Join(t.TempDir(), "root")
	if err := os.Symlink("/", link); err != nil {
		t.Fatal(err)
	}
	for _, workspace := range []string{"/", link} {
		input := request(t)
		input.Workspace = workspace
		if _, err := engine.Submit(t.Context(), input); !errors.Is(err, core.ErrWorkspaceTooBroad) {
			t.Fatalf("a run was admitted in %s: %v", workspace, err)
		}
	}
	goal := request(t)
	goal.Workspace = "/"
	if _, err := engine.CreateGoal(t.Context(), goalSpec(t, engine, goal)); !errors.Is(err, core.ErrWorkspaceTooBroad) {
		t.Fatalf("a goal was admitted in /: %v", err)
	}
	follow := request(t)
	follow.Workspace, follow.SessionID = "/", "session"
	change := core.QueueChange{QueueKey: core.QueueKey{Workspace: "/", SessionID: "session"}, RequestID: "broad", Action: "add",
		AfterRunID: "head", Request: &follow}
	if _, err := engine.ChangeQueue(t.Context(), change); !errors.Is(err, core.ErrWorkspaceTooBroad) {
		t.Fatalf("a follow-up was queued in /: %v", err)
	}
}

func TestTheTokenFilesSetupDeliveredStayOutOfAModelsReach(t *testing.T) {
	home, directory := t.TempDir(), t.TempDir()
	folder := filepath.Join(home, ".biv", "settings")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	client, management := filepath.Join(folder, "client.json"), filepath.Join(folder, "management.json")
	for _, path := range []string{client, management} {
		if err := os.WriteFile(path, []byte("token-marker"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := core.RecordDeliveredTokens(directory, path); err != nil {
			t.Fatal(err)
		}
	}
	read, err := json.Marshal(map[string]string{"path": ".biv/settings/client.json"})
	if err != nil {
		t.Fatal(err)
	}
	cat, err := json.Marshal(map[string]any{"argv": []string{"/bin/cat", management}})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	results := make(chan provider.Message, 2)
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file", Arguments: read},
				{ID: "cat", Name: "run_command", Arguments: cat}}}, nil
		}
		for _, message := range in.Messages {
			if message.ToolCallID == "read" || message.ToolCallID == "cat" {
				results <- message
			}
		}
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	input.Workspace, input.AllowExec = home, true
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("the run stopped at a refusal: %s %s", final.State, final.Error)
	}
	for range 2 {
		message := <-results
		if !message.IsError || strings.Contains(message.Content, "token-marker") ||
			message.ToolCallID == "read" && !strings.Contains(message.Content, "protected path") ||
			message.ToolCallID == "cat" && !strings.Contains(message.Content, "blocked command: engine credentials") {
			t.Fatalf("the model was told %+v", message)
		}
	}
}
