package goals

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestAARSelfTargetSelection(t *testing.T) {
	at := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	entry := memory.Entry{Key: memory.Key{Scope: "user", ID: "lesson-evidence"}, Revision: 5,
		Content: "Evidence improves reports.", Metadata: &memory.Metadata{
			V: 1, Type: "lesson", Subject: "self", State: "held", Side: "improve"}}
	for _, state := range []string{"held", "active", "unresolved", "retracted", "expired", "erased", "forgotten", "untyped", "other-type", "other-subject"} {
		t.Run(state, func(t *testing.T) {
			candidate := entry
			candidate.Metadata = entry.Metadata.Clone()
			switch state {
			case "held", "active", "unresolved":
				candidate.Metadata.State = state
			case "retracted":
				candidate.Retracted = true
			case "expired":
				candidate.Metadata.ExpiresAt = &at
			case "erased":
				candidate.Erased = true
			case "forgotten":
				candidate.Metadata.Forgotten = true
			case "untyped":
				candidate.Metadata = nil
			case "other-type":
				candidate.Metadata.Type = "fact"
			case "other-subject":
				candidate.Metadata.Subject = ""
			}
			selected, err := AARSelfTargets([]memory.Entry{candidate}, nil, at)
			want := 0
			if state == "held" || state == "active" {
				want = 1
			}
			if err != nil || len(selected) != want {
				t.Fatalf("%s selected %d, want %d: %v", state, len(selected), want, err)
			}
		})
	}
	t.Run("ordering", func(t *testing.T) {
		var entries []memory.Entry
		for i, name := range []string{"lesson-z", "lesson-b", "lesson-a", "lesson-new", "lesson-active"} {
			candidate := entry
			candidate.ID, candidate.Metadata = name, entry.Metadata.Clone()
			if i == 0 {
				candidate.Scope, candidate.Workspace = "workspace", "/project"
			}
			if i >= 3 {
				candidate.Revision = 99
			}
			if i == 4 {
				candidate.Metadata.State = "active"
			}
			entries = append(entries, candidate)
		}
		selected, err := AARSelfTargets(entries, nil, at)
		var names []string
		for _, candidate := range selected {
			names = append(names, candidate.ID)
		}
		if err != nil || !slices.Equal(names, []string{"lesson-new", "lesson-a", "lesson-b", "lesson-z", "lesson-active"}) {
			t.Fatalf("priority order: %v %v", names, err)
		}
	})
	t.Run("count", func(t *testing.T) {
		var entries []memory.Entry
		for i := range 18 {
			candidate := entry
			candidate.ID, candidate.Revision = fmt.Sprintf("lesson-%02d", i), uint64(i+1)
			entries = append(entries, candidate)
		}
		selected, err := AARSelfTargets(entries, map[memory.Key]bool{entries[17].Key: true}, at)
		if err != nil || len(selected) != 16 || selected[0].ID != "lesson-16" || selected[15].ID != "lesson-01" {
			t.Fatalf("deduplicated count bound: %+v %v", selected, err)
		}
	})
	t.Run("bytes-and-stop", func(t *testing.T) {
		first, next, last := entry, entry, entry
		first.ID, first.Revision = "lesson-first", 3
		next.ID, next.Revision = "lesson-next", 2
		last.ID, last.Revision = "lesson-last", 1
		raw, err := json.Marshal([]memory.Entry{first, next})
		if err != nil {
			t.Fatal(err)
		}
		next.Content += strings.Repeat("x", (24<<10)-len(raw))
		selected, err := AARSelfTargets([]memory.Entry{last, next, first}, nil, at)
		encoded, encodeErr := json.Marshal(selected)
		if err != nil || encodeErr != nil || len(selected) != 2 || len(encoded) != 24<<10 {
			t.Fatalf("exact byte boundary: %d %d %v %v", len(selected), len(encoded), err, encodeErr)
		}
		next.Content += "x"
		selected, err = AARSelfTargets([]memory.Entry{last, next, first}, nil, at)
		if err != nil || len(selected) != 1 || selected[0].ID != first.ID {
			t.Fatalf("skipped an oversized record instead of stopping: %+v %v", selected, err)
		}
		first.Content = strings.Repeat("x", 24<<10)
		selected, err = AARSelfTargets([]memory.Entry{first, last}, nil, at)
		if err != nil || len(selected) != 0 {
			t.Fatalf("oversized first record admitted: %+v %v", selected, err)
		}
	})
}
