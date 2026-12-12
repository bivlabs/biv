package screen

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/x/ansi"
)

func TestQuestionAndResultFrames(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		for _, size := range [][2]int{{80, 24}, {120, 36}} {
			for _, scene := range []string{"first", "second", "mid-work", "multiple", "required", "stack", "approval", "irreversible", "done", "needs-fix", "unchecked"} {
				name := fmt.Sprintf("e3-%s-%s-%dx%d", scene, lang, size[0], size[1])
				t.Run(name, func(t *testing.T) {
					m, _, _, s := gateFixture(t, lang)
					m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
					switch scene {
					case "done", "needs-fix", "unchecked":
						line := p.EvidenceLine{Mark: "checked", Text: m.words("I checked how the page looks.", "페이지가 어떻게 보이는지 확인했어요.")}
						ev := &p.EvidenceDetail{Files: []string{"index.html"}}
						i := p.Item{ID: "result", Kind: p.ItemEvidence, State: p.ItemCompleted, Detail: &p.ItemDetail{Evidence: ev}}
						if scene != "unchecked" {
							ev.Bytes = new(int64(12900))
						}
						if scene != "needs-fix" {
							i.Open = &p.ItemOpen{Kind: "page"}
						}
						if scene == "needs-fix" {
							line = p.EvidenceLine{Mark: "failed", Text: m.words("The list did not save.", "목록이 저장되지 않았어요.")}
						}
						if scene == "unchecked" {
							line = p.EvidenceLine{Mark: "unchecked", Text: m.words("The page was not checked.", "페이지를 확인하지 않았어요.")}
						}
						ev.Lines = []p.EvidenceLine{line}
						s = detailState(i)
						m.render = func(i p.Item, l parts.Layout, t theme.Theme) string {
							return (items.Renderer{Evidence: m.frame.Copy.Evidence, Plan: m.frame.Copy.Plan, Language: lang, Open: true}).Render(i, l, t)
						}
					case "approval", "irreversible":
						s.Questions = nil
						s.Order = s.Order[:1]
						if scene == "irreversible" {
							a := s.Approvals["z"]
							a.Effect = p.EffectIrreversible
							a.Display.Title = m.words("Delete the drafts?", "초안을 삭제할까요?")
							a.Display.Summary = m.words("The old drafts will be deleted. This cannot be undone.", "예전 초안을 삭제해요. 한 번 지우면 되돌릴 수 없어요.")
							s.Approvals["z"] = a
							i := s.Items[a.Item]
							i.Display = a.Display
							s.Items[i.ID] = i
						}
					default:
						s.Approvals = nil
						s.Order = s.Order[1:]
						q := s.Questions["a"]
						q.Interview = 1
						q.Choices[0].Description = m.words("A bright background makes each task easy to find.", "밝은 배경에서 할 일을 한눈에 찾을 수 있어요.")
						q.Choices[1].Description = m.words("A dark background is comfortable in the evening.", "저녁에 보기 편한 어두운 배경이에요.")
						q.Choices = append(q.Choices, p.Choice{ID: "delegate", Label: m.words("Let Biv decide", "Biv에게 맡기기")})
						if scene == "mid-work" || scene == "required" {
							q.Interview = 0
						}
						q.Required = scene == "required"
						if q.Required {
							q.Display = p.Display{Title: m.words("Allow this website?", "이 사이트를 허용할까요?"), Doing: "example.org"}
							q.Choices = []p.Choice{{ID: "allow", Label: m.words("Allow", "허용")}, {ID: "deny", Label: m.words("Don't allow", "허용하지 않기")}}
							i := s.Items["style"]
							i.Display = q.Display
							i.Detail = &p.ItemDetail{Computer: &p.ComputerNotice{Event: "site_asked", Subject: "example.org"}}
							s.Items[i.ID] = i
						}
						q.Multiple = scene == "multiple"
						if scene == "stack" {
							q.Interview = 3
							for j, a := range []*p.AnswerDetail{{Labels: []string{m.words("Keep the list (Recommended)", "목록 계속 보관 (추천)")}}, {LeftToBiv: true}} {
								id := p.ItemID(fmt.Sprintf("previous-%d", j))
								title := []string{m.words("Save tasks", "할 일 목록 저장"), m.words("Page layout", "페이지 배치")}[j]
								s.Items[id] = p.Item{ID: id, Turn: q.Turn, Kind: p.ItemQuestion, State: p.ItemCompleted, Display: p.Display{Title: title}, Detail: &p.ItemDetail{Answer: a}}
							}
							s.Order = append([]p.ItemID{"previous-0", "previous-1"}, s.Order...)
						}
						s.Questions["a"] = q
					}
					m.Update(s)
					if scene == "second" {
						press(m, tea.KeyDown, false)
					}
					if scene == "multiple" {
						m.Update(tea.KeyPressMsg{Code: ' ', Text: " "})
					}
					frame := ansi.Strip(m.View().Content)
					rows := strings.Split(frame, "\n")
					if len(rows) != size[1] {
						t.Fatalf("height=%d", len(rows))
					}
					for _, row := range rows {
						if ansi.StringWidth(row) > size[0] {
							t.Fatalf("overflow: %q", row)
						}
					}
					checkGolden(t, name, frame)
					writeDesignerFrame(t, name, m, frame)
				})
			}
		}
	}
}

func TestRequiredQuestionEscape(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		m, r, _, s := gateFixture(t, lang)
		s.Approvals = nil
		q := s.Questions["a"]
		q.Required = true
		s.Questions[q.ID] = q
		m.Update(s)
		m.View()
		if cmd := press(m, tea.KeyEscape, false); cmd != nil || len(r.answers) != 0 || m.gates.front() == nil ||
			!strings.Contains(ansi.Strip(m.View().Content), parts.QuestionWords(lang).Required) {
			t.Fatalf("required question must remain open with a local notice: %s", m.View().Content)
		}
		s.Computer = &p.Computer{Active: true}
		m.Update(s)
		sendKey(t, m, tea.KeyEscape)
		if len(r.answers) != 0 || len(r.pauses) != 1 || !r.pauses[0].Paused {
			t.Fatal("Esc must still pause active computer use, not answer for the person")
		}
		s.Questions = nil
		m.Update(s)
		if strings.Contains(ansi.Strip(m.View().Content), parts.QuestionWords(lang).Required) {
			t.Fatal("notice outlived its question")
		}
	}
}
