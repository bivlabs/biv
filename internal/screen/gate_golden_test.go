package screen

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestGateCardFrames(t *testing.T) {
	for _, lang := range []string{"ko", "en"} {
		for _, size := range [][2]int{{80, 24}, {120, 36}} {
			for _, kind := range []string{"approval", "armed", "question"} {
				m, _, now, s := gateFixture(t, lang)
				a := s.Approvals["z"]
				switch kind {
				case "armed":
					a.Effect = p.EffectIrreversible
					a.Display = p.Display{Title: m.words("Delete the drafts?", "초안을 삭제할까요?"), Summary: m.words("The old drafts will be deleted. This cannot be undone.", "예전 초안을 삭제해요. 한 번 지우면 되돌릴 수 없어요.")}
					s.Approvals["z"] = a
					i := s.Items[a.Item]
					i.Display = a.Display
					s.Items[a.Item] = i
				case "question":
					s.Approvals = nil
					s.Order = s.Order[1:]
				}
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				m.Update(s)
				m.View()
				if kind == "armed" {
					*now = now.Add(500 * time.Millisecond)
					press(m, tea.KeyEnter, false)
				}
				frame := ansi.Strip(m.View().Content)
				rows := strings.Split(frame, "\n")
				if len(rows) != size[1] {
					t.Fatalf("unexpected height: %d", len(rows))
				}
				for _, row := range rows {
					if ansi.StringWidth(row) > size[0] {
						t.Fatalf("row overflow: %q", row)
					}
				}
				name := fmt.Sprintf("gate-%s-%s-%dx%d", kind, lang, size[0], size[1])
				checkGolden(t, name, frame)
				writeDesignerFrame(t, name, m, frame)
			}
		}
	}
}

func TestApprovalChoiceSurfaces(t *testing.T) {
	m, _, _, state := gateFixture(t, "en")
	m.Update(state)
	t.Setenv("NO_COLOR", "")
	m.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	style := m.frame.Theme
	chip, _, _ := strings.Cut(style.Chip.Render("x"), "x")
	for _, selected := range []int{0, 1} {
		g := m.gates.front()
		g.selected = selected
		for _, armed := range []bool{false, true} {
			g.armed = armed
			rows := m.card(20)
			choices := rows[len(rows)-5 : len(rows)-3]
			if !strings.Contains(choices[selected], style.Accent.Bold(true).Inherit(style.Sel).Render("▸ ● ")) ||
				!strings.Contains(choices[1-selected], style.Ink.Inherit(style.Band).Render("  ○ ")) ||
				!strings.Contains(rows[len(rows)-2], chip) {
				t.Fatalf("incorrect choice or action surface (selected %d, armed %t)", selected, armed)
			}
		}
	}
}

func TestChoiceDescriptionFrames(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		for _, width := range []int{64, 80} {
			for _, kind := range []string{"wrapped", "long"} {
				name := fmt.Sprintf("gate-description-%s-%s-%dx24", kind, lang, width)
				t.Run(name, func(t *testing.T) {
					m, _, _, state := gateFixture(t, lang)
					q := state.Questions["a"]
					desc := m.words("Use a quiet reading layout with enough space between paragraphs to make each page easy to follow.",
						"문단 사이에 여백을 넉넉히 두어 누구나 한 페이지씩 편하게 읽을 수 있는 차분한 구성이에요.")
					if kind == "long" {
						desc += " " + desc
					}
					q.Choices[1].Description = desc
					state.Approvals, state.Order, state.Questions["a"] = nil, state.Order[1:], q
					m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
					m.Update(state)
					press(m, tea.KeyDown, false)

					frame := ansi.Strip(m.View().Content)
					var description []string
					for row := range strings.SplitSeq(frame, "\n") {
						body, ok := strings.CutPrefix(row, "  ▌     ")
						text := strings.TrimSpace(strings.TrimSuffix(body, " │"))
						if !ok || text == "" {
							continue
						}
						if strings.HasSuffix(text, "…") {
							t.Fatalf("truncated description row: %q", text)
						}
						description = append(description, text)
					}
					if got := strings.Join(description, " "); got != desc {
						t.Fatalf("description rows reproduce %q, want %q", got, desc)
					}

					rows := m.card(7)
					y := m.gates.front().cursorY
					if len(rows) != 7 || y != 1 || !strings.Contains(ansi.Strip(rows[y]), "▸ ● "+q.Choices[1].Label) {
						t.Fatalf("selected choice not on cursor row %d: %q", y, rows)
					}
					for i, row := range rows[y+1 : y+3] {
						body, ok := strings.CutPrefix(ansi.Strip(row), "  ▌     ")
						if !ok || i >= len(description) || strings.TrimSpace(strings.TrimSuffix(body, " │")) != description[i] {
							t.Fatalf("short card row %d does not match description row %d: %q", y+1+i, i, row)
						}
					}
					saveFinishingScene(t, name, m)
				})
			}
		}
	}
}
