package screen

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

var briefCheckLines = map[string][]string{
	"en": {"What I'll make: A page that lists the books in my shop", "Who it's for: My customers", "Done when: The page opens · The list shows every book",
		"Left for later: Phone view", "What you chose: Audience: Just me", "What I decided: One page, sorted by title"},
	"ko": {"만들 것: 가게 책 목록을 보여 주는 페이지", "쓸 사람: 가게 손님", "이렇게 확인해요: 페이지가 열려요 · 모든 책이 보여요",
		"다음으로 미룬 것: 휴대폰 화면", "정해 주신 것: 보는 사람: 나만", "제가 정한 것: 한 페이지, 제목 순"},
}

func briefCheckState(t *testing.T, lang, choice string, more bool) (*Model, view.State) {
	t.Helper()
	m, _, _, state := gateFixture(t, lang)
	q := state.Questions["a"]
	q.Display = p.Display{Title: m.words("Did I get this right?", "제가 이해한 게 맞나요?"), Doing: strings.Join(briefCheckLines[lang], "\n")}
	q.Choices, q.Required = []p.Choice{{ID: choice, Label: m.words("Yes, go ahead", "맞아요, 시작해 주세요")}}, true
	state.Questions[q.ID], state.Approvals, state.Order = q, nil, state.Order[1:]
	item := state.Items[state.Order[0]]
	item.Display = q.Display
	state.Items[item.ID] = item
	if more {
		next := q
		next.ID, next.Revision, next.SHA256 = "b", q.Revision+1, "next-digest"
		state.Questions[next.ID] = next
	}
	return m, state
}

func briefCheckCardRows(t *testing.T, choice string, more bool) (*Model, []string) {
	t.Helper()
	m, state := briefCheckState(t, "en", choice, more)
	m.Update(state)
	if want := map[bool]int{false: 1, true: 2}[more]; len(m.gates.queue) != want || m.gates.front().id != "a" {
		t.Fatalf("queue %d cards, want %d with the brief check first", len(m.gates.queue), want)
	}
	rows := m.card(40)
	for k, row := range rows {
		rows[k] = strings.TrimRight(ansi.Strip(row), " ")
	}
	return m, rows
}

func briefCheckBodyRow(row string) (string, bool) {
	text, ok := strings.CutPrefix(row, "  ▌ ")
	if !ok {
		text, ok = strings.CutPrefix(row, "  ▌")
	}
	return strings.TrimSpace(strings.TrimSuffix(text, "│")), ok
}

func TestBriefCheckCardKeepsItsLines(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		for _, size := range [][2]int{{80, 24}, {52, 12}} {
			name := fmt.Sprintf("brief-check-%s-%dx%d", lang, size[0], size[1])
			t.Run(name, func(t *testing.T) {
				m, state := briefCheckState(t, lang, p.BriefConfirmChoice, false)
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				m.Update(state)
				lines := strings.Split(ansi.Strip(m.View().Content), "\n")
				for k, l := range lines {
					lines[k] = strings.TrimRight(l, " ")
				}
				frame := strings.Join(lines, "\n")
				checkGolden(t, name, frame)
				if size[0] < 60 {
					return
				}
				rows := map[string]bool{}
				for _, row := range strings.Split(frame, "\n") {
					if text, ok := briefCheckBodyRow(row); ok {
						rows[text] = true
					}
				}
				parsed, ok := parts.ParseBriefLines(strings.Join(briefCheckLines[lang], "\n"))
				if !ok {
					t.Fatal("fixture lines do not parse as a brief")
				}
				for _, line := range parts.BriefCheckRows(m.frame, parsed, m.frame.Block-4) {
					if text := strings.TrimSpace(ansi.Strip(line)); !rows[text] {
						t.Fatalf("brief row %q is not a row of its own:\n%s", text, frame)
					}
				}
			})
		}
	}
}

func TestBriefCheckCardFollowsChoiceID(t *testing.T) {
	m, brief := briefCheckCardRows(t, p.BriefConfirmChoice, false)
	_, other := briefCheckCardRows(t, "go", false)
	parsed, _ := parts.ParseBriefLines(strings.Join(briefCheckLines["en"], "\n"))
	rail := strings.TrimSpace(ansi.Strip(parts.BriefCheckRows(m.frame, parsed, m.frame.Block-4)[0]))
	before := func(rows []string) (string, bool) {
		for k, row := range rows {
			if strings.Contains(row, "Yes, go ahead") && k > 0 {
				return briefCheckBodyRow(rows[k-1])
			}
		}
		t.Fatalf("no choice row:\n%s", strings.Join(rows, "\n"))
		return "", false
	}
	if !strings.Contains(strings.Join(brief, "\n"), rail) || strings.Contains(strings.Join(other, "\n"), rail) {
		t.Fatalf("labeled rows did not follow the choice ID:\n%s\n---\n%s", strings.Join(brief, "\n"), strings.Join(other, "\n"))
	}
	if text, ok := before(brief); !ok || text != "" {
		t.Fatalf("brief check has no blank row before its choices: %q", text)
	}
	if text, ok := before(other); !ok || text == "" {
		t.Fatalf("another card gained a blank row before its choices")
	}
	if brief[0] == other[0] {
		t.Fatalf("the badge did not follow the choice ID: %q", brief[0])
	}
	_, briefTwo := briefCheckCardRows(t, p.BriefConfirmChoice, true)
	_, otherTwo := briefCheckCardRows(t, "go", true)
	if briefTwo[0] != otherTwo[0] {
		t.Fatalf("the badge stayed while another card waits: %q vs %q", briefTwo[0], otherTwo[0])
	}
}
