package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestNewProjectMemoryUsesWorkspaceBeforeAuthorization(t *testing.T) {
	for _, test := range []struct{ kind, grade, scope, status string }{
		{"intent", "explicit", "workspace", "adopted"},
		{"lesson", "observed", "workspace", "adopted"},
		{"preference", "inferred", "workspace", "held"},
		{"preference", "explicit", "workspace", "adopted"},
		{"boundary", "explicit", "workspace", "adopted"},
		{"agreement", "explicit", "workspace", "adopted"},
		{"fact", "explicit", "workspace", "adopted"},
	} {
		t.Run(test.kind+"-"+test.grade, func(t *testing.T) {
			f := newRecordFixture(t)
			words, content := "This project uses concise reports.", "Concise reports support the current work."
			if test.kind == "preference" && test.grade == "explicit" {
				words, content = "Across all projects I prefer concise reports.", "The owner prefers concise reports across projects."
			}
			if test.kind == "boundary" {
				content = words
			}
			id, event := f.owner(t, words)
			change := proposed("add", test.kind, test.kind+"-reports", "user", test.grade,
				content, pointAt(id, event, event.Message.Content))
			var authorized []memory.Key
			result, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: f.extraction(t, change)},
				core.MemoryAccess{Key: func(key memory.Key) bool {
					authorized = append(authorized, key)
					return key.Scope == test.scope && (key.Scope == "user" || key.Workspace == f.workspace)
				}})
			if err != nil {
				t.Fatal(err)
			}
			item := expectStatus(t, result.Items, test.status, "")
			if item.Entry.Scope != test.scope || len(authorized) != 1 || authorized[0] != item.Entry.Key {
				t.Fatalf("scope was chosen after authority or remained global: %+v grants=%+v", item.Entry, authorized)
			}
			if test.scope == "workspace" && (!memory.ValidProject(item.Entry.Metadata.Project) || item.Entry.Workspace != f.workspace) {
				t.Fatalf("project identity was not bound to the actual target: %+v", item.Entry)
			}
			for _, workspace := range []string{f.workspace, t.TempDir()} {
				view, err := f.engine.SearchMemory(t.Context(), memory.Query{Scope: "all", Workspace: workspace, IncludeInactive: true})
				if err != nil {
					t.Fatal(err)
				}
				found := slices.ContainsFunc(view.Entries, func(entry memory.Entry) bool { return entry.Key == item.Entry.Key })
				if found != (workspace == f.workspace || test.scope == "user") {
					t.Fatalf("project memory crossed workspaces: scope=%s workspace=%s %+v", test.scope, workspace, view)
				}
			}
		})
	}
}

func TestProjectMemoryDoesNotBroadenGrantsOrReviveExcludedSources(t *testing.T) {
	for _, restriction := range []string{"user grant", "off", "recall-only"} {
		t.Run(restriction, func(t *testing.T) {
			f := newRecordFixture(t)
			id, event := f.owner(t, "The project keeps a review checklist.")
			change := proposed("add", "intent", "intent-checklist", "user", "explicit",
				"The project keeps a review checklist.", pointAt(id, event, event.Message.Content))
			extraction := f.extraction(t, change)
			access := core.MemoryAccess{}
			reason := "source_excluded"
			if restriction == "user grant" {
				access.Key = func(key memory.Key) bool { return key.Scope == "user" }
				reason = "scope_not_granted"
			} else {
				run, _, err := f.engine.Status(id)
				if err != nil {
					t.Fatal(err)
				}
				setMemoryMode(t, f.engine, run, memory.ControlMode(restriction))
			}
			result, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: extraction}, access)
			if err != nil {
				t.Fatal(err)
			}
			expectStatus(t, result.Items, "rejected", reason)
			view, err := f.engine.Memory.Search(memory.Query{Scope: "all", Workspace: f.workspace, IncludeInactive: true})
			if err != nil || len(view.Entries) != 0 {
				t.Fatalf("restriction was bypassed: %+v %v", view, err)
			}
		})
	}
}

