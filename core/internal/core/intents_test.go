package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestIntentAdmissionPinsTheRecordedDefinitionAndPreservesRetry(t *testing.T) {
	input := request(t)
	directory := t.TempDir()
	var calls atomic.Int32
	received := make(chan string, 1)
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		received <- in.System
		return provider.Turn{Text: "done"}, nil
	}}
	config := core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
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
	change := intents.Change{ID: "intent", Workspace: input.Workspace, RequestID: "original",
		Document: json.RawMessage(`{"version":1,"original":{"text":"original-target-37"},"caller":{"kind":"human"},"native":9007199254740993}`)}
	first, err := engine.Intents.Apply(t.Context(), change)
	if err != nil {
		t.Fatal(err)
	}
	ref := first.Reference()
	input.Intent = &ref
	change.RequestID, change.ExpectedRevision = "definition", 1
	change.Document = json.RawMessage(`{"version":1,"original":{"text":"original-target-37"},"caller":{"kind":"human"},"definition":{"objective":"new-target-82","criteria":[{"id":"check","text":"Check the result"}]}}`)
	if _, err := engine.Intents.Apply(t.Context(), change); err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	system := <-received
	if final.State != core.Completed || !strings.Contains(system, "original-target-37") ||
		strings.Contains(system, "new-target-82") || !strings.Contains(system, "9007199254740993") {
		t.Fatalf("model did not receive the exact pinned intent: state=%s system=%s", final.State, system)
	}
	if final.Request.AllowWrite || final.Request.AllowExec || *final.Request.Intent != ref {
		t.Fatal("intent altered grants or reference")
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := engine.Submit(t.Context(), input)
	if err != nil || repeated.ID != run.ID || calls.Load() != 1 {
		t.Fatalf("restart repeated admitted work: %+v %v", repeated, err)
	}
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil || events[0].Intent == nil || events[0].Intent.Reference() != ref ||
		string(events[0].Intent.Change.Document) != string(first.Change.Document) {
		t.Fatalf("admission snapshot lost the original intent: %+v %v", events, err)
	}
}

func TestIntentMismatchRejectsAdmissionWithoutProviderWork(t *testing.T) {
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(_ context.Context, _ provider.Input) (provider.Turn, error) {
		calls.Add(1)
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	record, err := engine.Intents.Apply(t.Context(), intents.Change{
		ID: "intent", Workspace: input.Workspace, RequestID: "original",
		Document: json.RawMessage(`{"version":1,"original":{"text":"A bounded task"},"caller":{"kind":"agent","id":"builder"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	valid := record.Reference()
	for _, tc := range []struct {
		name      string
		ref       intents.Reference
		workspace string
		want      error
	}{
		{"missing intent", intents.Reference{ID: "missing", Revision: 1, SHA256: valid.SHA256}, input.Workspace, intents.ErrNotFound},
		{"missing revision", intents.Reference{ID: valid.ID, Revision: 2, SHA256: valid.SHA256}, input.Workspace, intents.ErrNotFound},
		{"different content", intents.Reference{ID: valid.ID, Revision: 1, SHA256: strings.Repeat("0", 64)}, input.Workspace, core.ErrConflict},
		{"different workspace", valid, t.TempDir(), intents.ErrNotFound},
		{"invalid reference", intents.Reference{ID: "../intent", Revision: 1, SHA256: valid.SHA256}, input.Workspace, core.ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := input
			next.Intent, next.Workspace = &tc.ref, tc.workspace
			if _, err := engine.Submit(t.Context(), next); !errors.Is(err, tc.want) {
				t.Fatalf("mismatched intent admitted: %v", err)
			}
		})
	}
	if calls.Load() != 0 || len(engine.List()) != 0 {
		t.Fatal("rejected references launched work")
	}
	bad := input
	bad.Intent = &intents.Reference{ID: filepath.Join("bad", "path"), Revision: 1, SHA256: valid.SHA256}
	if _, err := core.ParseRequest(bad); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("invalid wire reference passed parsing: %v", err)
	}
}
