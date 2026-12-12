package memory_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestSourcedMemoryKeepsCorrectionsAndExcludesExpiredOrUnresolvedNotes(t *testing.T) {
	memory.WithSQLLog(t, checkSourcedMemoryKeepsCorrectionsAndExcludesExpiredOrUnresolvedNotes)
}

func checkSourcedMemoryKeepsCorrectionsAndExcludesExpiredOrUnresolvedNotes(t *testing.T, backend *memory.TestLog) {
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
	at := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	expires := at.Add(time.Hour)
	source := memory.Source{Workspace: "/work", IntentID: "intent", Revision: 1, SHA256: strings.Repeat("a", 64), Quote: "Original statement"}
	change := memory.Change{Key: memory.Key{Scope: "workspace", Workspace: "/work", ID: "note"}, RequestID: "new",
		Content: "Original statement", Metadata: &memory.Metadata{Kind: "explicit", State: "active", Sources: []memory.Source{source},
			Reason: "Direct original statement", ExpiresAt: &expires}}
	first, err := store.Apply(t.Context(), change, memory.Origin{Kind: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	change.Metadata.Sources[0].Quote = "caller mutation"
	change.Metadata.ExpiresAt = nil
	read, err := store.Get(change.Key)
	if err != nil || !reflect.DeepEqual(read, first) {
		t.Fatalf("caller mutated committed metadata: %+v %v", read, err)
	}
	visible, err := store.Search(memory.Query{Scope: "workspace", Workspace: "/work", At: at})
	if err != nil || len(visible.Entries) != 1 || len(visible.Excluded) != 0 {
		t.Fatalf("valid note not visible: %+v %v", visible, err)
	}
	expired, err := store.Search(memory.Query{Scope: "workspace", Workspace: "/work", At: expires})
	if err != nil || len(expired.Entries) != 0 || len(expired.Excluded) != 1 || expired.Excluded[0].Reason != "expired" {
		t.Fatalf("expiration did not exclude the note at its boundary: %+v %v", expired, err)
	}
	update := memory.Change{Key: change.Key, RequestID: "contradiction", ExpectedRevision: first.Revision, Content: "Two unresolved alternatives",
		Metadata: &memory.Metadata{Kind: "inferred", State: "unresolved", Sources: []memory.Source{source}, Reason: "Evidence does not settle the alternatives"}}
	second, err := store.Apply(t.Context(), update, memory.Origin{Kind: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	update.Metadata.Reason = "changed by caller"
	read, err = store.Get(change.Key)
	if err != nil || !reflect.DeepEqual(read, second) {
		t.Fatalf("correction alias leaked: %+v %v", read, err)
	}
	snapshot, err := store.Search(memory.Query{Scope: "workspace", Workspace: "/work", At: at})
	if err != nil || len(snapshot.Entries) != 0 || len(snapshot.Excluded) != 1 || snapshot.Excluded[0].Reason != "unresolved" {
		t.Fatalf("unresolved memory was recalled as settled: %+v %v", snapshot, err)
	}
	stripped := memory.Change{Key: change.Key, RequestID: "strip", ExpectedRevision: second.Revision, Content: "no source"}
	if _, err := store.Apply(t.Context(), stripped, memory.Origin{Kind: "operator"}); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("correction silently erased source metadata: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	history, err := store.History(change.Key)
	if err != nil || len(history) != 2 || history[0].Change.Content != "Original statement" ||
		history[1].Change.ExpectedRevision != first.Revision || history[1].Change.Metadata.State != "unresolved" {
		t.Fatalf("correction lineage lost across restart: %+v %v", history, err)
	}
	history[0].Change.Metadata.Sources[0].Quote = "history mutation"
	again, err := store.History(change.Key)
	if err != nil || again[0].Change.Metadata.Sources[0].Quote != source.Quote {
		t.Fatalf("history leaked store ownership: %+v %v", again, err)
	}
}

func TestMemoryHistoryRetainsUnknownOriginalJSON(t *testing.T) {
	memory.WithSQLLog(t, checkMemoryHistoryRetainsUnknownOriginalJSON)
}

func checkMemoryHistoryRetainsUnknownOriginalJSON(t *testing.T, backend *memory.TestLog) {
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	original := `{"revision":1,"change":{"scope":"user","id":"note","request_id":"new","expected_revision":0,"content":"Original"},"origin":{"kind":"operator"},"time":"2026-11-08T00:00:00Z","native":9007199254740993}`
	if err := os.WriteFile(path, []byte(original+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	history, err := store.History(memory.Key{Scope: "user", ID: "note"})
	if err != nil || len(history) != 1 {
		t.Fatalf("history unavailable: %+v %v", history, err)
	}
	data, err := json.Marshal(history[0])
	if err != nil || string(data) != original {
		t.Fatalf("original native record rewritten: %s %v", data, err)
	}
}
