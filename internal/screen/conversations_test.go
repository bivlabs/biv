package screen

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/charmbracelet/x/ansi"
)

type historyPeer struct {
	rows     []p.Thread
	history  map[p.ThreadID]p.ThreadReadResult
	read     []p.ThreadID
	starts   []p.ThreadStartParams
	exported []p.ThreadID
	blobs    []p.BlobRef
	blobErr  error
}

func (c *historyPeer) ListThreads(_ context.Context, q p.ThreadListParams) (p.ThreadListResult, error) {
	if q.Workspace != "" {
		return p.ThreadListResult{}, errors.New("expected all folders")
	}
	if len(c.rows) < 2 {
		return p.ThreadListResult{Threads: c.rows}, nil
	}
	switch q.Cursor {
	case "":
		return p.ThreadListResult{Threads: c.rows[:1], Next: "more"}, nil
	case "more":
		return p.ThreadListResult{Threads: c.rows[1:]}, nil
	default:
		return p.ThreadListResult{}, errPage
	}
}

func (c *historyPeer) ReadThread(_ context.Context, q p.ThreadReadParams) (p.ThreadReadResult, error) {
	c.read = append(c.read, q.Thread)
	r := c.history[q.Thread]
	if len(r.Turns) > 1 {
		if q.Cursor == "" {
			r.Next, r.Turns = "older", r.Turns[:1]
		} else if q.Cursor == "older" {
			r.Turns = r.Turns[1:]
		} else {
			return r, errPage
		}
	}
	return r, nil
}

func (c *historyPeer) StartThread(_ context.Context, q p.ThreadStartParams) (p.ThreadResult, error) {
	c.starts = append(c.starts, q)
	return p.ThreadResult{Thread: p.Thread{ID: "fresh", Workspace: q.Workspace}}, nil
}

func (c *historyPeer) ExportThread(_ context.Context, q p.ThreadExportParams) (p.ThreadExportResult, error) {
	c.exported = append(c.exported, q.Thread)
	return p.ThreadExportResult{Blob: "export-bytes"}, nil
}

func (c *historyPeer) ReadBlob(_ context.Context, ref p.BlobRef, dst io.Writer) error {
	c.blobs = append(c.blobs, ref)
	_, err := io.WriteString(dst, "{\"text\":\"hello\"}\n")
	return errors.Join(c.blobErr, err)
}

func historyFixture(t *testing.T, lang string) (*Model, *historyPeer) {
	t.Helper()
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	now := time.Date(2026, 11, 28, 15, 30, 0, 0, time.UTC)
	m := New(Options{Workspace: t.TempDir(), DraftDir: t.TempDir(), Language: lang,
		Clock: func() time.Time { return now }, Zone: time.FixedZone("local", 9*3600)}, nil)
	c := &historyPeer{history: make(map[p.ThreadID]p.ThreadReadResult)}
	m.threads = c
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for j, state := range []p.TurnState{p.TurnFailed, p.TurnStopped, p.TurnWaiting, p.TurnCompleted, p.TurnRunning} {
		title := []string{"Menu", "Photo album", "Sales totals", "Shop hours", "Window sign"}[j]
		if lang == "ko" {
			title = []string{"메뉴판", "사진 정리", "매출 합계", "가게 영업시간", "창문 안내문"}[j]
		}
		thread := p.Thread{ID: p.ThreadID(fmt.Sprint("hidden-", j)), Workspace: "/work/shop", Title: title,
			Turns: j + 1, LastState: state, UpdatedAt: now.Add(time.Duration(j-4) * time.Hour)}
		c.rows = append(c.rows, thread)
		c.history[thread.ID] = p.ThreadReadResult{Thread: thread}
	}
	return m, c
}

func finishKey(t *testing.T, m *Model, code rune, ctrl bool) {
	t.Helper()
	cmd := press(m, code, ctrl)
	if cmd == nil {
		t.Fatal("missing conversation request")
	}
	m.Update(cmd())
}

func TestConversationListFrames(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		for _, size := range [][2]int{{80, 24}, {120, 36}} {
			for _, kind := range []string{"empty", "several"} {
				name := fmt.Sprintf("list-%s-%s-%dx%d", kind, lang, size[0], size[1])
				t.Run(name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						m, c := historyFixture(t, lang)
						if kind == "empty" {
							c.rows = nil
						}
						m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
						finishKey(t, m, 'r', true)
						v := m.View()
						frame := ansi.Strip(v.Content)
						if !v.AltScreen || strings.Count(frame, "\n")+1 != size[1] || strings.Contains(frame, "hidden-") {
							t.Fatalf("unexpected picker:\n%s", frame)
						}
						for row := range strings.SplitSeq(frame, "\n") {
							if ansi.StringWidth(row) > size[0] {
								t.Fatal(row)
							}
						}
						checkGolden(t, name, frame)
					})
				})
			}
		}
	}
}

