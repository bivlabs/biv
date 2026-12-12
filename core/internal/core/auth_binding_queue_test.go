package core_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCredentialBindingFreezesQueuedInputAndItsRetry(t *testing.T) {
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprint(replace), func(t *testing.T) {
			entered := make(chan struct{})
			var calls atomic.Int32
			adapter := backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
				calls.Add(1)
				if input.Messages[len(input.Messages)-1].Content == "first" {
					close(entered)
					<-ctx.Done()
					return provider.Turn{}, ctx.Err()
				}
				return provider.Turn{Text: "queued result"}, nil
			}}
			engine, auth, _ := boundEngine(t, adapter)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			input := request(t)
			input.Prompt = "first"
			first, err := engine.Submit(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("first run did not reach the provider")
			}
			if err := engine.Cancel(first.ID); err != nil {
				t.Fatal(err)
			}
			select {
			case <-auth.released:
			case <-ctx.Done():
				t.Fatal("cancelled predecessor retained its credential lease")
			}
			if replace {
				state, err := auth.Status(ctx, provider.OpenAI, provider.APIKey)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := auth.Change(ctx, access.ChangeInput{RequestID: "replacement", Provider: provider.OpenAI, Mode: provider.APIKey,
					ExpectedRevision: state.Revision, Operation: access.Set,
					Credential: provider.Credential{Mode: provider.APIKey, AccessToken: "new-queued-account"}}); err != nil {
					t.Fatal(err)
				}
			}
			next := input
			next.RequestID, next.SessionID, next.Prompt = "queued", first.SessionID, "next"
			key := core.QueueKey{Workspace: input.Workspace, SessionID: first.SessionID}
			change := core.QueueChange{QueueKey: key, RequestID: "enqueue", Action: "add", AfterRunID: first.ID, Request: &next}
			added, err := engine.ChangeQueue(ctx, change)
			if err != nil || added.Change.Request.AuthBindingID != first.Request.AuthBindingID {
				t.Fatal("queue did not retain its session's binding", err)
			}
			retried, err := engine.ChangeQueue(ctx, change)
			if err != nil || retried.Revision != added.Revision || retried.Change.Request.AuthBindingID != first.Request.AuthBindingID {
				t.Fatal("queue retry changed its bound receipt", err)
			}
			view := waitQueue(t, engine, key, func(v core.QueueView) bool { return v.Policy.Paused && v.Hold != "" })
			if _, err := engine.ChangeQueue(ctx, core.QueueChange{QueueKey: key, RequestID: "resume",
				Action: "resume", AfterRunID: first.ID, ExpectedRevision: view.Revision}); err != nil {
				t.Fatal(err)
			}
			wantCalls := int32(2)
			view = waitQueue(t, engine, key, func(v core.QueueView) bool {
				if replace {
					return v.Policy.Paused && len(v.Items) == 1 && v.Items[0].State == "waiting" &&
						v.Items[0].RunID == "" && v.Items[0].Error == access.ErrBindingMismatch.Error()
				}
				return queueItemState(v, next.RequestID) == "completed"
			})
			if replace {
				wantCalls = 1
			}
			if calls.Load() != wantCalls || view.Items[0].Request.AuthBindingID != first.Request.AuthBindingID {
				t.Fatalf("queued work crossed account identity: calls=%d", calls.Load())
			}
		})
	}
}
