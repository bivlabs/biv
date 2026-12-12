package core

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

type graphJournalBackend struct {
	parentStarted chan struct{}
	childStarted  chan struct{}
	release       chan struct{}
	successors    atomic.Int32
}

func (b *graphJournalBackend) Complete(ctx context.Context, input provider.Input, _ func(string) error) (provider.Turn, error) {
	switch input.Messages[0].Content {
	case "parent":
		close(b.parentStarted)
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	case "a":
		close(b.childStarted)
		select {
		case <-b.release:
			return provider.Turn{Text: "done"}, nil
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	default:
		b.successors.Add(1)
		return provider.Turn{Text: "must not execute"}, nil
	}
}

func (*graphJournalBackend) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}
func (*graphJournalBackend) BeginOAuth(string) (provider.Login, error) {
	return provider.Login{}, provider.ErrInvalidInput
}
func (*graphJournalBackend) ExchangeOAuth(context.Context, provider.Login, string) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}
func (*graphJournalBackend) RefreshOAuth(context.Context, provider.Credential) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}

func TestGraphJournalFailureNeverLaunchesUnownedWork(t *testing.T) {
	for _, failure := range []string{"admission", "successor"} {
		t.Run(failure, func(t *testing.T) {
			backend := &graphJournalBackend{parentStarted: make(chan struct{}), childStarted: make(chan struct{}), release: make(chan struct{})}
			engine, err := newTestEngine(t, t.Context(), Config{Directory: t.TempDir(), Credentials: backend,
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
					t.Error(err)
				}
			})
			input, err := ParseRequest(Request{RequestID: "root", Provider: provider.OpenAI, Auth: provider.APIKey,
				Model: "fixture", Prompt: "parent", Mode: "plan", Workspace: t.TempDir(),
				MaxTurns: 2, MaxTokens: 64, Timeout: 10, MaxTasks: 2, TaskTurns: 2})
			if err != nil {
				t.Fatal(err)
			}
			parent, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			select {
			case <-backend.parentStarted:
			case <-ctx.Done():
				t.Fatal("parent did not reach fixture")
			}
			inputGraph := GraphRequest{RequestID: "failure", Nodes: []GraphNode{
				{Task: TaskRequest{RequestID: "a", Prompt: "a", MaxTurns: 1, MaxTokens: 64, Timeout: 10}},
				{Task: TaskRequest{RequestID: "b", Prompt: "b", MaxTurns: 1, MaxTokens: 64, Timeout: 10}, After: []string{"a"}},
			}}
			if failure == "admission" {
				engine.mu.Lock()
				err = engine.runs[parent.ID].journal.file.Close()
				engine.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
			receipt, err := engine.SubmitGraph(t.Context(), parent.ID, inputGraph)
			if failure == "admission" {
				if err == nil {
					t.Fatal("admission acknowledged an undurable graph")
				}
				for _, run := range engine.List() {
					if run.ParentRunID == parent.ID && run.State != Failed {
						t.Fatalf("unowned prepared child stayed live: %+v", run)
					}
					if run.ParentRunID == parent.ID && (run.Failure == nil || run.Failure.Category != "admission" ||
						run.Failure.Outcome != "not_started" || !run.Failure.RetrySafe || run.Failure.Effects != (RunEffects{}) ||
						!strings.Contains(run.Error, "closed")) {
						t.Fatalf("prepared child lost the original admission cause or claimed effects: %+v", run)
					}
				}
				select {
				case <-backend.childStarted:
					t.Fatal("child started before durable graph admission")
				default:
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				select {
				case <-backend.childStarted:
				case <-ctx.Done():
					t.Fatal("first child did not start")
				}
				id := receipt.Graph.Nodes[1].RunID
				engine.mu.Lock()
				err = engine.runs[id].journal.file.Close()
				engine.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				close(backend.release)
				for {
					run, changed, err := engine.Status(id)
					if err != nil {
						t.Fatal(err)
					}
					if run.State != Running {
						if run.State != Failed {
							t.Fatal(run)
						}
						break
					}
					select {
					case <-changed:
					case <-ctx.Done():
						t.Fatal("failed successor journal left live work")
					}
				}
			}
			if backend.successors.Load() != 0 {
				t.Fatal("unowned successor reached the provider")
			}
		})
	}
}
