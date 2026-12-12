package screen

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
)

func removedFilesWrite(t *testing.T, dir string, thread p.ThreadID) string {
	t.Helper()
	draft, err := draftFile(dir, thread)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(draft), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{draft, draft + ".plan", draft + ".note"} {
		if err := os.WriteFile(name, []byte(filepath.Base(name)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return draft
}

func removedFilesKept(t *testing.T, draft string) []bool {
	t.Helper()
	var kept []bool
	for _, name := range []string{draft, draft + ".plan", draft + ".note"} {
		data, err := os.ReadFile(name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		kept = append(kept, err == nil && string(data) == filepath.Base(name))
	}
	return kept
}

func removedFilesScreen(t *testing.T, removals ...p.ThreadRemoved) *Model {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m, _ := historyFixture(t, "en")
	var s view.State
	if err := s.Reset(p.AttachResult{Mode: p.AttachSnapshot, Seq: 9, Incarnation: "one", Snapshot: &p.Snapshot{Removed: removals}}); err != nil {
		t.Fatal(err)
	}
	m.state = s
	return m
}

func TestRemovedFilesFollowTheConversation(t *testing.T) {
	until := time.Date(2026, 3, 9, 9, 0, 0, 0, time.UTC)
	m := removedFilesScreen(t)
	draft := removedFilesWrite(t, m.options.DraftDir, "a")
	other := removedFilesWrite(t, m.options.DraftDir, "b")
	for i, n := range []p.ThreadRemoved{{State: p.ThreadRemovedRemoved, Until: &until}, {State: p.ThreadRemovedRestored}} {
		n.Thread, n.Seq = "a", uint64(20+i)
		m.state.Removed = append(m.state.Removed, n)
		removedFilesSynced(m)
		if got := removedFilesKept(t, draft); !slices.Equal(got, []bool{true, true, true}) {
			t.Fatalf("after %s: %v", n.State, got)
		}
	}
	m.state.Removed = append(m.state.Removed, p.ThreadRemoved{Change: p.Change{Seq: 30}, Thread: "a", State: p.ThreadRemovedDeleted})
	removedFilesSynced(m)
	if got := removedFilesKept(t, draft); !slices.Equal(got, []bool{false, false, false}) {
		t.Fatalf("left after deletion: %v", got)
	}
	if got := removedFilesKept(t, other); !slices.Equal(got, []bool{true, true, true}) {
		t.Fatalf("another conversation's files: %v", got)
	}
}

func TestRemovedFilesOfAScreenThatWasClosed(t *testing.T) {
	until := time.Date(2026, 3, 9, 9, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	gone, away := removedFilesWrite(t, dir, "gone"), removedFilesWrite(t, dir, "away")
	m := removedFilesScreen(t, p.ThreadRemoved{Thread: "gone", State: p.ThreadRemovedDeleted},
		p.ThreadRemoved{Thread: "away", State: p.ThreadRemovedRemoved, Until: &until})
	m.options.DraftDir = dir
	removedFilesSynced(m)
	if got := removedFilesKept(t, gone); !slices.Equal(got, []bool{false, false, false}) {
		t.Fatalf("a conversation deleted while closed left %v", got)
	}
	if got := removedFilesKept(t, away); !slices.Equal(got, []bool{true, true, true}) {
		t.Fatalf("a removed conversation lost %v", got)
	}
}

func TestRemovedChangeRefreshesTheOpenList(t *testing.T) {
	m := removedFilesScreen(t)
	finishKey(t, m, 'r', true)
	if m.list == nil || m.request != nil {
		t.Fatal("the list did not open")
	}
	m.state.Removed = append(m.state.Removed, p.ThreadRemoved{Change: p.Change{Seq: 17}, Thread: "hidden-1", State: p.ThreadRemovedDeleted})
	cmd := removedFilesSynced(m)
	if cmd == nil || m.request == nil || m.request.action != "/resume" {
		t.Fatal("the open list was not read again")
	}
	m.request = nil
	if removedFilesSynced(m) != nil {
		t.Fatal("the same change was handled twice")
	}
}
