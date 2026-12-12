package memory_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestScopedCASReceiptsRetractionAndRestart(t *testing.T) {
	memory.WithSQLLog(t, checkScopedCASReceiptsRetractionAndRestart)
}

func checkScopedCASReceiptsRetractionAndRestart(t *testing.T, backend *memory.TestLog) {
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	store, err := backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	operator := memory.Origin{Kind: "operator"}
	create := memory.Change{Key: memory.Key{Scope: "user", ID: "preference"}, RequestID: "create", Content: "first"}
	first, err := store.Apply(t.Context(), create, operator)
	if err != nil || first.Revision != 1 {
		t.Fatalf("create: %+v %v", first, err)
	}
	local := create
	local.Scope, local.Workspace, local.RequestID, local.Content = "workspace", t.TempDir(), "workspace", "local-only"
	if _, err := store.Apply(t.Context(), local, operator); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	results := make(chan error, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, id := range []string{"a", "b"} {
		go func(id string) {
			<-gate
			update := create
			update.ExpectedRevision, update.RequestID, update.Content = first.Revision, id, id
			_, err := store.Apply(ctx, update, operator)
			results <- err
		}(id)
	}
	close(gate)
	success, conflicts := 0, 0
	for range 2 {
		select {
		case err := <-results:
			switch {
			case err == nil:
				success++
			case errors.Is(err, memory.ErrConflict):
				conflicts++
			default:
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("CAS operations did not return")
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatalf("CAS was not atomic: success=%d conflicts=%d", success, conflicts)
	}
	current, err := store.Get(create.Key)
	if err != nil {
		t.Fatal(err)
	}
	retract := memory.Change{Key: create.Key, RequestID: "retract", ExpectedRevision: current.Revision, Retract: true}
	tombstone, err := store.Apply(t.Context(), retract, operator)
	if err != nil || !tombstone.Retracted {
		t.Fatalf("retraction: %+v %v", tombstone, err)
	}
	if repeated, err := store.Apply(t.Context(), create, operator); err != nil || repeated != first {
		t.Fatalf("lost original receipt after update: %+v %v", repeated, err)
	}
	changed := create
	changed.Content = "changed-id"
	if _, err := store.Apply(t.Context(), changed, operator); !errors.Is(err, memory.ErrConflict) {
		t.Fatal("changed request ID was accepted", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(create.Key); err != nil || got != tombstone {
		t.Fatalf("restart changed tombstone: %+v %v", got, err)
	}
	if history, err := store.History(create.Key); err != nil || len(history) != 3 {
		t.Fatalf("revision history: %+v %v", history, err)
	}
	for _, check := range []struct {
		query memory.Query
		count int
	}{
		{memory.Query{Scope: "user"}, 0},
		{memory.Query{Scope: "user", IncludeRetracted: true}, 1},
		{memory.Query{Scope: "workspace", Workspace: local.Workspace, Text: "LOCAL"}, 1},
		{memory.Query{Scope: "workspace", Workspace: t.TempDir()}, 0},
		{memory.Query{Scope: "all", Workspace: local.Workspace}, 1},
	} {
		snapshot, err := store.Search(check.query)
		if err != nil || len(snapshot.Entries) != check.count || snapshot.Revision != tombstone.Revision {
			t.Fatalf("scope/search mismatch: %+v %v", snapshot, err)
		}
	}
	if repeated, err := store.Apply(t.Context(), create, operator); err != nil || repeated != first {
		t.Fatalf("restart lost idempotency: %+v %v", repeated, err)
	}
}

func TestMemoryBoundariesAndAgentReceiptIdentity(t *testing.T) {
	memory.WithSQLLog(t, checkMemoryBoundariesAndAgentReceiptIdentity)
}

func checkMemoryBoundariesAndAgentReceiptIdentity(t *testing.T, backend *memory.TestLog) {
	store, err := backend.Open(t, filepath.Join(t.TempDir(), "memory.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	change := memory.Change{Key: memory.Key{Scope: "user", ID: "note"}, RequestID: "same", Content: "data"}
	agent := memory.Origin{Kind: "agent", RunID: "run-a", ToolCallID: "call-a"}
	first, err := store.Apply(t.Context(), change, agent)
	if err != nil {
		t.Fatal(err)
	}
	agent.ToolCallID = "retry-call"
	if again, err := store.Apply(t.Context(), change, agent); err != nil || again != first {
		t.Fatalf("same run retransmission lost original attribution: %+v %v", again, err)
	}
	other := change
	other.ID = "another"
	if _, err := store.Apply(t.Context(), other, memory.Origin{Kind: "operator"}); err != nil {
		t.Fatal("operator and agent request namespaces collided", err)
	}
	for _, invalid := range []memory.Change{
		{Key: memory.Key{Scope: "all", Workspace: t.TempDir(), ID: "note"}, RequestID: "x", Content: "x"},
		{Key: memory.Key{Scope: "workspace", Workspace: "relative", ID: "note"}, RequestID: "x", Content: "x"},
		{Key: memory.Key{Scope: "user", ID: "../note"}, RequestID: "x", Content: "x"},
		{Key: change.Key, RequestID: "x", Content: strings.Repeat("x", memory.MaxContent+1)},
		{Key: change.Key, RequestID: "x", Content: "hidden", Retract: true},
	} {
		if _, err := store.Apply(t.Context(), invalid, agent); !errors.Is(err, memory.ErrInvalid) {
			t.Fatalf("invalid change accepted: %v", err)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	other.ID, other.RequestID = "cancelled", "cancelled"
	if _, err := store.Apply(cancelled, other, agent); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled write accepted: %v", err)
	}
}

func TestMemoryDiscardsOnlyIncompleteTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	if err := os.WriteFile(path, []byte(`{"revision":`), 0600); err != nil {
		t.Fatal(err)
	}
	_, report, err := memory.ReadLegacy(path)
	if err != nil || report.TornTail == nil || *report.TornTail != 0 {
		t.Fatalf("torn tail report: %+v, %v", report, err)
	}
	if err := os.WriteFile(path, []byte("{bad}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := memory.ReadLegacy(path); err == nil {
		t.Fatal("committed corruption was silently ignored")
	}
}
