package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCredentialBindingProtectsRunningWorkAndHistoricalContinuations(t *testing.T) {
	release, entered := make(chan struct{}), make(chan provider.Credential, 2)
	adapter := backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
		entered <- input.Credential
		select {
		case <-release:
			return provider.Turn{Text: "done"}, nil
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}}
	engine, auth, _ := boundEngine(t, adapter)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	before, err := auth.Status(ctx, provider.OpenAI, provider.APIKey)
	if err != nil {
		t.Fatal(err)
	}
	input := request(t)
	run, err := engine.Submit(ctx, input)
	if err != nil || run.Request.AuthBindingID == "" || run.Request.AuthBindingID != before.BindingID {
		t.Fatal("admission did not bind the configured account", err)
	}
	select {
	case credential := <-entered:
		if credential.BindingID != run.Request.AuthBindingID {
			t.Fatal("provider request escaped the admitted binding")
		}
	case <-ctx.Done():
		t.Fatal("bound run did not reach the provider")
	}
	change := access.ChangeInput{RequestID: "replace-account", Provider: provider.OpenAI, Mode: provider.APIKey,
		ExpectedRevision: before.Revision, Operation: access.Set,
		Credential: provider.Credential{Mode: provider.APIKey, AccessToken: "fixture-after"}}
	if _, err := auth.Change(ctx, change); !errors.Is(err, access.ErrInUse) {
		t.Fatalf("active execution allowed account replacement: %v", err)
	}
	close(release)
	select {
	case <-auth.released:
	case <-ctx.Done():
		t.Fatal("completed run retained its credential lease")
	}
	terminal := completed(t, engine, run.ID)
	after, err := auth.Change(ctx, change)
	if err != nil || after.Snapshot.BindingID == before.BindingID {
		t.Fatal("completed execution did not release replacement authority", err)
	}
	retry, err := engine.Submit(ctx, input)
	if err != nil || retry.ID != run.ID || retry.Request.AuthBindingID != before.BindingID {
		t.Fatal("old request retry changed its receipt after replacement", err)
	}
	continuation := input
	continuation.RequestID, continuation.SessionID = "continue", run.SessionID
	if _, err := engine.Submit(ctx, continuation); !errors.Is(err, access.ErrBindingMismatch) {
		t.Fatalf("session silently changed account: %v", err)
	}
	fork := input
	fork.RequestID = "fork"
	fork.Fork = &core.ForkReference{RunID: run.ID, Sequence: terminal.Sequence}
	if _, err := engine.Submit(ctx, fork); !errors.Is(err, access.ErrBindingMismatch) {
		t.Fatalf("native fork silently changed account: %v", err)
	}
	for _, allowed := range []core.Request{continuation, fork} {
		allowed.RequestID, allowed.AllowRouteChange = allowed.RequestID+"-allowed", true
		moved, err := engine.Submit(ctx, allowed)
		if err != nil || moved.Request.AuthBindingID != after.Snapshot.BindingID ||
			(allowed.Fork == nil) != (moved.SessionID == run.SessionID) {
			t.Fatal("an allowed account change did not continue under the new account", err)
		}
		select {
		case credential := <-entered:
			if credential.BindingID != after.Snapshot.BindingID {
				t.Fatal("continued work did not use the replaced account")
			}
		case <-ctx.Done():
			t.Fatal("continued work did not reach the provider")
		}
		if final := completed(t, engine, moved.ID); final.State != core.Completed {
			t.Fatal("continued work failed", final.Error)
		}
		_, events, _, err := engine.Snapshot(moved.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		recorded := false
		for _, event := range events {
			recorded = recorded || event.RouteChange != nil && event.RouteChange.AccountChanged
		}
		if !recorded {
			t.Fatal("the account change was not recorded in the run")
		}
	}
	input.RequestID = "independent"
	next, err := engine.Submit(ctx, input)
	if err != nil || next.Request.AuthBindingID != after.Snapshot.BindingID {
		t.Fatal("independent session did not select the new explicit binding", err)
	}
	if final := completed(t, engine, next.ID); final.State != core.Completed {
		t.Fatal("independent run failed", final.Error)
	}
	data, err := json.Marshal(engine.List())
	if err != nil || strings.Contains(string(data), "fixture-before") || strings.Contains(string(data), "fixture-after") {
		t.Fatal("public binding receipts exposed credential bytes", err)
	}
}

func TestCredentialLeaseIsReleasedWhenAdmissionCannotPersist(t *testing.T) {
	engine, auth, directory := boundEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		t.Error("failed admission invoked a provider")
		return provider.Turn{}, nil
	}})
	path := filepath.Join(directory, "runs")
	if err := os.Chmod(path, 0500); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chmod(path, 0700); err != nil {
			t.Error(err)
		}
	}()
	if _, err := engine.Submit(t.Context(), request(t)); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("fixture did not fail at durable admission: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-auth.released:
	case <-ctx.Done():
		t.Fatal("failed admission retained credential use")
	}
	state, err := auth.Status(ctx, provider.OpenAI, provider.APIKey)
	if err != nil {
		t.Fatal(err)
	}
	_, err = auth.Change(ctx, access.ChangeInput{RequestID: "logout", Provider: provider.OpenAI, Mode: provider.APIKey,
		ExpectedRevision: state.Revision, Operation: access.Delete})
	if err != nil {
		t.Fatal("unstarted work blocked logout", err)
	}
}
