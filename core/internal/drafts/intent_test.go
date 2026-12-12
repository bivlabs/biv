package drafts

import (
	"errors"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/intents"
)

func TestDraftIntentIsPreservedUntilExplicitlyCleared(t *testing.T) {
	withSQLite(t, testIntentEdits)
}

func testIntentEdits(t *testing.T, open func() Saver) {
	store := open()
	key := Key{Workspace: "/work", SessionID: "session"}
	first := intents.Reference{ID: "intent-a", Revision: 3, SHA256: strings.Repeat("a", 64)}
	if _, err := store.Put(t.Context(), Change{Key: key, RequestID: "select", Text: "draft", Intent: &first}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(t.Context(), Change{Key: key, RequestID: "edit", ExpectedRevision: 1, Text: "edited"}); err != nil {
		t.Fatal(err)
	}
	store = open()
	record, err := store.Get(t.Context(), key)
	if err != nil || record.Revision != 2 || record.Text != "edited" || record.Intent == nil || *record.Intent != first {
		t.Fatalf("editing or reopening replaced the saved selection: %+v %v", record, err)
	}
	clear := Change{Key: key, RequestID: "clear", ExpectedRevision: 2, Text: "edited", ClearIntent: true}
	cleared, err := store.Put(t.Context(), clear)
	if err != nil {
		t.Fatal(err)
	}
	record, err = store.Get(t.Context(), key)
	if err != nil || record.Intent != nil || record.Text != "edited" {
		t.Fatalf("explicit unpin changed text or kept the pin: %+v %v", record, err)
	}
	second := intents.Reference{ID: "intent-b", Revision: 1, SHA256: strings.Repeat("b", 64)}
	if _, err := store.Put(t.Context(), Change{Key: key, RequestID: "select-again", ExpectedRevision: 3, Intent: &second}); err != nil {
		t.Fatal(err)
	}
	repeated, err := store.Put(t.Context(), clear)
	if err != nil || repeated != cleared {
		t.Fatalf("unpin retry did not preserve its receipt: %+v %v", repeated, err)
	}
	record, err = store.Get(t.Context(), key)
	if err != nil || record.Revision != 4 || record.Intent == nil || *record.Intent != second {
		t.Fatalf("old unpin affected a newer selection: %+v %v", record, err)
	}
	if _, err := store.Put(t.Context(), Change{Key: key, RequestID: "both", ExpectedRevision: 4,
		Intent: &first, ClearIntent: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("simultaneous selection and clear accepted: %v", err)
	}
}
