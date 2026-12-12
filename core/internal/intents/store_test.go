package intents_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/intents"
)

const originalDocument = `{"version":1,"original":{"text":"Keep the original task","native":9007199254740993},"caller":{"kind":"human"},"extension":{"native":9007199254740997}}`
const definedDocument = `{"version":1,"original":{"text":"Keep the original task","native":9007199254740993},"caller":{"kind":"human"},"extension":{"native":9007199254740997},"definition":{"objective":"Implement the requested behavior","scope":["parser"],"exclusions":["UI"],"constraints":["Keep existing callers"],"criteria":[{"id":"roundtrip","text":"The original input survives reopening"}]}}`

func openStore(t *testing.T, path string) *intents.Store {
	t.Helper()
	store, err := intents.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

func TestRevisionsKeepOriginalInputAndExactRetryAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "intents.jsonl")
	store := openStore(t, path)
	change := intents.Change{ID: "task", Workspace: t.TempDir(), RequestID: "intake",
		Document: json.RawMessage(originalDocument)}
	first, err := store.Apply(t.Context(), change)
	if err != nil {
		t.Fatal(err)
	}
	firstBytes, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	change.RequestID, change.ExpectedRevision = "define", 1
	change.Document = json.RawMessage(definedDocument)
	second, err := store.Apply(t.Context(), change)
	if err != nil || second.Revision != 2 || first.Reference() == second.Reference() {
		t.Fatalf("definition was not a distinct revision: %+v %v", second, err)
	}
	second.Change.Document[0] = '!'
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openStore(t, path)
	pinned, err := store.Get(t.Context(), change.Workspace, change.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	pinnedBytes, err := json.Marshal(pinned)
	if err != nil || !bytes.Equal(firstBytes, pinnedBytes) ||
		string(pinned.Change.Document) != originalDocument {
		t.Fatalf("original receipt changed after reopening: %s %v", pinnedBytes, err)
	}
	repeated, err := store.Apply(t.Context(), change)
	if err != nil || repeated.Revision != 2 || repeated.Sequence != 2 ||
		string(repeated.Change.Document) != definedDocument {
		t.Fatalf("retry lost original native payload or created another revision: %+v %v", repeated, err)
	}
	latest, err := store.Get(t.Context(), change.Workspace, change.ID, 0)
	if err != nil || latest.Revision != 2 {
		t.Fatalf("unexpected current revision: %+v %v", latest, err)
	}
}

func TestMutationConflictsDoNotReplaceTheRecordedIntent(t *testing.T) {
	store := openStore(t, filepath.Join(t.TempDir(), "intents.jsonl"))
	original := intents.Change{ID: "task", Workspace: t.TempDir(), RequestID: "intake",
		Document: json.RawMessage(originalDocument)}
	if _, err := store.Apply(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change intents.Change
	}{
		{"stale revision", intents.Change{ID: "task", Workspace: original.Workspace,
			RequestID: "stale", Document: json.RawMessage(definedDocument)}},
		{"reused ID", intents.Change{ID: "task", Workspace: original.Workspace,
			RequestID: "intake", ExpectedRevision: 1, Document: json.RawMessage(definedDocument)}},
		{"different workspace", intents.Change{ID: "task", Workspace: t.TempDir(),
			RequestID: "moved", ExpectedRevision: 1, Document: json.RawMessage(definedDocument)}},
		{"changed original", intents.Change{ID: "task", Workspace: original.Workspace,
			RequestID: "rewritten", ExpectedRevision: 1,
			Document: json.RawMessage(strings.Replace(definedDocument, "Keep the original task", "A different task", 1))}},
		{"lost native source", intents.Change{ID: "task", Workspace: original.Workspace,
			RequestID: "lost", ExpectedRevision: 1,
			Document: json.RawMessage(strings.Replace(definedDocument, `,"native":9007199254740993`, "", 1))}},
		{"changed caller", intents.Change{ID: "task", Workspace: original.Workspace,
			RequestID: "caller", ExpectedRevision: 1,
			Document: json.RawMessage(strings.Replace(definedDocument, `"kind":"human"`, `"kind":"agent","id":"other"`, 1))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := store.Apply(t.Context(), tc.change); !errors.Is(err, intents.ErrConflict) {
				t.Fatalf("mutation admitted: %v", err)
			}
		})
	}
	latest, err := store.Get(t.Context(), original.Workspace, original.ID, 0)
	if err != nil || latest.Revision != 1 || string(latest.Change.Document) != originalDocument {
		t.Fatalf("conflict changed the source: %+v %v", latest, err)
	}
	if _, err := store.Get(t.Context(), t.TempDir(), original.ID, 1); !errors.Is(err, intents.ErrNotFound) {
		t.Fatalf("another workspace could read intent: %v", err)
	}
}

func TestOnlyOneConcurrentRevisionIsCommitted(t *testing.T) {
	store := openStore(t, filepath.Join(t.TempDir(), "intents.jsonl"))
	change := intents.Change{ID: "task", Workspace: t.TempDir(), RequestID: "intake",
		Document: json.RawMessage(originalDocument)}
	if _, err := store.Apply(t.Context(), change); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for _, id := range []string{"first", "second"} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			input := change
			input.RequestID, input.ExpectedRevision = id, 1
			input.Document = json.RawMessage(definedDocument)
			_, err := store.Apply(t.Context(), input)
			results <- err
		}()
	}
	close(start)
	workers.Wait()
	close(results)
	committed, conflicted := 0, 0
	for err := range results {
		switch {
		case err == nil:
			committed++
		case errors.Is(err, intents.ErrConflict):
			conflicted++
		default:
			t.Fatal(err)
		}
	}
	if committed != 1 || conflicted != 1 {
		t.Fatalf("committed=%d conflicted=%d", committed, conflicted)
	}
}

func TestRecoveryDiscardsOnlyAnUncommittedTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "intents.jsonl")
	store := openStore(t, path)
	input := intents.Change{ID: "task", Workspace: t.TempDir(), RequestID: "intake",
		Document: json.RawMessage(originalDocument)}
	if _, err := store.Apply(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, []byte(`{"sequence":2`)...), 0600); err != nil {
		t.Fatal(err)
	}
	store = openStore(t, path)
	list, err := store.List(t.Context(), input.Workspace)
	if err != nil || len(list) != 1 || list[0].Revision != 1 {
		t.Fatalf("uncommitted tail became a record: %+v %v", list, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, []byte("{broken}\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	reopened, err := intents.Open(path)
	if err == nil {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
		t.Fatal("committed corruption was silently discarded")
	}
}
