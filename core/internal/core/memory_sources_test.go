package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemorySourcesBindOriginalIntentAndNeverGrantApproval(t *testing.T) {
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) { return provider.Turn{Text: "done"}, nil }})
	workspace := t.TempDir()
	record, err := engine.Intents.Apply(t.Context(), intents.Change{ID: "intent", RequestID: "intake", Workspace: workspace,
		Document: json.RawMessage(`{"version":1,"original":{"text":"Explain in Korean"},"caller":{"kind":"human"},"native":9007199254740993}`)})
	if err != nil {
		t.Fatal(err)
	}
	change := memory.Change{Key: memory.Key{Scope: "workspace", Workspace: workspace, ID: "language"}, RequestID: "remember", Content: "Prefers Korean explanations",
		Metadata: &memory.Metadata{Kind: "explicit", State: "active", Reason: "Quoted original preference",
			Sources: []memory.Source{{Workspace: workspace, IntentID: record.Change.ID, Revision: record.Revision, SHA256: record.SHA256, Quote: "Explain in Korean"}}}}
	stored, err := engine.UpdateMemory(t.Context(), change)
	if err != nil || stored.Origin.Kind != "operator" {
		t.Fatalf("source-backed update: %+v %v", stored, err)
	}
	resolved, err := engine.MemorySource(t.Context(), change.Key, stored.Revision, 0)
	if err != nil || resolved.Intent == nil || resolved.Intent.Reference() != record.Reference() {
		t.Fatalf("source lookup lost the original revision: %+v %v", resolved, err)
	}
	raw, err := json.Marshal(resolved)
	if err != nil || !strings.Contains(string(raw), "9007199254740993") {
		t.Fatalf("original native source lost: %s %v", raw, err)
	}
	for _, invalid := range []string{"digest", "quote", "workspace"} {
		update := change
		meta := *change.Metadata
		meta.Sources = append([]memory.Source(nil), change.Metadata.Sources...)
		update.Metadata = &meta
		update.RequestID, update.ExpectedRevision = invalid, stored.Revision
		switch invalid {
		case "digest":
			meta.Sources[0].SHA256 = strings.Repeat("0", 64)
		case "quote":
			meta.Sources[0].Quote = "Deletion is fine"
		case "workspace":
			meta.Sources[0].Workspace = t.TempDir()
		}
		if _, err := engine.UpdateMemory(t.Context(), update); err == nil {
			t.Fatalf("invented %s source was accepted", invalid)
		}
	}
	agent, err := engine.Intents.Apply(t.Context(), intents.Change{ID: "agent", RequestID: "agent-intake", Workspace: workspace,
		Document: json.RawMessage(`{"version":1,"original":{"text":"Use English"},"caller":{"kind":"agent","id":"worker"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	update := change
	update.RequestID, update.ExpectedRevision = "wrong-kind", stored.Revision
	update.Metadata = &memory.Metadata{Kind: "explicit", State: "active", Reason: "Unverified source claim",
		Sources: []memory.Source{{Workspace: workspace, IntentID: "agent", Revision: agent.Revision, SHA256: agent.SHA256, Quote: "Use English"}}}
	if _, err := engine.UpdateMemory(t.Context(), update); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("agent source became human statement: %v", err)
	}
	update.Metadata.Kind, update.Metadata.State = "inferred", "unresolved"
	corrected, err := engine.UpdateMemory(t.Context(), update)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := engine.SearchMemory(t.Context(), memory.Query{Scope: "workspace", Workspace: workspace})
	if err != nil || len(snapshot.Entries) != 0 || len(snapshot.Excluded) != 1 || snapshot.Excluded[0].Reason != "unresolved" {
		t.Fatalf("unresolved contradiction entered recall: %+v %v", snapshot, err)
	}
	read, err := engine.ReadMemory(t.Context(), change.Key)
	if err != nil || read.Revision != corrected.Revision || read.RecallStatus != "unresolved" {
		t.Fatalf("explicit read hid unresolved state: %+v %v", read, err)
	}
}

func TestRelatedMemoryChecksSourcesBeforeRankingAndProjection(t *testing.T) {
	var system string
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		system = in.System
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.MemoryScope, input.MemoryQuery = "workspace", "photo metadata"
	for i := range 12 {
		id := fmt.Sprintf("a-invalid-%02d", i)
		_, err := engine.Memory.Apply(t.Context(), memory.Change{Key: memory.Key{Scope: "workspace", Workspace: input.Workspace, ID: id},
			RequestID: id, Content: "photo metadata invalid-source-sentinel",
			Metadata: &memory.Metadata{Kind: "inferred", State: "active", Reason: "Unavailable old source",
				Sources: []memory.Source{{Workspace: input.Workspace, RunID: "missing", Sequence: 1, SHA256: strings.Repeat("a", 64)}}}},
			memory.Origin{Kind: "operator"})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := engine.UpdateMemory(t.Context(), memory.Change{Key: memory.Key{Scope: "workspace", Workspace: input.Workspace, ID: "z-valid"},
		RequestID: "valid", Content: "photo metadata retained-sentinel"}); err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed ||
		!strings.Contains(system, "retained-sentinel") || strings.Contains(system, "invalid-source-sentinel") {
		t.Fatalf("invalid sources displaced eligible recall: %+v %s", final, system)
	}
	event := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Memory != nil })
	if len(event.Memory.Entries) != 1 || event.Memory.Entries[0].ID != "z-valid" ||
		event.Memory.Selection == nil || event.Memory.Selection.Strategy != "lexical-v2" {
		t.Fatalf("projection lacks the actual bounded selection: %+v", event.Memory)
	}
}

func TestExpiredAndUnavailableMemoryDoesNotReachModelProjection(t *testing.T) {
	var system string
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		system = in.System
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.MemoryScope = "workspace"
	expires := time.Unix(1, 0).UTC()
	for _, id := range []string{"expired", "missing-source"} {
		meta := &memory.Metadata{Kind: "inferred", State: "active", Reason: "Retained reference",
			Sources: []memory.Source{{Workspace: input.Workspace, RunID: "missing", Sequence: 1, SHA256: strings.Repeat("a", 64)}}}
		if id == "expired" {
			meta.ExpiresAt = &expires
		}
		if _, err := engine.Memory.Apply(t.Context(), memory.Change{Key: memory.Key{Scope: "workspace", Workspace: input.Workspace, ID: id},
			RequestID: id, Content: "must-not-enter-prompt", Metadata: meta}, memory.Origin{Kind: "operator"}); err != nil {
			t.Fatal(err)
		}
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed || strings.Contains(system, "must-not-enter-prompt") {
		t.Fatalf("ineligible reference entered model context: %+v %s", final, system)
	}
	event := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Memory != nil })
	reasons := map[string]string{}
	for _, excluded := range event.Memory.Excluded {
		reasons[excluded.ID] = excluded.Reason
	}
	if len(event.Memory.Entries) != 0 || len(reasons) != 2 || reasons["expired"] != "expired" || reasons["missing-source"] != "source_unavailable" {
		t.Fatalf("projection lost exclusion reasons: %+v", event.Memory)
	}
}
