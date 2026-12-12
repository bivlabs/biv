package present

import (
	"strconv"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/protocol"
)

func memoryUsedEntry(id, typ string, change func(*memory.Metadata)) memory.Entry {
	meta := &memory.Metadata{V: memory.TypedVersion, Type: typ, Kind: "observed", State: "active"}
	if change != nil {
		change(meta)
	}
	return memory.Entry{Key: memory.Key{Scope: "workspace", Workspace: "/work", ID: id}, Metadata: meta}
}

func memoryUsedProjection(entries ...memory.Entry) core.Event {
	return core.Event{Kind: "memory_projection", Memory: &core.MemoryProjection{Entries: entries}}
}

func memoryUsedItems(turn protocol.Turn) []protocol.Item {
	var out []protocol.Item
	for _, item := range turn.Items {
		if item.Detail != nil && item.Detail.MemoryUsed != nil {
			out = append(out, item)
		}
	}
	return out
}

func TestMemoryUsedCountsOnlyRelatedNotes(t *testing.T) {
	projection := memoryUsedProjection(
		memoryUsedEntry("fact-editor", "fact", nil),
		memoryUsedEntry("lesson-tables", "lesson", func(m *memory.Metadata) {
			m.Kind, m.Presumption = "inferred", &memory.Presumption{Sessions: []string{"a", "b"}, ConfirmedIn: "b"}
		}),
		memoryUsedEntry("preference-tables", "preference", nil),
		memoryUsedEntry("lesson-self", "lesson", func(m *memory.Metadata) { m.Subject = "self" }),
		memoryUsedEntry("handoff-next", "handoff", nil),
		memory.Entry{Key: memory.Key{Scope: "user", ID: "note"}, Metadata: &memory.Metadata{Kind: "explicit", State: "active"}})
	for _, tc := range []struct {
		lang  Lang
		words *phrases
	}{{English, &en}, {Korean, &ko}} {
		turn, _ := checked(t, tc.lang, journal(state(core.Running), projection, state(core.Completed)))
		used := memoryUsedItems(turn)
		want := strings.ReplaceAll(tc.words[memoryUsedMany].Title, "#1", "2")
		if len(used) != 1 || used[0].Kind != protocol.ItemNotice || used[0].State != protocol.ItemCompleted ||
			used[0].Detail.MemoryUsed.Count != 2 || used[0].Display.Title != want || used[0].ID != turn.Items[0].ID {
			t.Fatalf("%s: %+v", tc.lang, used)
		}
	}
}

func TestMemoryUsedOncePerTurn(t *testing.T) {
	fact, decision := memoryUsedEntry("fact-editor", "fact", nil), memoryUsedEntry("decision-db", "decision", nil)
	events := journal(state(core.Running), memoryUsedProjection(fact), memoryUsedProjection(fact, decision),
		memoryUsedProjection(fact), state(core.Completed))
	turn, _ := checked(t, English, events)
	if used := memoryUsedItems(turn); len(used) != 1 || used[0].Detail.MemoryUsed.Count != 2 ||
		used[0].Display.Title != strings.ReplaceAll(en[memoryUsedMany].Title, "#1", strconv.Itoa(2)) {
		t.Fatalf("one line for the turn: %+v", used)
	}
	p := NewRun(English, nil)
	var counts []int
	var kinds []ChangeKind
	for _, e := range events {
		for _, c := range p.Apply(e) {
			if c.Item != nil && c.Item.Detail != nil && c.Item.Detail.MemoryUsed != nil {
				kinds, counts = append(kinds, c.Kind), append(counts, c.Item.Detail.MemoryUsed.Count)
			}
		}
	}
	want := []ChangeKind{ItemStarted, ItemCompleted, ItemUpdated}
	if len(kinds) != len(want) || kinds[0] != want[0] || kinds[1] != want[1] || kinds[2] != want[2] ||
		counts[0] != 1 || counts[1] != 1 || counts[2] != 2 {
		t.Fatalf("changes %v counts %v", kinds, counts)
	}
}

func TestMemoryUsedNoneWhenNothingRelated(t *testing.T) {
	turn, _ := checked(t, Korean, journal(state(core.Running),
		memoryUsedProjection(memoryUsedEntry("preference-tables", "preference", nil), memoryUsedEntry("handoff-next", "handoff", nil)),
		memoryUsedProjection(), core.Event{Kind: "memory_projection"}, state(core.Completed)))
	if used := memoryUsedItems(turn); len(used) != 0 || len(turn.Items) != 0 {
		t.Fatalf("a turn without related notes: %+v", turn.Items)
	}
}