func TestConversationNavigationAndDrafts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := historyFixture(t, "en")
		finishKey(t, m, 'n', true)
		m.Update(tea.PasteMsg{Content: "unsent"})
		late := press(m, 'r', true)
		press(m, tea.KeyEscape, false)
		m.Update(late())
		if m.list != nil || m.input.text != "unsent" {
			t.Fatal("dismissed request reopened the list or erased the draft")
		}
		finishKey(t, m, 'r', true)
		m.Update(tea.KeyPressMsg{Code: 's', Text: "S"})
		if frame := m.View().Content; strings.Contains(frame, "Menu") || !strings.Contains(frame, "Shop hours") {
			t.Fatal(frame)
		}
		m.Update(tea.PasteMsg{Content: "ales"})
		press(m, tea.KeyBackspace, false)
		if !strings.Contains(m.View().Content, "Sales totals") || strings.Contains(m.View().Content, "Shop hours") {
			t.Fatal(m.View().Content)
		}
		press(m, tea.KeyEscape, false)
		finishKey(t, m, 'r', true)
		press(m, tea.KeyDown, false)
		press(m, tea.KeyDown, false)
		press(m, tea.KeyUp, false)
		finishKey(t, m, tea.KeyEnter, false)
		if !slices.Equal(c.read, []p.ThreadID{"hidden-3"}) || m.options.Thread != "hidden-3" || m.input.text != "" {
			t.Fatal("wrong destination or draft", c.read, m.options.Thread, m.input.text)
		}
		if saved := New(Options{Thread: "fresh", DraftDir: m.options.DraftDir}, nil); saved.input.text != "unsent" {
			t.Fatal("original draft lost")
		}
	})
}

func TestFirstDraftSurvivesConversationShortcuts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _ := historyFixture(t, "en")
		m.Update(tea.PasteMsg{Content: "unsent first message"})
		if press(m, 'r', true) != nil || m.list != nil || m.input.text != "unsent first message" {
			t.Fatal("history replaced a draft without a thread")
		}
		finishKey(t, m, 'n', true)
		reopened := New(Options{Thread: m.options.Thread, DraftDir: m.options.DraftDir}, nil)
		if m.options.Thread != "fresh" || m.input.text != "unsent first message" || reopened.input.text != m.input.text {
			t.Fatal("creating the first conversation did not keep its draft")
		}
	})
}

func TestNewFromListAndFileOnlyExport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := historyFixture(t, "en")
		m.Update(tea.PasteMsg{Content: "/resume"})
		finishKey(t, m, tea.KeyEnter, false)
		send := press(m, 'n', true)
		if send == nil || press(m, 'n', true) != nil {
			t.Fatal("expected a single new conversation")
		}
		m.Update(send())
		if len(c.starts) != 1 || c.starts[0].RequestKey == "" || c.starts[0].Workspace != m.folder || m.list != nil || m.options.Thread != "fresh" {
			t.Fatal(c.starts, m.options.Thread)
		}
		export := func() {
			m.Update(tea.PasteMsg{Content: "/export"})
			finishKey(t, m, tea.KeyEnter, false)
		}
		export()
		name := strings.TrimPrefix(m.notice, "Saved to ")
		if name == m.notice || !strings.Contains(m.View().Content, name) || filepath.Ext(name) != ".md" {
			t.Fatal(m.notice)
		}
		data, err := os.ReadFile(filepath.Join(m.folder, name))
		if err != nil || string(data) != "{\"text\":\"hello\"}\n" || !slices.Equal(c.exported, []p.ThreadID{"fresh"}) || !slices.Equal(c.blobs, []p.BlobRef{"export-bytes"}) {
			t.Fatal("wrong export", err, string(data), c.exported, c.blobs)
		}
		export()
		second := strings.TrimPrefix(m.notice, "Saved to ")
		if second == name || second == m.notice {
			t.Fatal("second export did not create a separate file", m.notice)
		}
		for _, file := range []string{name, second} {
			path := filepath.Join(m.folder, file)
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatal("export is not private", err)
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != string(data) {
				t.Fatal("successful export was lost", err)
			}
		}
		c.blobErr = errors.New("interrupted")
		export()
		entries, err := os.ReadDir(m.folder)
		if err != nil || len(entries) != 2 || strings.Contains(m.notice, "Saved to") {
			t.Fatal("partial export or false success", entries, err, m.notice)
		}
	})
}

type folderHistory struct{ historyPeer }

func (c *folderHistory) ListThreads(ctx context.Context, q p.ThreadListParams) (p.ThreadListResult, error) {
	page := historyPeer{}
	for _, row := range c.rows {
		if row.Workspace == q.Workspace {
			page.rows = append(page.rows, row)
		}
	}
	return page.ListThreads(ctx, p.ThreadListParams{Cursor: q.Cursor})
}

