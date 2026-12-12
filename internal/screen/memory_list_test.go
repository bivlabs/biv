package screen

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
)

type listRecorder struct {
	available bool
	notes     []p.MemoryControlNote
	listErr   error
	actErr    error
	affected  int
	refs      []p.MemoryControlRef
	stops     []p.TurnID
	forgets   []p.MemoryControlForget
	restores  []p.MemoryControlForget
	keeps     []p.MemoryControlForget
}

func (r *listRecorder) MemoryEraseAvailable() bool { return r.available }
func (r *listRecorder) StopTurn(_ context.Context, q p.TurnStopParams) (p.TurnResult, error) {
	r.stops = append(r.stops, q.Turn)
	return p.TurnResult{}, nil
}
func (r *listRecorder) ListRemembered(_ context.Context, ref p.MemoryControlRef) ([]p.MemoryControlNote, error) {
	r.refs = append(r.refs, ref)
	return slices.Clone(r.notes), r.listErr
}
func (r *listRecorder) ForgetNote(_ context.Context, q p.MemoryControlForget) (p.MemoryControlNote, error) {
	r.forgets = append(r.forgets, q)
	return r.acted(q, true)
}
func (r *listRecorder) RestoreNote(_ context.Context, q p.MemoryControlForget) (p.MemoryControlNote, error) {
	r.restores = append(r.restores, q)
	return r.acted(q, false)
}
func (r *listRecorder) KeepNote(_ context.Context, q p.MemoryControlForget) (p.MemoryControlNote, error) {
	r.keeps = append(r.keeps, q)
	return r.acted(q, false)
}
func (r *listRecorder) acted(q p.MemoryControlForget, forgotten bool) (p.MemoryControlNote, error) {
	if r.actErr != nil {
		return p.MemoryControlNote{}, r.actErr
	}
	return p.MemoryControlNote{MemoryControlKey: p.MemoryControlKey{Scope: q.Scope, ID: q.ID}, Revision: q.ExpectedRevision + 1,
		Forgotten: forgotten, Affected: r.affected}, nil
}

var (
	listMarker = p.TurnResult{Turn: p.Turn{ID: "list-turn", Thread: "thread"}, MemoryList: "all"}
	listSince  = time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	listNow    = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
)

func listKey(scope, id string) p.MemoryControlKey { return p.MemoryControlKey{Scope: scope, ID: id} }

func listNotes() []p.MemoryControlNote {
	return []p.MemoryControlNote{
		{MemoryControlKey: listKey("user", "color"), Revision: 3, Content: "Use blue", Origin: "said", Since: &listSince},
		{MemoryControlKey: listKey("workspace", "tables"), Revision: 2, Content: "Prefers tables", Origin: "worked_out", Since: &listSince,
			Evidence: []string{"tables please", "as a table"}},
		{MemoryControlKey: listKey("workspace", "build"), Revision: 1, Content: "Builds with make", Origin: "seen", Since: &listSince, OnDemand: true},
		{MemoryControlKey: listKey("user", "tone"), Revision: 5, Content: "Be brief", Forgotten: true, Since: &listSince},
	}
}

func listScreen(t *testing.T) (*Model, *listRecorder) {
	t.Helper()
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	m := New(Options{Thread: "thread", Language: "en", DraftDir: t.TempDir(), Zone: time.UTC}, nil)
	m.now = func() time.Time { return listNow }
	r := &listRecorder{available: true, notes: listNotes()}
	slot[memoryListSlot](m).peer = r
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return m, r
}

func runList(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			runList(m, c)
		}
	case memoryListRead, memoryListActed:
		_, next := m.Update(msg)
		runList(m, next)
	}
}

func submitList(m *Model, result p.TurnResult) tea.Cmd {
	_, cmd := m.Update(submitResult{start: &p.TurnStartParams{RequestKey: "list", Thread: "thread"}, result: result, incarnation: m.state.Incarnation})
	return cmd
}

func openMemoryList(t *testing.T, m *Model) *memoryList {
	t.Helper()
	runList(m, submitList(m, listMarker))
	v := slot[memoryListSlot](m).view
	if v == nil || v.state.Loading {
		t.Fatal("the list did not open")
	}
	return v
}

func listKeys(v *memoryList) []p.MemoryControlKey {
	var keys []p.MemoryControlKey
	for _, n := range v.notes {
		keys = append(keys, n.MemoryControlKey)
	}
	return keys
}

