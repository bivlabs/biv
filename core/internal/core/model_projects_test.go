package core_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type heldModelCall struct {
	prompt  string
	release chan struct{}
}

func nextModelCall(t *testing.T, ctx context.Context, started <-chan heldModelCall) heldModelCall {
	t.Helper()
	select {
	case call := <-started:
		return call
	case <-ctx.Done():
		t.Fatal("scheduled provider call did not start", ctx.Err())
		return heldModelCall{}
	}
}

func TestModelSchedulingOneTwoFourProjectsProgressBesideSlowWork(t *testing.T) {
	for _, projects := range []int{1, 2, 4} {
		t.Run(fmt.Sprint(projects), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			started := make(chan heldModelCall, 8)
			adapter := backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
				call := heldModelCall{prompt: input.Messages[len(input.Messages)-1].Content, release: make(chan struct{})}
				started <- call
				select {
				case <-call.release:
					return provider.Turn{Text: "done"}, nil
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
			}}
			engine, err := newTestEngine(t, ctx, core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends:         map[provider.Name]provider.Backend{provider.OpenAI: adapter},
				ModelConcurrency: core.ModelConcurrency{Total: 2, PerWorkspace: 1, PerAuthRoute: 2}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			var runs []core.Run
			var slow heldModelCall
			var early []heldModelCall
			for project := 0; project < projects; project++ {
				input := request(t)
				for item := 0; item < 2; item++ {
					input.RequestID = fmt.Sprintf("project-%d-item-%d", project, item)
					input.Prompt = input.RequestID
					run, err := engine.Submit(ctx, input)
					if err != nil {
						t.Fatal(err)
					}
					runs = append(runs, run)
					switch {
					case item == 1:
					case project == 0:
						slow = nextModelCall(t, ctx, started)
					case project == 1:
						early = append(early, nextModelCall(t, ctx, started))
					default:
						if err := modelWaitEvent(ctx, engine, run.ID); err != nil {
							t.Fatal(err)
						}
					}
					if item == 1 {
						if err := modelWaitEvent(ctx, engine, run.ID); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			seen := map[string]bool{slow.prompt: true}
			for range 2 * (projects - 1) {
				var call heldModelCall
				if len(early) > 0 {
					call, early = early[0], early[1:]
				} else {
					call = nextModelCall(t, ctx, started)
				}
				if call.prompt == "project-0-item-1" || seen[call.prompt] {
					t.Fatal("slow workspace exceeded its cap or a call was duplicated", call.prompt)
				}
				seen[call.prompt] = true
				if snapshot := engine.ModelScheduling(""); len(snapshot.Active) > 2 {
					t.Fatal("global model limit was exceeded")
				}
				close(call.release)
			}
			close(slow.release)
			last := nextModelCall(t, ctx, started)
			if last.prompt != "project-0-item-1" {
				t.Fatal("the slow project's waiting work was lost", last.prompt)
			}
			close(last.release)
			for _, run := range runs {
				if final := completed(t, engine, run.ID); final.State != core.Completed {
					t.Fatalf("project did not complete: %s %s", final.State, final.Error)
				}
			}
			snapshot := engine.ModelScheduling("")
			if len(snapshot.Active)+len(snapshot.Waiting) != 0 {
				t.Fatal("completed calls retained scheduling capacity")
			}
		})
	}
}

func TestModelSchedulingDeadlineExpiresBeforeProviderAttempt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan heldModelCall, 2)
	adapter := backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
		call := heldModelCall{prompt: input.Messages[len(input.Messages)-1].Content, release: make(chan struct{})}
		started <- call
		select {
		case <-call.release:
			return provider.Turn{Text: "done"}, nil
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}}
	engine, err := newTestEngine(t, ctx, core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends:         map[provider.Name]provider.Backend{provider.OpenAI: adapter},
		ModelConcurrency: core.ModelConcurrency{Total: 1}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	if _, err := engine.Submit(ctx, input); err != nil {
		t.Fatal(err)
	}
	first := nextModelCall(t, ctx, started)
	input.RequestID, input.Timeout = "expires-in-queue", 1
	run, err := engine.Submit(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := modelWaitEvent(ctx, engine, run.ID); err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Failed {
		t.Fatalf("deadline did not end queued work: %+v", final)
	}
	select {
	case <-started:
		t.Fatal("deadline-expired work invoked the provider")
	default:
	}
	if snapshot := engine.ModelScheduling(input.Workspace); len(snapshot.Waiting) != 0 {
		t.Fatal("expired waiter stayed in the queue")
	}
	close(first.release)
}
