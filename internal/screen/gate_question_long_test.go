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

func TestLongQuestionCard(t *testing.T) {
	for _, tc := range []struct {
		id, lang string
		display  p.Display
		choices  []p.Choice
	}{
		{"Q1", "ko", p.Display{Title: "멀티플레이 범위", Doing: "주인님, 이번 버전에서 친구들과 어디까지 함께 플레이할 수 있으면 좋을까요?"}, []p.Choice{
			{ID: "online", Label: "방 코드로 2~4인 대전 (추천)", Description: "각자 브라우저에서 같은 방에 참가해, 도시를 사고 통행료를 내며 한 판을 끝까지 플레이합니다."},
			{ID: "local", Label: "한 화면으로 2~4인 대전", Description: "한 기기를 번갈아 쓰며 한 판을 끝까지 플레이합니다."},
			{ID: "demo", Label: "짧은 체험판", Description: "한 화면에서 여러 플레이어의 턴을 번갈아 진행하며 핵심 규칙만 체험합니다."},
			{ID: "delegate", Label: "Biv에게 맡기기", Description: "요청에 가장 잘 맞는 범위를 제가 정합니다."},
		}},
		{"Q5", "ko", p.Display{Title: "Cloudflare 로그인 승인", Doing: "주인님, 가장 최근에 열린 Cloudflare 창에서 `garage-` 도메인을 관리하는 계정으로 로그인과 승인을 마치셨나요?"}, []p.Choice{
			{ID: "approved", Label: "승인 완료 · 배포 계속 (추천)", Description: "로그인이 실제로 완료됐는지 확인한 뒤 새 주소에 배포합니다."},
			{ID: "stop", Label: "지금은 중단", Description: "공개 주소나 기존 도메인 설정을 변경하지 않습니다."},
			{ID: "delegate", Label: "Biv에게 맡기기", Description: "승인이 확인된 경우에만 진행하고, 확인되지 않으면 중단합니다."},
		}},
		{"Q5", "en", p.Display{Title: "Cloudflare sign-in", Doing: "Sir, in the Cloudflare window that opened most recently, did you finish signing in and approving with the account that manages the garage- domain?"}, []p.Choice{
			{ID: "approved", Label: "Approved · continue deployment (Recommended)", Description: "Check that sign-in is complete before deploying to the new address."},
			{ID: "stop", Label: "Stop for now", Description: "Leave the public address and existing domain settings unchanged."},
			{ID: "delegate", Label: "Let Biv decide", Description: "Continue only if approval is confirmed; otherwise stop."},
		}},
	} {
		for _, size := range [][2]int{{80, 24}, {120, 36}} {
			name := fmt.Sprintf("%s-%dx%d", tc.lang, size[0], size[1])
			t.Run(tc.id+"/"+name, func(t *testing.T) {
				m, _, _, state := gateFixture(t, tc.lang)
				q := state.Questions["a"]
				q.Display, q.Choices = tc.display, tc.choices
				state.Questions[q.ID], state.Approvals, state.Order = q, nil, state.Order[1:]
				item := state.Items[state.Order[0]]
				item.Display = q.Display
				state.Items[item.ID] = item
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				m.Update(state)
				frame := ansi.Strip(m.View().Content)
				if tc.id == "Q5" {
					checkGolden(t, "gate-question-long-"+name, frame)
				}

				var prompt []string
				for _, row := range strings.Split(frame, "\n") {
					text, ok := strings.CutPrefix(row, "  ▌ ")
					if !ok {
						continue
					}
					text = strings.TrimSpace(strings.TrimSuffix(text, " │"))
					if strings.HasPrefix(text, "▸") {
						break
					}
					if strings.HasSuffix(text, "…") {
						t.Fatalf("truncated prompt row: %q", text)
					}
					prompt = append(prompt, text)
				}
				if got := strings.Join(prompt, " "); got != tc.display.Doing {
					t.Fatalf("prompt rows %q do not reproduce %q", prompt, tc.display.Doing)
				}
				label, _ := parts.ChoiceLabel(q.Choices[0].Label)
				if !strings.Contains(frame, "▸ ● "+label) {
					t.Fatalf("selected choice %q not visible", label)
				}

				press(m, tea.KeyDown, false)
				rows := m.card(5)
				y := m.gates.front().cursorY
				if y != 1 || !strings.Contains(ansi.Strip(rows[y]), "▸ ● "+q.Choices[1].Label) {
					t.Fatalf("selected choice not on cursor row %d: %q", y, rows)
				}
			})
		}
	}
}
