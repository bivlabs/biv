package screen

import (
	"slices"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

func outdatedNotes() []p.MemoryControlNote {
	notes := listNotes()
	notes[0].Outdated, notes[0].Newer = parts.MemoryStaleNewerNote, "Use green"
	notes[2].Outdated, notes[2].File = parts.MemoryStaleFileChanged, "Makefile"
	return notes
}

func TestMemoryListShowsOutdatedNotesAsStale(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r := listScreen(t)
		r.notes = outdatedNotes()
		v := openMemoryList(t, m)
		type stale struct {
			on                  bool
			reason, newer, file string
		}
		var got []stale
		for _, row := range v.state.Rows {
			got = append(got, stale{row.Stale, row.StaleReason, row.StaleNewer, row.StaleFile})
		}
		want := []stale{{true, parts.MemoryStaleNewerNote, "Use green", ""}, {}, {true, parts.MemoryStaleFileChanged, "", "Makefile"}, {}}
		if !slices.Equal(got, want) {
			t.Fatalf("stale rows %+v", got)
		}
		if len(r.refs) != 1 || len(r.stops) != 1 || len(r.forgets) != 0 || len(r.restores) != 0 || len(r.keeps) != 0 || eraseState(m).flow != nil {
			t.Fatalf("opening the list did more than read it: %d reads, %d stops, %d forgets, %d restores, %d keeps",
				len(r.refs), len(r.stops), len(r.forgets), len(r.restores), len(r.keeps))
		}
	})
}

func TestMemoryListKeepsAStaleNoteWithOneReread(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r := listScreen(t)
		r.notes = outdatedNotes()
		v := openMemoryList(t, m)
		r.notes = listNotes()
		press(m, tea.KeyEnter, false)
		press(m, tea.KeyRight, false)
		press(m, tea.KeyRight, false)
		if v.state.Action != 3 {
			t.Fatalf("action %d", v.state.Action)
		}
		keep := press(m, tea.KeyEnter, false)
		if press(m, tea.KeyEnter, false) != nil {
			t.Fatal("a second action ran while the keep was in flight")
		}
		runList(m, keep)
		want := []p.MemoryControlForget{{MemoryControlRef: p.MemoryControlRef{Turn: "list-turn", Scope: "user"}, ID: "color", ExpectedRevision: 3}}
		if !slices.Equal(r.keeps, want) || len(r.forgets) != 0 || len(r.restores) != 0 || len(r.refs) != 2 {
			t.Fatalf("keeps %v forgets %v restores %v reads %d", r.keeps, r.forgets, r.restores, len(r.refs))
		}
		row := v.state.Rows[0]
		if slot[memoryListSlot](m).view != v || eraseState(m).flow != nil || row.Stale || row.StaleReason != "" || row.Forgotten ||
			v.state.Action != 0 || v.state.Notice != m.frame.Copy.MemoryList.KeptNotice {
			t.Fatalf("after the keep: row %+v action %d notice %q", row, v.state.Action, v.state.Notice)
		}
	})
}

func TestMemoryListOffersNoKeepOnAFreshRow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r := listScreen(t)
		r.notes = outdatedNotes()
		v := openMemoryList(t, m)
		press(m, tea.KeyDown, false)
		press(m, tea.KeyEnter, false)
		press(m, tea.KeyRight, false)
		press(m, tea.KeyRight, false)
		press(m, tea.KeyRight, false)
		if row := v.state.Rows[v.state.Selected]; v.state.Selected != 1 || row.Stale || v.state.Action != 2 {
			t.Fatalf("selected %d row %+v action %d", v.state.Selected, row, v.state.Action)
		}
		press(m, tea.KeyTab, false)
		if v.state.Action != 1 || len(r.keeps) != 0 {
			t.Fatalf("action %d after wrapping, keeps %v", v.state.Action, r.keeps)
		}
	})
}