func TestLegacyUserIntentReceiptAndLedgerStayReadable(t *testing.T) {
	f := newRecordFixture(t)
	id, event := f.owner(t, "The original project had a user-scoped intent.")
	source := pointAt(id, event, event.Message.Content)
	change := proposed("add", "intent", "intent-legacy", "user", "explicit",
		"The original project had a user-scoped intent.", source)
	extraction := f.extraction(t, change)
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	old := memory.Change{Key: memory.Key{Scope: "user", ID: change.Name}, RequestID: "extract-0", Content: change.Content,
		Metadata: &memory.Metadata{V: memory.TypedVersion, Type: "intent", UID: "m-" + strings.Repeat("a", 20), Kind: "explicit", State: "active", Reason: "Old persisted record",
			Sources: []memory.Source{{Workspace: f.workspace, RunID: string(id), Sequence: event.Sequence, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)),
				Quote: event.Message.Content, Start: source.Start, End: source.End, Speaker: "owner"}}}}
	prior, err := f.engine.Memory.Apply(t.Context(), old, memory.Origin{Kind: "memory_policy", RunID: string(extraction)})
	if err != nil {
		t.Fatal(err)
	}
	var keys []memory.Key
	result, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: extraction}, core.MemoryAccess{Key: func(key memory.Key) bool {
		keys = append(keys, key)
		return key == old.Key
	}})
	if err != nil {
		t.Fatal(err)
	}
	replay := expectStatus(t, result.Items, "adopted", "")
	if replay.Entry.Key != old.Key || replay.Entry.Revision != prior.Revision || len(keys) != 1 || keys[0] != old.Key {
		t.Fatalf("old receipt was reclassified or required a new grant: %+v keys=%+v", replay, keys)
	}
	records, err := f.engine.Memory.Records()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "legacy-memory.jsonl")
	var ledger []byte
	for _, record := range records {
		raw, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		ledger = append(ledger, append(raw, '\n')...)
	}
	if err := os.WriteFile(path, ledger, 0600); err != nil {
		t.Fatal(err)
	}
	legacy, _, err := memory.ReadLegacy(path)
	storagecheck.OK(t, err)
	db := storagecheck.ProfileDB(t, filepath.Dir(path))
	storagecheck.OK(t, memory.ImportLegacy(t.Context(), db, legacy))
	store, err := memory.OpenSQL(t.Context(), db)
	if err != nil {
		t.Fatalf("old user intent no longer opens: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	read, err := store.Get(old.Key)
	if err != nil || read.Revision != prior.Revision || read.Content != old.Content {
		t.Fatalf("old content changed: %+v %v", read, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(ledger) {
		t.Fatal("opening old memory rewrote the ledger", err)
	}
}

func TestNewUntypedModelMemoryStaysLocalAndReplaysItsReceipt(t *testing.T) {
	for _, grant := range []string{"all", "user"} {
		t.Run(grant, func(t *testing.T) {
			var calls atomic.Int32
			engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				if calls.Add(1) == 1 {
					args := json.RawMessage(`{"scope":"user","id":"local-note","request_id":"same","expected_revision":0,"content":"project-note"}`)
					return provider.Turn{ToolCalls: []provider.ToolCall{
						{ID: "first", Name: "memory_update", Arguments: args},
						{ID: "replay", Name: "memory_update", Arguments: args},
						{ID: "changed", Name: "memory_update", Arguments: json.RawMessage(`{"scope":"user","id":"local-note","request_id":"same","expected_revision":0,"content":"different"}`)},
					}}, nil
				}
				return provider.Turn{Text: "done"}, nil
			}})
			input := request(t)
			input.MemoryScope, input.AllowMemoryWrite = grant, true
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if completed(t, engine, run.ID).State != core.Completed {
				t.Fatal("optional memory refusal stopped ordinary work")
			}
			var saved []memory.Entry
			for _, event := range runEvents(t, engine, run.ID) {
				if event.Message == nil || event.Message.Role != provider.ToolRole {
					continue
				}
				msg := event.Message
				if grant == "user" || msg.ToolCallID == "changed" {
					if !msg.IsError {
						t.Fatalf("ungranted or conflicting write succeeded: %+v", msg)
					}
				} else {
					var entry memory.Entry
					if msg.IsError || json.Unmarshal([]byte(msg.Content), &entry) != nil {
						t.Fatalf("local write/replay failed: %+v", msg)
					}
					saved = append(saved, entry)
				}
			}
			if grant == "all" && (len(saved) != 2 || saved[0].Key != saved[1].Key || saved[0].Revision != saved[1].Revision ||
				saved[0].Scope != "workspace" || saved[0].Workspace != input.Workspace || saved[1].Origin.ToolCallID != "first") {
				t.Fatalf("canonical receipt changed or global memory was created: %+v", saved)
			}
			_, err = engine.Memory.Get(memory.Key{Scope: "user", ID: "local-note"})
			if !errors.Is(err, memory.ErrNotFound) {
				t.Fatalf("ambiguous model note escaped to user scope: %v", err)
			}
			if calls.Load() != 2 {
				t.Fatalf("scope policy retried the model: %d", calls.Load())
			}
		})
	}
}

