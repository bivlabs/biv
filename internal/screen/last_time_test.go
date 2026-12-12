package screen

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

var lastTimeNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

type lastTimeCase struct {
	state    p.TurnState
	endedAgo time.Duration
	noTurn   bool
	noThread bool
	named    bool
	words    string
	pictures []p.BlobRef
}

func lastTimeLaunch(t *testing.T, c lastTimeCase) *Model {
	t.Helper()
	t.Setenv("BIV_SCREEN", "")
	t.Setenv("BIV_MOTION", "off")
	folder := t.TempDir()
	if c.words == "" && c.pictures == nil {
		c.words = "Make the shop page"
	}
	peer := &folderHistory{}
	peer.history = make(map[p.ThreadID]p.ThreadReadResult)
	opts := Options{Workspace: folder, DraftDir: t.TempDir(), Language: "en", Clock: func() time.Time { return lastTimeNow }, Zone: time.UTC}
	if !c.noThread {
		row := p.Thread{ID: "t1", Workspace: folder, LastState: c.state, UpdatedAt: lastTimeNow.Add(-c.endedAgo)}
		h := p.ThreadReadResult{Thread: row}
		if !c.noTurn {
			row.Turns, h.Thread.Turns = 1, 1
			end := lastTimeNow.Add(-c.endedAgo)
			turn := p.Turn{ID: "turn1", Thread: "t1", State: c.state, StartedAt: end.Add(-5 * time.Minute)}
			if c.state != p.TurnRunning && c.state != p.TurnWaiting {
				turn.EndedAt = &end
			}
			user := p.Item{ID: "i1", Turn: "turn1", Kind: p.ItemMessage, Role: p.RoleUser, State: p.ItemCompleted, Text: c.words}
			if c.pictures != nil {
				user.Detail = &p.ItemDetail{Blobs: c.pictures}
			}
			turn.Items = []p.Item{user}
			h.Turns = []p.Turn{turn}
		}
		peer.rows = []p.Thread{row}
		peer.history["t1"] = h
		if c.named {
			opts.Thread = "t1"
		}
	}
	m := New(opts, nil)
	m.threads = peer
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if err := selectConversation(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	return m
}

func lastTimeWant(m *Model, did, next string, ended time.Duration) []string {
	f := m.frame
	f.Width = 80
	rows := parts.LastTimeNote(f, parts.LastTimeState{Did: did, Next: next, At: lastTimeNow.Add(-ended), Now: lastTimeNow})
	for i, row := range rows {
		rows[i] = strings.TrimPrefix(row, "  ")
	}
	return rows
}

func TestLastTimeNoteByHowTheTurnEnded(t *testing.T) {
	day := 24 * time.Hour
	done := lastTimeLaunch(t, lastTimeCase{state: p.TurnCompleted, endedAgo: day})
	want := lastTimeWant(done, "Make the shop page", "", day)
	if len(want) == 0 || !slices.Equal(startRows(done, 80), want) {
		t.Fatalf("completed: rows=%q want=%q", startRows(done, 80), want)
	}
	stopped := startRows(lastTimeLaunch(t, lastTimeCase{state: p.TurnStopped, endedAgo: day}), 80)
	failed := startRows(lastTimeLaunch(t, lastTimeCase{state: p.TurnFailed, endedAgo: day}), 80)
	for name, rows := range map[string][]string{"stopped": stopped, "failed": failed} {
		if len(rows) <= len(want) || !slices.Equal(rows[:len(want)], want) {
			t.Fatalf("%s: rows=%q do not extend the completed note %q", name, rows, want)
		}
	}
	if slices.Equal(stopped, failed) {
		t.Fatal("stopped and failed turns show the same Next")
	}
}

func TestLastTimeNoteAbsent(t *testing.T) {
	day := 24 * time.Hour
	for name, c := range map[string]lastTimeCase{
		"ten minutes old":    {state: p.TurnStopped, endedAgo: 10 * time.Minute},
		"fifteen days old":   {state: p.TurnFailed, endedAgo: 15 * day},
		"still running":      {state: p.TurnRunning, endedAgo: day},
		"waiting":            {state: p.TurnWaiting, endedAgo: day},
		"no conversation":    {noThread: true},
		"no turns":           {noTurn: true, endedAgo: day},
		"named conversation": {state: p.TurnStopped, endedAgo: day, named: true},
	} {
		t.Run(name, func(t *testing.T) {
			if rows := startRows(lastTimeLaunch(t, c), 80); len(rows) != 0 {
				t.Fatalf("rows=%q", rows)
			}
		})
	}
}

func TestLastTimeNoteStaysWithItsConversation(t *testing.T) {
	m := lastTimeLaunch(t, lastTimeCase{state: p.TurnStopped, endedAgo: 24 * time.Hour})
	if len(startRows(m, 80)) == 0 {
		t.Fatal("no note at launch")
	}
	attachHistory(m, p.ThreadReadResult{Thread: p.Thread{ID: "other", Workspace: m.options.Workspace}})
	if rows := startRows(m, 80); len(rows) != 0 {
		t.Fatalf("note followed a switch: %q", rows)
	}
}

func TestLastTimeNotePrintsOnce(t *testing.T) {
	m := lastTimeLaunch(t, lastTimeCase{state: p.TurnStopped, endedAgo: 24 * time.Hour})
	want := startRows(m, m.frame.Width)
	if len(want) == 0 {
		t.Fatal("no note at launch")
	}
	m.printing = true
	m.commitFinished()
	m.commitFinished()
	count := 0
	for i := range m.printQueue {
		if slices.Equal(m.printQueue[i:min(len(m.printQueue), i+len(want))], want) {
			count++
		}
	}
	if count != 1 || !m.headerPrinted || len(startRows(m, m.frame.Width)) != 0 {
		t.Fatalf("printed %d times; header=%v; start rows left=%q", count, m.headerPrinted, startRows(m, m.frame.Width))
	}
}

func TestLastTimeNoteForPicturesOnly(t *testing.T) {
	day := 24 * time.Hour
	pictures := []p.BlobRef{"blob1"}
	if rows := startRows(lastTimeLaunch(t, lastTimeCase{state: p.TurnCompleted, endedAgo: day, words: "", pictures: pictures}), 80); len(rows) != 0 {
		t.Fatalf("completed picture-only request shows %q", rows)
	}
	m := lastTimeLaunch(t, lastTimeCase{state: p.TurnStopped, endedAgo: day, pictures: pictures})
	rows := startRows(m, 80)
	if len(rows) == 0 || !slices.Equal(rows, lastTimeWant(m, "", lastTimeRowsNext(m), day)) {
		t.Fatalf("stopped picture-only request shows %q", rows)
	}
}

func lastTimeRowsNext(m *Model) string {
	return m.words("Pick up where it stopped", "멈춘 곳부터 이어서 하기")
}
