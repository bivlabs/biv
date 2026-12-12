package screen

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

var briefWaysLabels = map[string][]string{
	"en": {"What I'll make", "Who it's for", "Done when", "How I'll do it", "Other ways", "Left for later", "What you chose", "What I decided"},
	"ko": {"만들 것", "쓸 사람", "이렇게 확인해요", "이렇게 만들어요", "다른 방법", "다음으로 미룬 것", "정해 주신 것", "제가 정한 것"},
}

func briefWaysLines(lang string) []string {
	word := []rune(map[string]string{"en": "plan ", "ko": "계획 "}[lang])
	runs := func(n int) string {
		out := make([]rune, n)
		for k := range out {
			out[k] = word[k%len(word)]
		}
		out[n-1] = word[0]
		return string(out)
	}
	way := runs(80) + " (" + runs(120) + ")"
	values := []string{"A page that lists the books in my shop", "My customers", "The page opens · The list shows every book",
		way + " · " + runs(160), way + " · " + way, "Phone view", "Audience: Just me", "One page, sorted by title"}
	lines := make([]string, len(values))
	for k, v := range values {
		lines[k] = briefWaysLabels[lang][k] + ": " + v
	}
	return lines
}

func TestBriefWaysCardKeepsEveryRow(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		for _, size := range [][2]int{{80, 24}, {64, 24}} {
			t.Run(fmt.Sprintf("%s-%dx%d", lang, size[0], size[1]), func(t *testing.T) {
				m, _, _, state := gateFixture(t, lang)
				q := state.Questions["a"]
				q.Display = p.Display{Title: m.words("Did I get this right?", "제가 이해한 게 맞나요?"), Doing: strings.Join(briefWaysLines(lang), "\n")}
				q.Choices, q.Required = []p.Choice{{ID: p.BriefConfirmChoice, Label: m.words("Yes, go ahead", "맞아요, 시작해 주세요")}}, true
				state.Questions[q.ID], state.Approvals, state.Order = q, nil, state.Order[1:]
				item := state.Items[state.Order[0]]
				item.Display = q.Display
				state.Items[item.ID] = item
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				m.Update(state)
				frame := ansi.Strip(m.View().Content)
				rows := map[string]bool{}
				for _, row := range strings.Split(frame, "\n") {
					if text, ok := briefCheckBodyRow(strings.TrimRight(row, " ")); ok {
						rows[text] = true
					}
				}
				parsed, ok := parts.ParseBriefLines(q.Display.Doing)
				if !ok || len(parsed) != len(briefWaysLabels[lang]) {
					t.Fatalf("the fullest card parsed as %d rows, ok=%t", len(parsed), ok)
				}
				for _, line := range parts.BriefCheckRows(m.frame, parsed, m.frame.Block-4) {
					if text := strings.TrimSpace(ansi.Strip(line)); !rows[text] {
						t.Fatalf("brief row %q is not on the screen:\n%s", text, frame)
					}
				}
				for _, label := range briefWaysLabels[lang] {
					if !strings.Contains(frame, label) {
						t.Fatalf("labeled row %q left the screen:\n%s", label, frame)
					}
				}
				if !strings.Contains(frame, m.words("Yes, go ahead", "맞아요, 시작해 주세요")) {
					t.Fatalf("the fullest card lost its choice:\n%s", frame)
				}
			})
		}
	}
}