func TestBareReturnAndVisibleHistoryShortcut(t *testing.T) {
	t.Run("bare", func(t *testing.T) {
		a, b, drafts := t.TempDir(), t.TempDir(), t.TempDir()
		c := &folderHistory{}
		c.history = make(map[p.ThreadID]p.ThreadReadResult)
		for n, folder := range []string{a, a, b} {
			id := p.ThreadID(fmt.Sprint(n))
			row := p.Thread{ID: id, UpdatedAt: time.Unix(int64(n), 0), Workspace: folder}
			turn := p.Turn{ID: "work", Thread: id, State: p.TurnCompleted}
			for j := range n + 2 {
				item := p.ItemID(fmt.Sprintf("%s-%d", id, j))
				turn.Items = append(turn.Items, p.Item{ID: item, Turn: turn.ID, Kind: p.ItemTool,
					State: p.ItemCompleted, Display: p.Display{Done: string(item)}})
			}
			c.rows = append(c.rows, row)
			c.history[id] = p.ThreadReadResult{Thread: row, Turns: []p.Turn{turn}}
			last := New(Options{Thread: id, DraftDir: drafts, Workspace: folder}, nil)
			attachHistory(last, c.history[id])
			remember(last, turn.Items[0].ID)
		}
		for _, tc := range []struct {
			folder string
			id     p.ThreadID
			unread int
		}{{a, "1", 2}, {b, "2", 3}} {
			m := New(Options{Workspace: tc.folder, DraftDir: drafts}, nil)
			m.threads = c
			if err := selectConversation(t.Context(), m); err != nil {
				t.Fatal(err)
			}
			if m.options.Thread != tc.id || len(m.away) != tc.unread || len(c.starts) != 0 {
				t.Fatalf("thread=%s away=%d starts=%d", m.options.Thread, len(m.away), len(c.starts))
			}
			if tc.folder == b {
				m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
				typeKeys(m, "/new")
				finishKey(t, m, tea.KeyEnter, false)
				if m.options.Thread != "fresh" || len(m.away) != 0 || len(c.starts) != 1 || c.starts[0].Workspace != b {
					t.Fatalf("thread=%s away=%d starts=%v", m.options.Thread, len(m.away), c.starts)
				}
			}
		}
	})
	for _, name := range []string{"online", "empty", "offline", "modal", "tiny", "two-row-card", "loading", "repeat", "help", "account", "limits", "detail", "attachment"} {
		t.Run(name, func(t *testing.T) {
			m, gateCalls, _, state := gateFixture(t, "ko")
			c := &historyPeer{rows: []p.Thread{{ID: "first", Title: "first"}, {ID: "second", Title: "second"}}}
			m.threads = c
			m.insert("unfinished")
			m.input.edit("left")
			draft := m.input
			switch name {
			case "empty":
				c.rows = nil
			case "offline":
				m.link = reconnecting
			case "modal", "two-row-card":
				state.Approvals = nil
				m.Update(state)
				if name == "two-row-card" {
					m.Update(tea.WindowSizeMsg{Width: 40, Height: 2})
				}
				g := m.gates.front()
				g.selected = len(g.q.Choices)
				g.text.insert("unfinished answer")
			case "tiny":
				m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
			case "loading":
				m.request = &conversationRequest{action: "/export", cancel: func() {}}
			case "help":
				m.help = true
			case "account":
				m.accounts.phase = choosePlan
			case "limits":
				slot[limitsView](m).open = true
			case "detail":
				m.detail = &detailView{}
			case "attachment":
				m.images = []attachment{{key: "fixture"}}
			}
			before := m.View().Content
			card, request := m.gates.front(), m.request
			key := tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl, IsRepeat: name == "repeat"}
			_, cmd := m.Update(key)
			switch name {
			case "online", "empty", "repeat":
				if cmd == nil || m.list == nil || m.request == nil || m.list.status == "" {
					t.Fatal("missing pending list")
				}
				list, pending := m.list, m.request
				if _, again := m.Update(key); again != nil || m.list != list || m.request != pending || m.View().Content != list.draw(m).Content {
					t.Fatal("second shortcut replaced or hid the loading list")
				}
				m.Update(cmd())
				if len(list.threads) != len(c.rows) || m.list != list {
					t.Fatal("wrong list")
				}
				if len(list.threads) != 0 {
					press(m, tea.KeyDown, false)
				}
				selection := list.selected
				if _, again := m.Update(key); again != nil || m.list != list || list.selected != selection || m.View().Content != list.draw(m).Content {
					t.Fatal("focused list lost its selection or was not visible")
				}
			default:
				if cmd != nil || m.list != nil || m.request != request || m.View().Content == before {
					t.Fatal("blocked shortcut dispatched, changed the pending request or left the frame unchanged")
				}
				if name == "two-row-card" && (press(m, tea.KeyEnter, false) != nil || m.View().Content != before) {
					t.Fatal("Enter acted on a hidden card instead of revealing it")
				}
			}
			if m.input != draft || m.gates.front() != card || len(gateCalls.answers)+len(gateCalls.decisions) != 0 {
				t.Fatal("shortcut changed the draft or card")
			}
			if card != nil && (!card.shown || card.sending || !card.free() || card.text.text != "unfinished answer") {
				t.Fatal("card lost its visible answer")
			}
		})
	}
}
