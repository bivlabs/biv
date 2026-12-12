package screen

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

type conversationSearchPeerFake struct {
	*historyPeer
	offered bool
	asked   []p.ThreadSearchParams
}

func (c *conversationSearchPeerFake) ThreadSearchAvailable() bool { return c.offered }

func (c *conversationSearchPeerFake) SearchThreads(_ context.Context, q p.ThreadSearchParams) (p.ThreadSearchResult, error) {
	c.asked = append(c.asked, q)
	return p.ThreadSearchResult{Complete: true, Matches: []p.ThreadMatch{
		{Thread: "hidden-0", Turn: "turn-0", Role: "user", Time: c.rows[0].UpdatedAt, Excerpt: "Please price the " + q.Query + " for the new lunch menu."},
	}}, nil
}

func conversationSearchOpen(t *testing.T, lang string, offered bool) (*Model, *conversationSearchPeerFake) {
	t.Helper()
	m, c := historyFixture(t, lang)
	fake := &conversationSearchPeerFake{historyPeer: c, offered: offered}
	m.threads = fake
	finishKey(t, m, 'r', true)
	return m, fake
}

func conversationSearchRows(m *Model) []p.ThreadID {
	var ids []p.ThreadID
	for _, t := range m.list.matches() {
		ids = append(ids, t.ID)
	}
	return ids
}

func TestConversationSearchFindsWhatWasSaid(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, fake := conversationSearchOpen(t, "en", true)
		_, cmd := m.Update(tea.PasteMsg{Content: "invoice"})
		if cmd == nil || len(fake.asked) != 0 {
			t.Fatal("pasting a filter did not ask once")
		}
		m.Update(cmd())
		if !slices.Equal(conversationSearchRows(m), []p.ThreadID{"hidden-0"}) || len(fake.asked) != 1 ||
			fake.asked[0] != (p.ThreadSearchParams{Query: "invoice", Limit: p.ThreadSearchLimit}) {
			t.Fatalf("rows %v, asked %+v", conversationSearchRows(m), fake.asked)
		}
		frame := ansi.Strip(m.View().Content)
		if !strings.Contains(frame, "price the [invoice]") {
			t.Fatal(frame)
		}
		if press(m, tea.KeyDown, false) != nil || len(fake.asked) != 1 {
			t.Fatal("moving the selection asked again")
		}
		finishKey(t, m, tea.KeyEnter, false)
		if !slices.Equal(fake.read, []p.ThreadID{"hidden-0"}) {
			t.Fatal("Enter did not open the found conversation", fake.read)
		}
	})
}

func TestConversationSearchShowsWhoAndWhen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, fake := conversationSearchOpen(t, "en", true)
		_, cmd := m.Update(tea.PasteMsg{Content: "invoice"})
		m.Update(cmd())
		said := parts.ConversationMatch{Role: "user", At: fake.rows[0].UpdatedAt, Now: m.now().In(m.options.Zone),
			Excerpt: "Please price the invoice for the new lunch menu.", Query: "invoice"}
		bare := said
		bare.Role, bare.At = "", time.Time{}
		want := ansi.Strip(parts.ConversationMatchLine(m.frame, said))
		if want == "" || want == ansi.Strip(parts.ConversationMatchLine(m.frame, bare)) {
			t.Fatalf("the fixture match draws no speaker or time: %q", want)
		}
		if frame := ansi.Strip(m.View().Content); !strings.Contains(frame, want) {
			t.Fatalf("the list did not draw who said it and when, want %q:\n%s", want, frame)
		}
	})
}

func TestConversationSearchDropsLateReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, fake := conversationSearchOpen(t, "en", true)
		_, early := m.Update(tea.PasteMsg{Content: "invoi"})
		_, late := m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
		if early == nil || late == nil {
			t.Fatal("each change did not ask")
		}
		m.Update(early())
		if m.list.conversationSearch.hits != nil || len(conversationSearchRows(m)) != 0 {
			t.Fatalf("a reply for an older filter was kept: %v", conversationSearchRows(m))
		}
		reply := late()
		m.Update(reply)
		if !slices.Equal(conversationSearchRows(m), []p.ThreadID{"hidden-0"}) {
			t.Fatalf("current reply: %v", conversationSearchRows(m))
		}
		press(m, tea.KeyEscape, false)
		finishKey(t, m, 'r', true)
		m.Update(tea.PasteMsg{Content: "invoic"})
		m.Update(reply)
		if m.list.conversationSearch.hits != nil || len(fake.asked) != 2 {
			t.Fatal("a reply for a closed list reached the new one")
		}
	})
}

func TestConversationSearchWithoutEngineFeature(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, fake := conversationSearchOpen(t, "en", false)
		if _, cmd := m.Update(tea.PasteMsg{Content: "invoice"}); cmd != nil {
			t.Fatal("asked an engine that does not offer search")
		}
		if press(m, tea.KeyBackspace, false) != nil || len(fake.asked) != 0 || len(conversationSearchRows(m)) != 0 {
			t.Fatalf("asked %d times, rows %v", len(fake.asked), conversationSearchRows(m))
		}
	})
}

func TestConversationSearchFrames(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		for _, size := range [][2]int{{80, 24}, {120, 36}} {
			name := fmt.Sprintf("list-said-%s-%dx%d", lang, size[0], size[1])
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					m, _ := conversationSearchOpen(t, lang, true)
					m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
					_, cmd := m.Update(tea.PasteMsg{Content: "invoice"})
					m.Update(cmd())
					frame := ansi.Strip(m.View().Content)
					if strings.Count(frame, "\n")+1 != size[1] {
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