func lookFrame(m *Model, s parts.MemoryListState) string {
	f := m.frame
	f.Spin = m.spin
	s.Now = listNow
	return f.MemoryListFrame("", false, s, "")
}

func TestMemoryListOpensFromTheListTurnAndStopsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r := listScreen(t)
		cmd := submitList(m, listMarker)
		v := slot[memoryListSlot](m).view
		if v == nil || !v.state.Loading || m.View().Content != lookFrame(m, parts.MemoryListState{Loading: true}) {
			t.Fatal("the marker did not open the loading list")
		}
		runList(m, cmd)
		if !slices.Equal(r.refs, []p.MemoryControlRef{{Turn: "list-turn", Scope: "all"}}) || !slices.Equal(r.stops, []p.TurnID{"list-turn"}) {
			t.Fatalf("reads %v stops %v", r.refs, r.stops)
		}
		want := []parts.MemoryRow{
			{Text: "Use blue", Origin: "said", Scope: "user", Since: listSince, Always: true},
			{Text: "Prefers tables", Origin: "worked_out", Scope: "workspace", Since: listSince, Evidence: []string{"tables please", "as a table"}, Always: true},
			{Text: "Builds with make", Origin: "seen", Scope: "workspace", Since: listSince},
			{Text: "Be brief", Scope: "user", Since: listSince, Always: true, Forgotten: true},
		}
		if v.state.Loading || !reflect.DeepEqual(v.state.Rows, want) {
			t.Fatalf("rows %+v", v.state.Rows)
		}
		if m.View().Content != lookFrame(m, parts.MemoryListState{Rows: want}) {
			t.Fatal("the frame is not the look's frame for the list")
		}
	})
}

func TestMemoryListOpensOnlyForAFreshListTurn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, *Model, *listRecorder) p.TurnResult
	}{
		{"no-marker", func(*testing.T, *Model, *listRecorder) p.TurnResult { return p.TurnResult{Turn: listMarker.Turn} }},
		{"unavailable", func(_ *testing.T, _ *Model, r *listRecorder) p.TurnResult { r.available = false; return listMarker }},
		{"offline", func(_ *testing.T, m *Model, _ *listRecorder) p.TurnResult { m.link = lost; return listMarker }},
		{"erase-card-open", func(t *testing.T, m *Model, _ *listRecorder) p.TurnResult {
			slot[eraseSlot](m).peer = &eraseRecorder{available: true, preview: p.MemoryErasePreview{SHA256: "digest",
				ExpiresAt: listNow.Add(time.Minute), Keys: []p.MemoryControlKey{listKey("user", "color")}}}
			openErase(t, m)
			if slot[eraseSlot](m).flow == nil {
				t.Fatal("the erase card did not open")
			}
			return listMarker
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, r := listScreen(t)
				runList(m, submitList(m, tc.setup(t, m, r)))
				if slot[memoryListSlot](m).view != nil || len(r.refs)+len(r.stops) != 0 {
					t.Fatalf("opened: reads %v stops %v", r.refs, r.stops)
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		m, r := listScreen(t)
		m.Update(submitResult{start: &p.TurnStartParams{RequestKey: "list", Thread: "thread"}, result: listMarker, incarnation: "earlier"})
		if slot[memoryListSlot](m).view != nil || len(r.refs)+len(r.stops) != 0 {
			t.Fatal("a reply from an earlier connection opened the list")
		}
	})
}

func TestMemoryListMovesKeepTheSelectionInView(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r := listScreen(t)
		r.notes = nil
		for i := range 30 {
			r.notes = append(r.notes, p.MemoryControlNote{MemoryControlKey: listKey("user", fmt.Sprint(i)), Revision: 1,
				Content: fmt.Sprintf("note %d", i), Origin: "said", Since: &listSince})
		}
		v := openMemoryList(t, m)
		visible := func(step string) {
			t.Helper()
			s := v.state
			s.Now = listNow
			top, count := m.frame.MemoryListVisible(s, "")
			if count >= len(s.Rows) || s.Top != top || s.Selected < top || s.Selected >= top+count {
				t.Fatalf("%s: selected %d top %d, visible %d from %d", step, s.Selected, s.Top, count, top)
			}
		}
		for range 29 {
			press(m, tea.KeyDown, false)
			visible("down")
		}
		if v.state.Selected != 29 || v.state.Top == 0 {
			t.Fatalf("down to the end: selected %d top %d", v.state.Selected, v.state.Top)
		}
		press(m, tea.KeyHome, false)
		visible("home")
		press(m, tea.KeyPgDown, false)
		visible("pgdown")
		_, page := m.frame.MemoryListVisible(parts.MemoryListState{Rows: v.state.Rows, Now: listNow}, "")
		if v.state.Selected != page {
			t.Fatalf("a page down moved to %d; a page holds %d", v.state.Selected, page)
		}
		press(m, tea.KeyEnd, false)
		visible("end")
		press(m, tea.KeyPgUp, false)
		visible("pgup")
		if v.state.Selected != 29-page {
			t.Fatalf("a page up moved to %d", v.state.Selected)
		}
		press(m, tea.KeyUp, false)
		visible("up")
	})
}

