package memory_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestRelatedRecallSeparatesShortProfileAndMatchingNotesWithoutFallback(t *testing.T) {
	profile := memory.Entry{Key: memory.Key{Scope: "user", ID: "language"}, Revision: 1, Content: "Prefers Korean explanations",
		Metadata: &memory.Metadata{Kind: "explicit", State: "active", Profile: true, Reason: "Stable original preference",
			Sources: []memory.Source{{Workspace: "/work", IntentID: "intent", Revision: 1, SHA256: strings.Repeat("a", 64), Quote: "Explain in Korean"}}}}
	snapshot := memory.Snapshot{Revision: 3, Entries: []memory.Entry{
		{Key: memory.Key{Scope: "workspace", Workspace: "/work", ID: "photo"}, Revision: 2, Content: "Photo EXIF dates use the capture timezone"},
		{Key: memory.Key{Scope: "workspace", Workspace: "/work", ID: "language-output"}, Revision: 3, Content: "\ud55c\uad6d\uc5b4\ub85c \uacb0\uacfc\ub97c \ucd9c\ub825\ud55c\ub2e4"},
	}}
	empty, err := memory.SelectRelated(snapshot, "unmatched-astronomy")
	if err != nil || len(empty.Entries) != 0 || len(empty.Excluded) != 2 {
		t.Fatalf("unrelated fallback appeared: %+v %v", empty, err)
	}
	snapshot.Entries = append(snapshot.Entries, profile)
	selected, err := memory.SelectRelated(snapshot, "\ud55c\uad6d\uc5b4 \ucd9c\ub825")
	if err != nil || len(selected.Entries) != 2 || selected.Entries[0].ID != "language" || selected.Entries[1].ID != "language-output" ||
		selected.Selection.ProfileEntries != 1 || len(selected.Excluded) != 1 || selected.Excluded[0].ID != "photo" {
		t.Fatalf("profile and CJK query selection differ: %+v %v", selected, err)
	}
	raw, err := json.Marshal(selected.Entries)
	if err != nil || len(raw) != selected.Selection.Bytes {
		t.Fatalf("selected byte receipt differs: %d %+v %v", len(raw), selected.Selection, err)
	}
	if len(snapshot.Entries) != 3 {
		t.Fatal("selection changed the supplied snapshot")
	}
}

func TestRelatedRecallBoundsEntriesAndBytesWithoutTruncatingNotes(t *testing.T) {
	snapshot := memory.Snapshot{Revision: 20, Entries: []memory.Entry{
		{Key: memory.Key{Scope: "workspace", Workspace: "/work", ID: "a-large"}, Revision: 1, Content: strings.Repeat("photo ", 6000)},
	}}
	for i := range 13 {
		snapshot.Entries = append(snapshot.Entries, memory.Entry{Key: memory.Key{Scope: "workspace", Workspace: "/work", ID: fmt.Sprintf("note-%02d", i)},
			Revision: uint64(i + 2), Content: fmt.Sprintf("photo observation %02d", i)})
	}
	selected, err := memory.SelectRelated(snapshot, "photo")
	if err != nil || len(selected.Entries) != 12 || selected.Selection.Bytes > memory.RecallBytes {
		t.Fatalf("recall bounds failed: %+v %v", selected, err)
	}
	reasons := map[string]string{}
	for _, excluded := range selected.Excluded {
		reasons[excluded.ID] = excluded.Reason
	}
	if len(reasons) != 2 || reasons["a-large"] != "byte_limit" || reasons["note-12"] != "entry_limit" {
		t.Fatalf("bound exclusions lost: %+v", reasons)
	}
	for _, entry := range selected.Entries {
		if !strings.HasPrefix(entry.Content, "photo observation ") {
			t.Fatal("a note was silently truncated")
		}
	}
}
