package screen

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

type conversationList struct {
	threads  []p.Thread
	filter   editor
	selected int
	status   string

	conversationSearch conversationSearchState
}

func (l *conversationList) populate(threads []p.Thread) {
	l.threads = slices.Clone(threads)
	slices.SortFunc(l.threads, func(a, b p.Thread) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(a.ID, b.ID))
	})
	l.status = ""
}

func (l *conversationList) matches() []p.Thread {
	q := strings.ToLower(l.filter.text)
	if q == "" {
		return l.threads
	}
	var rows []p.Thread
	for _, t := range l.threads {
		if _, found := conversationSearchFound(l, t); found || strings.Contains(strings.ToLower(t.Title), q) {
			rows = append(rows, t)
		}
	}
	return rows
}

func (l *conversationList) typeText(s string) {
	l.filter.insert(strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(ansi.Strip(s)))
	l.selected = 0
}

func listTime(m *Model, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	z := m.options.Zone
	now, t := m.now().In(z), t.In(z)
	switch t.Format(time.DateOnly) {
	case now.Format(time.DateOnly):
		return m.words("Today ", "오늘 ") + t.Format("15:04")
	case now.AddDate(0, 0, -1).Format(time.DateOnly):
		return m.words("Yesterday ", "어제 ") + t.Format("15:04")
	default:
		return t.Format("2006-01-02 15:04")
	}
}

func listState(m *Model, s p.TurnState) string {
	switch s {
	case p.TurnCompleted:
		return m.words("finished", "완료")
	case p.TurnWaiting:
		return m.words("needs you", "응답 대기")
	case p.TurnStopped:
		return m.words("stopped", "중단")
	case p.TurnFailed:
		return m.words("failed", "실패")
	case p.TurnRunning:
		return m.words("working", "진행 중")
	default:
		return ""
	}
}

func listColumn(s string, width int) string {
	s = ansi.Truncate(gateText(s), width, "…")
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

func listMark(f parts.Frame, state p.TurnState, surface lipgloss.Style) string {
	switch state {
	case p.TurnRunning:
		return f.Theme.Accent.Inherit(surface).Render("●")
	case p.TurnWaiting, p.TurnFailed:
		return f.Theme.Warn.Inherit(surface).Render("!")
	case p.TurnCompleted:
		return f.Theme.OK.Inherit(surface).Render("✓")
	default:
		return f.Theme.Faint.Inherit(surface).Render("·")
	}
}

func (l *conversationList) draw(m *Model) tea.View {
	f := m.frame
	v := notifyView(m, tea.NewView(f.TinyNotice()))
	v.AltScreen = true
	if f.Size == parts.Tiny {
		return v
	}
	w := f.Block - 4
	searching := conversationSearchOn(m)
	folderWidth := 0
	titleWidth := w - 33
	if f.Size == parts.Wide {
		folderWidth = w / 4
		titleWidth -= folderWidth + 2 + 14
	}
	var body []string
	focus := l.selected
	rows := l.matches()
	for j, t := range rows {
		title := t.Title
		if title == "" {
			title = m.words("New conversation", "새 대화")
		}
		line := listColumn(title, titleWidth) + "  "
		if folderWidth > 0 {
			line += listColumn(t.Workspace, folderWidth) + "  "
		}
		line += listColumn(listState(m, t.LastState), 10) + " " + listColumn(listTime(m, t.UpdatedAt), 16)
		if f.Size == parts.Wide {
			format := m.words("  %d messages", "  대화 %d회")
			if t.Turns == 1 {
				format = m.words("  %d message", "  대화 %d회")
			}
			line += fmt.Sprintf(format, t.Turns)
		}
		line = strings.TrimRight(line, " ")
		surface := lipgloss.NewStyle()
		if j == l.selected {
			focus = len(body)
			surface = f.Theme.Sel
			line = "▸ " + line
			line = f.Theme.Accent.Bold(true).Inherit(surface).Render(line + strings.Repeat(" ", max(0, w-2-ansi.StringWidth(line))))
		} else {
			line = "  " + line
		}
		body = append(body, listMark(f, t.LastState, surface)+surface.Render(" ")+line)
		if moved := movedRowLine(m, t); moved != "" {
			body = append(body, moved)
		}
		if match, found := conversationSearchFound(l, t); found {
			said := parts.ConversationMatchLine(f, parts.ConversationMatch{Role: match.Role, At: match.Time,
				Now: m.now().In(m.options.Zone), Excerpt: match.Excerpt, Query: l.filter.text})
			if said != "" {
				body = append(body, said)
			}
		}
	}
	if l.status != "" {
		body = append([]string{l.status}, body...)
	} else if len(body) == 0 {
		empty := m.words("No conversations yet.", "아직 대화가 없어요.")
		if l.filter.text != "" && searching {
			empty = m.words("No matching conversations.", "일치하는 대화가 없어요.")
		} else if l.filter.text != "" {
			empty = m.words("No matching titles.", "일치하는 대화 제목이 없어요.")
		}
		body = append(body, empty)
	}
	title := m.words("Conversations", "대화 목록")
	count := fmt.Sprintf("%d", len(rows))
	label := m.words("Filter by title: ", "제목 검색: ")
	if searching {
		label = m.words("Search titles and words: ", "제목과 대화 내용 검색: ")
	}
	query := "› " + label + l.filter.text
	listKeys := m.words("Ctrl+N New", "Ctrl+N 새 대화") + "  " + f.EscHint(f.Copy.Usage.Close)
	hint := m.words("Enter Open  ↑↓ Move", "Enter 열기  ↑↓ 이동") + "  " + listKeys
	footer := []string{f.Theme.Faint.Render(strings.Repeat("─", f.Width)), f.Theme.Dim.Render(ansi.Truncate(query, f.Width, "…"))}
	if len(l.threads) == 0 {
		hint, footer = listKeys, nil
	}
	card, _ := f.Card(title, count, hint, body, focus, f.Height-4, f.Theme.Accent)
	header := append(f.Header(m.words("Resume a conversation", "이전 대화 이어 하기"), "", false), "")
	v.Content = f.Join(header, card, nil, withExitNotice(m, footer), true)
	return v
}