func TestModelProfileAndOwnerQuoteDoNotProveGlobalScope(t *testing.T) {
	var calls atomic.Int32
	var proposedTools []provider.ToolCall
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			return provider.Turn{ToolCalls: proposedTools}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	record, err := engine.Intents.Apply(t.Context(), intents.Change{ID: "scope-source", RequestID: "source", Workspace: input.Workspace,
		Document: json.RawMessage(`{"version":1,"original":{"text":"My reports in every project should be concise."},"caller":{"kind":"human"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	pin := record.Reference()
	input.Intent, input.MemoryScope, input.AllowMemoryWrite = &pin, "all", true
	meta := &memory.Metadata{Kind: "explicit", State: "active", Reason: "A quoted personal preference",
		Sources: []memory.Source{{Workspace: input.Workspace, IntentID: record.Change.ID, Revision: record.Revision, SHA256: record.SHA256,
			Quote: "My reports in every project should be concise."}}}
	for _, id := range []string{"quote-only", "profile"} {
		meta.Profile = id == "profile"
		args, err := json.Marshal(map[string]any{"scope": "user", "id": id, "request_id": id, "expected_revision": 0,
			"content": "The owner prefers concise reports.", "metadata": meta})
		if err != nil {
			t.Fatal(err)
		}
		proposedTools = append(proposedTools, provider.ToolCall{ID: id, Name: "memory_update", Arguments: args})
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if completed(t, engine, run.ID).State != core.Completed {
		t.Fatal("refused optional profile stopped work")
	}
	for _, event := range runEvents(t, engine, run.ID) {
		if event.Message == nil || event.Message.Role != provider.ToolRole {
			continue
		}
		message := event.Message
		if message.ToolCallID == "profile" {
			if !message.IsError {
				t.Fatal("model profile became global-scope authority")
			}
		} else {
			var entry memory.Entry
			if message.IsError || json.Unmarshal([]byte(message.Content), &entry) != nil ||
				entry.Scope != "workspace" || entry.Workspace != input.Workspace {
				t.Fatalf("owner quote was mistaken for global scope: %+v", message)
			}
		}
	}
	for _, id := range []string{"quote-only", "profile"} {
		if _, err := engine.Memory.Get(memory.Key{Scope: "user", ID: id}); !errors.Is(err, memory.ErrNotFound) {
			t.Fatalf("model created global %s: %v", id, err)
		}
	}
	entry, err := engine.UpdateMemory(t.Context(), memory.Change{Key: memory.Key{Scope: "user", ID: "operator-preference"},
		RequestID: "operator", Content: "The owner prefers concise reports.", Metadata: meta})
	if err != nil || entry.Scope != "user" || entry.Origin.Kind != "operator" || !entry.Metadata.Profile {
		t.Fatalf("operator preference was reclassified: %+v %v", entry, err)
	}
}
