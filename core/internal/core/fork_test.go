package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestForkPinsLiveHistoryAcrossContinuationRestartAndNestedFork(t *testing.T) {
	for _, name := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		t.Run(string(name), func(t *testing.T) {
			input := request(t)
			input.Provider, input.Prompt, input.MaxTurns = name, "earlier", 4
			input.AllowWrite, input.AllowExec, input.ApprovalPolicy = true, true, "ask"
			input.Instructions = "source-policy-marker"
			input.Reasoning.Effort = "low"
			native := &provider.NativeState{Provider: name, Blocks: []json.RawMessage{
				json.RawMessage(`{"type":"opaque","signature":"kept","unknown":{"nested":[1,2]}}`),
			}}
			started, release := make(chan struct{}), make(chan struct{})
			captured := make(chan provider.Input, 32)
			var calls atomic.Int32
			adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
				calls.Add(1)
				captured <- in
				last := in.Messages[len(in.Messages)-1].Content
				if last == "source" {
					close(started)
					select {
					case <-release:
					case <-ctx.Done():
						return provider.Turn{}, ctx.Err()
					}
				}
				return provider.Turn{Text: "answer-" + last, Native: native}, nil
			}}
			directory := t.TempDir()
			config := core.Config{Directory: directory, Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{name: adapter}}
			engine, err := newTestEngine(t, t.Context(), config)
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
			earlier := submitForkRun(t, engine, input)
			input.RequestID, input.SessionID, input.Prompt = "source", earlier.SessionID, "source"
			source, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("source did not enter model boundary")
			}
			cut, err := engine.Steer(t.Context(), source.ID, core.Instruction{RequestID: "before", Text: "queued-before"})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(directory, "runs", string(source.ID)+".jsonl")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			branchRequest := input
			branchRequest.RequestID, branchRequest.SessionID, branchRequest.Prompt = "branch", "", "branch"
			branchRequest.Fork = &core.ForkReference{RunID: source.ID, Sequence: cut.Sequence}
			branchRequest.AllowWrite, branchRequest.AllowExec, branchRequest.ApprovalPolicy = false, false, "granted"
			branchRequest.Instructions = "branch-policy-marker"
			branchRequest.Reasoning.Effort = "high"
			branch := submitForkRun(t, engine, branchRequest)
			if branch.SessionID == source.SessionID || branch.SessionIndex != 1 || !reflect.DeepEqual(branch.Request.Fork, branchRequest.Fork) {
				t.Fatalf("branch identity or persisted reference: %+v", branch)
			}
			base := []string{"earlier", "answer-earlier", "source", "queued-before"}
			got := forkInput(t, captured, "branch")
			if got.Reasoning != branchRequest.Reasoning || branch.Request.Reasoning != branchRequest.Reasoning {
				t.Fatal("branch did not retain its explicit reasoning settings")
			}
			observation := runEvent(t, engine, branch.ID, func(event core.Event) bool {
				return event.ModelRequest != nil
			})
			if observation.ModelRequest.Reasoning != branchRequest.Reasoning {
				t.Fatal("model request observation lost reasoning settings")
			}
			assertForkMessages(t, got, append(append([]string(nil), base...), "branch"))
			if !reflect.DeepEqual(got.Messages[1].Native, native) {
				t.Fatal("native payload was changed")
			}
			if strings.Contains(got.System, input.Instructions) || !strings.Contains(got.System, branchRequest.Instructions) {
				t.Fatal("branch did not use its own instructions")
			}
			for _, tool := range got.Tools {
				if tool.Name == "write_file" || tool.Name == "run_command" {
					t.Fatal("source permissions leaked into branch")
				}
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("fork modified live source journal: %v", err)
			}
			if _, err := engine.Steer(t.Context(), source.ID, core.Instruction{RequestID: "after", Text: "queued-after"}); err != nil {
				t.Fatal(err)
			}
			close(release)
			if final := completed(t, engine, source.ID); final.State != core.Completed {
				t.Fatal(final)
			}
			input.RequestID, input.Prompt = "source-future", "source-future"
			submitForkRun(t, engine, input)
			count := calls.Load()
			retry, err := engine.Submit(t.Context(), branchRequest)
			if err != nil || retry.ID != branch.ID || calls.Load() != count {
				t.Fatalf("advancing source broke idempotency: %+v %v", retry, err)
			}
			next := branchRequest
			next.RequestID, next.SessionID, next.Prompt, next.Fork = "continued", branch.SessionID, "continued", nil
			continued := submitForkRun(t, engine, next)
			base = append(base, "branch", "answer-branch")
			assertForkMessages(t, forkInput(t, captured, "continued"), append(append([]string(nil), base...), "continued"))
			pin := runEvent(t, engine, continued.ID, func(event core.Event) bool {
				return event.Message != nil && event.Message.Role == provider.User
			})
			grand := branchRequest
			grand.RequestID, grand.Prompt = "grand", "grand"
			grand.Fork = &core.ForkReference{RunID: continued.ID, Sequence: pin.Sequence}
			submitForkRun(t, engine, grand)
			assertForkMessages(t, forkInput(t, captured, "grand"), append(append([]string(nil), base...), "continued", "grand"))
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
			engine = nil
			engine, err = newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			next.RequestID, next.Prompt = "restarted", "restarted"
			submitForkRun(t, engine, next)
			got = forkInput(t, captured, "restarted")
			if got.Reasoning != next.Reasoning {
				t.Fatal("restart lost explicit reasoning settings")
			}
			assertForkMessages(t, got, append(base, "continued", "answer-continued", "restarted"))
			if !reflect.DeepEqual(got.Messages[1].Native, native) {
				t.Fatal("restart lost native payload")
			}
			count = calls.Load()
			retry, err = engine.Submit(t.Context(), branchRequest)
			if err != nil || retry.ID != branch.ID || calls.Load() != count {
				t.Fatalf("restart broke fork idempotency: %+v %v", retry, err)
			}
		})
	}
}

func submitForkRun(t *testing.T, engine *core.Engine, request core.Request) core.Run {
	t.Helper()
	run, err := engine.Submit(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	run = completed(t, engine, run.ID)
	if run.State != core.Completed {
		t.Fatalf("run failed: %+v", run)
	}
	return run
}

func forkInput(t *testing.T, captured <-chan provider.Input, prompt string) provider.Input {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		select {
		case input := <-captured:
			if input.Messages[len(input.Messages)-1].Content == prompt {
				return input
			}
		case <-ctx.Done():
			t.Fatalf("no model input for %q", prompt)
		}
	}
}

func assertForkMessages(t *testing.T, input provider.Input, want []string) {
	t.Helper()
	var got []string
	for _, message := range input.Messages {
		if strings.HasPrefix(message.Content, "\n\nCanonical input sources") {
			continue
		}
		got = append(got, message.Content)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("history: got %q, want %q", got, want)
	}
}
