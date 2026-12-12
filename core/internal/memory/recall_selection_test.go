package memory_test

import (
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestRelatedRecallPrefersSpecificRecentEvidenceWithoutDuplicateCrowding(t *testing.T) {
	snapshot := memory.Snapshot{Entries: []memory.Entry{
		{Key: memory.Key{Scope: "workspace", Workspace: "/work", ID: "old"}, Content: "cedar output uses local", UpdatedAt: time.Unix(1, 0)},
		{Key: memory.Key{Scope: "workspace", Workspace: "/work", ID: "new"}, Content: "Cedar  output uses local", UpdatedAt: time.Unix(3, 0)},
		{Key: memory.Key{Scope: "workspace", Workspace: "/work", ID: "conflict"}, Content: "cedar output uses remote", UpdatedAt: time.Unix(2, 0)},
		{Key: memory.Key{Scope: "workspace", Workspace: "/work", ID: "broad"}, Content: "output report concerns cedar", UpdatedAt: time.Unix(4, 0)},
	}}
	selected, err := memory.SelectRelated(snapshot, "cedar output")
	if err != nil || len(selected.Entries) != 3 || selected.Entries[0].ID != "new" ||
		selected.Entries[1].ID != "conflict" || selected.Entries[2].ID != "broad" ||
		len(selected.Excluded) != 1 || selected.Excluded[0].ID != "old" || selected.Excluded[0].Reason != "duplicate_content" {
		t.Fatalf("new equivalent evidence did not displace a duplicate: %+v %v", selected, err)
	}
}