func TestMemoryListForgetsARowInPlace(t *testing.T) {
	for _, affected := range []int{0, 2} {
		t.Run(fmt.Sprint(affected), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, r := listScreen(t)
				r.affected = affected
				v := openMemoryList(t, m)
				notes := listNotes()
				color := notes[0]
				color.Revision, color.Forgotten = 4, true
				r.notes = []p.MemoryControlNote{{MemoryControlKey: listKey("workspace", "habit"), Revision: 1, Content: "Short replies", Origin: "worked_out"},
					notes[2], color, notes[3]}
				press(m, tea.KeyEnter, false)
				press(m, tea.KeyRight, false)
				if v.state.Action != 2 {
					t.Fatalf("action %d", v.state.Action)
				}
				forget := press(m, tea.KeyEnter, false)
				press(m, tea.KeyEnter, false)
				if press(m, tea.KeyEnter, false) != nil {
					t.Fatal("a second action ran while the first was in flight")
				}
				runList(m, forget)
				if !slices.Equal(r.forgets, []p.MemoryControlForget{{MemoryControlRef: p.MemoryControlRef{Turn: "list-turn", Scope: "user"}, ID: "color", ExpectedRevision: 3}}) ||
					len(r.restores) != 0 {
					t.Fatalf("forgets %v restores %v", r.forgets, r.restores)
				}
				wantKeys := []p.MemoryControlKey{listKey("workspace", "habit"), listKey("user", "color"), listKey("workspace", "build"), listKey("user", "tone")}
				if len(r.refs) != 2 || !slices.Equal(listKeys(v), wantKeys) {
					t.Fatalf("reads %d, rows %v", len(r.refs), listKeys(v))
				}
				if row := v.state.Rows[v.state.Selected]; v.state.Selected != 1 || !row.Forgotten || row.Text != "Use blue" || v.state.Action != 0 ||
					v.state.Notice != m.frame.Copy.MemoryList.ForgotSummary(affected) {
					t.Fatalf("selected %d row %+v notice %q", v.state.Selected, row, v.state.Notice)
				}
				press(m, tea.KeyDown, false)
				if v.state.Notice != "" {
					t.Fatal("the notice stayed after a move")
				}
			})
		})
	}
}

func TestMemoryListBringsARowBack(t *testing.T) {
	for _, affected := range []int{0, 2} {
		t.Run(fmt.Sprint(affected), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, r := listScreen(t)
				r.affected = affected
				v := openMemoryList(t, m)
				press(m, tea.KeyEnd, false)
				press(m, tea.KeyEnter, false)
				press(m, tea.KeyRight, false)
				press(m, tea.KeyTab, false)
				if v.state.Action != 1 {
					t.Fatalf("a forgotten row offers one action; focus %d", v.state.Action)
				}
				notes := listNotes()
				notes[3].Revision, notes[3].Forgotten = 6, false
				r.notes = notes
				runList(m, press(m, tea.KeyEnter, false))
				if !slices.Equal(r.restores, []p.MemoryControlForget{{MemoryControlRef: p.MemoryControlRef{Turn: "list-turn", Scope: "user"}, ID: "tone", ExpectedRevision: 5}}) ||
					len(r.forgets) != 0 || len(r.refs) != 2 {
					t.Fatalf("restores %v forgets %v reads %d", r.restores, r.forgets, len(r.refs))
				}
				if row := v.state.Rows[3]; row.Forgotten || v.state.Notice != m.frame.Copy.MemoryList.BroughtBackSummary(affected) || v.state.Selected != 3 {
					t.Fatalf("row %+v notice %q selected %d", row, v.state.Notice, v.state.Selected)
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		m, r := listScreen(t)
		v := openMemoryList(t, m)
		press(m, tea.KeyEnd, false)
		press(m, tea.KeyEnter, false)
		m.Update(press(m, tea.KeyEnter, false)())
		if row := v.state.Rows[3]; row.Forgotten || v.notes[3].Revision != 6 || len(r.refs) != 1 {
			t.Fatalf("before the fresh read the row is not the reply's: %+v", row)
		}
	})
}

func TestMemoryListChangeClosesAndSendsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r := listScreen(t)
		openMemoryList(t, m)
		press(m, tea.KeyEnter, false)
		press(m, tea.KeyEnter, false)
		if slot[memoryListSlot](m).view != nil || len(r.forgets)+len(r.restores) != 0 || len(r.refs) != 1 || m.sending ||
			m.notice != m.frame.Copy.MemoryList.ChangeNotice {
			t.Fatalf("view %v forgets %v restores %v notice %q", slot[memoryListSlot](m).view, r.forgets, r.restores, m.notice)
		}
	})
}

func TestMemoryListFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r := listScreen(t)
		r.listErr = fmt.Errorf("lost")
		runList(m, submitList(m, listMarker))
		if slot[memoryListSlot](m).view != nil || m.notice != m.frame.Copy.MemoryList.UnavailableNote || len(r.stops) != 1 {
			t.Fatalf("view %v notice %q stops %v", slot[memoryListSlot](m).view, m.notice, r.stops)
		}
	})
	for _, tc := range []struct {
		name string
		err  error
		want func(*Model) string
	}{
		{"conflict", &p.Error{Code: p.CodeBiv, Message: "fixture", Data: &p.ErrorData{Kind: p.ErrConflict}}, requestFailed},
		{"refused", &p.Error{Code: p.CodeBiv, Message: "fixture", Data: &p.ErrorData{Kind: p.ErrRefused, Message: "fixture reason"}},
			func(*Model) string { return gateText("fixture reason") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, r := listScreen(t)
				v := openMemoryList(t, m)
				r.actErr = tc.err
				press(m, tea.KeyEnter, false)
				press(m, tea.KeyRight, false)
				runList(m, press(m, tea.KeyEnter, false))
				if slot[memoryListSlot](m).view != v || len(r.forgets) != 1 || len(r.refs) != 2 || v.busy ||
					v.state.Rows[0].Forgotten || v.state.Notice != tc.want(m) {
					t.Fatalf("view %v forgets %d reads %d notice %q", slot[memoryListSlot](m).view, len(r.forgets), len(r.refs), v.state.Notice)
				}
			})
		})
	}
}

func TestMemoryListEscAndHeldEnter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r := listScreen(t)
		v := openMemoryList(t, m)
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true})
		if v.state.Action != 0 {
			t.Fatal("a held Enter opened the actions")
		}
		press(m, tea.KeyEnter, false)
		press(m, tea.KeyRight, false)
		if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true}); cmd != nil || len(r.forgets) != 0 {
			t.Fatal("a held Enter ran an action")
		}
		press(m, tea.KeyEscape, false)
		if slot[memoryListSlot](m).view != v || v.state.Action != 0 {
			t.Fatal("Esc did not close the actions first")
		}
		press(m, tea.KeyEscape, false)
		if slot[memoryListSlot](m).view != nil || len(r.forgets)+len(r.restores) != 0 {
			t.Fatal("Esc did not close the list")
		}
	})
}

func TestStoppedNoticeIsSuppressedForTheListTurn(t *testing.T) {
	for _, tc := range []struct {
		turn p.TurnID
		want actionKind
	}{{"list-turn", ""}, {"other-turn", workStopped}} {
		t.Run(string(tc.turn), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, _ := listScreen(t)
				openMemoryList(t, m)
				m.action, m.stopTarget, m.stopSession = stopRequested, tc.turn, m.state.Incarnation
				var s view.State
				s.LastTerminal.ID, s.LastTerminal.State = tc.turn, p.TurnStopped
				m.Update(s)
				if m.action != tc.want || m.stopTarget != "" {
					t.Fatalf("action %q target %q", m.action, m.stopTarget)
				}
			})
		})
	}
}
