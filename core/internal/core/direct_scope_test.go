package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestOrdinaryChildWriteScopesNeedNoGraphAndKeepWriterSerialization(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var announce sync.Once
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "parent" {
			announce.Do(func() { close(started) })
			select {
			case <-release:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			return provider.Turn{Text: "Child results observed."}, nil
		}
		if len(in.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "outside", Name: "write_file", Arguments: json.RawMessage(`{"path":"outside.txt","content":"must not exist"}`)},
				{ID: "inside", Name: "write_file", Arguments: json.RawMessage(`{"path":"allowed.txt","content":"bounded change"}`)},
			}}, nil
		}
		var outside, inside bool
		for _, message := range in.Messages {
			if message.ToolCallID == "outside" {
				outside = message.IsError
			}
			if message.ToolCallID == "inside" {
				inside = !message.IsError
			}
		}
		if !outside || !inside {
			return provider.Turn{}, errors.New("child scope did not bind native writes")
		}
		return provider.Turn{Text: "The allowed file changed."}, nil
	}})
	input := request(t)
	input.Mode, input.AllowWrite, input.Prompt = "work", true, "parent"
	input.MaxTasks, input.TaskTurns = 4, 8
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("parent did not start")
	}
	task := core.TaskRequest{RequestID: "child", Prompt: "child", Mode: "work",
		AllowWrite: true, WriteScope: []string{"allowed.txt", "allowed.txt"}, MaxTurns: 2, Timeout: 5}
	child, err := engine.Delegate(t.Context(), parent.ID, task)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, child.ID); final.State != core.Completed || len(final.TaskRequest.WriteScope) != 1 {
		t.Fatalf("scoped direct child failed: %+v", final)
	}
	if got, err := os.ReadFile(filepath.Join(input.Workspace, "allowed.txt")); err != nil || string(got) != "bounded change" {
		t.Fatalf("permitted target: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(input.Workspace, "outside.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("child escaped write scope: %v", err)
	}
	first, second := task, task
	first.RequestID, first.WriteScope = "first", []string{"first.txt"}
	second.RequestID, second.WriteScope = "second", []string{"second.txt"}
	if _, err := engine.DelegateTeam(t.Context(), parent.ID, core.TeamRequest{RequestID: "writers", Tasks: []core.TaskRequest{first, second}}); err == nil || !strings.Contains(err.Error(), "sequentially") {
		t.Fatalf("ordinary scope enabled implicit parallel writers: %v", err)
	}
	invalid := task
	invalid.RequestID, invalid.AllowDelegate = "delegating", true
	if _, err := engine.Delegate(t.Context(), parent.ID, invalid); err == nil {
		t.Fatal("write-scoped child could delegate outside its scope")
	}
	close(release)
	if final := completed(t, engine, parent.ID); final.State != core.Completed {
		t.Fatalf("parent did not settle existing child results: %+v", final)
	}
}
