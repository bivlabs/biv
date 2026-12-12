package screen

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/charmbracelet/x/ansi"
)

func TestFoldDetailTookOnlyWhenKnown(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	at := time.Date(2025, 1, 14, 12, 0, 0, 0, time.Local)
	steps := fileEdits("en")[:2]
	took := map[p.ItemID]int64{steps[1].ID: 1500}
	c, calls := detailPeerWithTimes(t, nil, func(q p.ItemTimesParams) (p.ItemTimesResult, *p.Error) {
		var reply p.ItemTimesResult
		for _, id := range q.Items {
			reply.Times = append(reply.Times, p.ItemTime{Item: id, At: at.UTC(), DurationMS: took[id]})
		}
		return reply, nil
	}, false)
	m := New(Options{Connection: c, Language: "en", Workspace: t.TempDir()}, nil)
	m.accounts.checked = true
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 36})
	state := detailState(steps...)
	state.TurnThreads = map[p.TurnID]p.ThreadID{"turn": "fixture"}
	m.Update(state)
	cmd := press(m, 'o', true)
	if cmd == nil || m.detail == nil {
		t.Fatal("missing detail load")
	}
	m.Update(cmd())
	assertTimeRequests(t, calls, steps)

	f := m.frame
	head := items.MemberDetail(steps[0], f, p.ItemTime{At: at}, false)
	member := items.MemberDetail(steps[1], f, p.ItemTime{At: at, DurationMS: took[steps[1].ID]}, true)
	if want := append(append(slices.Clone(head), ""), member...); !slices.Equal(m.detail.rows, want) {
		t.Fatalf("detail rows:\n%s\nwant:\n%s", strings.Join(m.detail.rows, "\n"), strings.Join(want, "\n"))
	}
	if slices.Equal(member, items.MemberDetail(steps[1], f, p.ItemTime{At: at}, true)) {
		t.Fatal("a known duration drew the same rows as none")
	}
}

func TestFoldDetailTookFitsWidth(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	at := time.Date(2025, 1, 14, 23, 59, 59, 0, time.Local)
	longest := p.ItemTime{At: at, DurationMS: int64(time.Hour/time.Millisecond) - 1}
	for _, lang := range []string{"en", "ko"} {
		step := fileEdits(lang)[0]
		step.Display.Done = strings.Repeat("w", 70)
		if lang == "ko" {
			step.Display.Done = strings.Repeat("가", 40)
		}
		for _, size := range [][2]int{{68, 24}, {80, 36}, {120, 36}} {
			m := New(Options{Language: lang, Workspace: t.TempDir()}, nil)
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			withTook := items.MemberDetail(step, m.frame, longest, true)
			clockOnly := items.MemberDetail(step, m.frame, p.ItemTime{At: at}, true)
			for _, row := range withTook {
				if w := ansi.StringWidth(row); w > size[0] {
					t.Errorf("%s %dx%d: %d cells exceed %d: %q", lang, size[0], size[1], w, size[0], row)
				}
			}
			if a, b := foldTookHeadingRows(withTook), foldTookHeadingRows(clockOnly); a > b+1 || len(withTook) > len(clockOnly)+1 {
				t.Errorf("%s %dx%d: heading %d rows (clock only %d), detail %d rows (clock only %d)", lang, size[0], size[1], a, b, len(withTook), len(clockOnly))
			}
		}
	}
}

func foldTookHeadingRows(rows []string) int {
	if n := slices.Index(rows, ""); n >= 0 {
		return n
	}
	return len(rows)
}
