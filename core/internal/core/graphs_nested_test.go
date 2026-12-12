package core_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGraphRootWaitsForCancellingNodesAfterTheirParentFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rootRelease, ownerFailure := make(chan struct{}), make(chan struct{})
		cancelSeen, cleanup := make(chan struct{}), make(chan struct{})
		started := make(chan string, 1)
		finishCleanup := sync.OnceFunc(func() { close(cleanup) })
		defer finishCleanup()
		var roots atomic.Int32
		engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
			switch in.Messages[0].Content {
			case "work":
				if roots.Add(1) == 1 {
					select {
					case <-rootRelease:
					case <-ctx.Done():
						return provider.Turn{}, ctx.Err()
					}
					return provider.Turn{Text: "root-waiting"}, nil
				}
				return provider.Turn{Text: "done"}, nil
			case "owner":
				select {
				case <-ownerFailure:
					return provider.Turn{}, errors.New("owner failed")
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
			case "a":
				started <- "a"
				<-ctx.Done()
				close(cancelSeen)
				select {
				case <-cleanup:
				case <-time.After(5 * time.Second):
					return provider.Turn{}, errors.New("fixture cleanup was never released")
				}
				return provider.Turn{}, ctx.Err()
			}
			return provider.Turn{}, errors.New("queued node must not start")
		}}, core.ModelConcurrency{Total: 3, PerWorkspace: 3, PerAuthRoute: 3})
		input := request(t)
		input.MaxTasks, input.TaskTurns = 3, 6
		root, err := engine.Submit(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		task := graphNode("owner").Task
		task.AllowDelegate = true
		owner, err := engine.Delegate(t.Context(), root.ID, task)
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := engine.SubmitGraph(t.Context(), owner.ID, core.GraphRequest{
			RequestID: "nested", Nodes: []core.GraphNode{graphNode("a"), graphNode("b", "a")}})
		if err != nil {
			t.Fatal(err)
		}
		if got := graphStarted(t, started); got != "a" {
			t.Fatal(got)
		}
		close(rootRelease)
		runEvent(t, engine, root.ID, func(event core.Event) bool {
			return event.Message != nil && event.Message.Content == "root-waiting"
		})
		close(ownerFailure)
		select {
		case <-cancelSeen:
		case <-time.After(5 * time.Second):
			t.Fatal("owner failure did not cancel its graph")
		}
		synctest.Wait()
		current, _, _, err := engine.Snapshot(root.ID, 0)
		if err != nil || current.State != core.Running || roots.Load() != 1 {
			t.Fatalf("root advanced before graph descendants terminated: %+v calls=%d %v", current, roots.Load(), err)
		}
		finishCleanup()
		if final := completed(t, engine, root.ID); final.State != core.Completed {
			t.Fatal(final)
		}
		if view := graphTerminal(t, engine, receipt); view.State != core.GraphCancelled {
			t.Fatal(view)
		}
	})
}
