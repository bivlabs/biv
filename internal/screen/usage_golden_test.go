package screen

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func TestSubscriptionAndComputerFrames(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	now := time.Date(2026, 11, 28, 14, 0, 0, 0, time.FixedZone("local", 9*3600))
	reset, weekly := now.Add(4*time.Hour).UTC(), now.Add(43*time.Hour).UTC()
	for _, lang := range []string{"ko", "en"} {
		for _, size := range [][2]int{{80, 24}, {120, 36}} {
			m := New(Options{Language: lang, Thread: "one", Workspace: "bookshop", DraftDir: t.TempDir()}, nil)
			m.now = func() time.Time { return now }
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			s := view.State{
				Threads: map[p.ThreadID]p.Thread{"one": {Title: m.words("Bookshop", "서점")}},
				Auth:    []p.AuthState{{Provider: "openai", State: p.SignedIn}, {Provider: "anthropic", State: p.SignedIn}, {Provider: "absent", State: p.SignedOut}},
				Quota: []p.QuotaWindow{
					{Provider: "openai", Window: "seven_day", UsedPercent: 19, ResetsAt: &weekly},
					{Provider: "openai", Window: "five_hour", UsedPercent: 88, ResetsAt: &reset},
					{Provider: "anthropic", Window: "five_hour", UsedPercent: 100, ResetsAt: &reset},
					{Provider: "anthropic", Window: "seven_day", UsedPercent: 50, ResetsAt: &now},
				},
				Items: map[p.ItemID]p.Item{}, Computer: &p.Computer{Available: true, Active: true},
			}
			route := m.words("Claude rests until 15:00; continuing with ChatGPT", "Claude는 15시까지 쉬고 ChatGPT로 이어가요.")
			for _, i := range []p.Item{
				{ID: "switch", Detail: &p.ItemDetail{Notice: &p.NoticeDetail{Kind: "route_switch"}}, Display: p.Display{Title: "Subscription changed", Done: route}},
				{ID: "handoff", Detail: &p.ItemDetail{Computer: &p.ComputerNotice{Event: "handoff_open"}}, Display: p.Display{
					Title: m.words("The Biv browser window is still open.", "Biv 브라우저 창이 아직 열려 있어요."),
					Next:  m.words("Quit it before continuing.", "계속하려면 브라우저를 닫아 주세요."),
				}},
				{ID: "opened", Detail: &p.ItemDetail{Computer: &p.ComputerNotice{Event: "result_opened"}}, Display: p.Display{
					Title: m.words("Opened the result in your usual browser.", "평소 쓰는 브라우저에서 결과를 열었어요."),
				}},
			} {
				i.Kind, i.State = p.ItemNotice, p.ItemCompleted
				s.Items[i.ID], s.Order = i, append(s.Order, i.ID)
			}
			draw := func() string {
				frame := ansi.Strip(m.View().Content)
				rows := strings.Split(frame, "\n")
				if len(rows) != size[1] {
					t.Fatalf("%v: %d rows", size, len(rows))
				}
				for _, row := range rows {
					if ansi.StringWidth(row) > size[0] {
						t.Fatalf("%v: overflow: %q", size, row)
					}
				}
				return frame
			}
			m.Update(s)
			active := draw()
			s.Computer = &p.Computer{Available: true, Paused: true}
			m.Update(s)
			paused := draw()
			m.OpenLimits()
			limits := draw()
			m.Update(tea.PasteMsg{Content: "not a draft"})
			press(m, tea.KeyEscape, false)
			if m.View().Cursor == nil || draw() != paused {
				t.Fatal("closing limits changed the conversation")
			}
			checkHelp := func() {
				t.Helper()
				m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
				if frame := draw(); !m.help || m.View().Cursor != nil || strings.Contains(frame, m.frame.Copy.Usage.Title) {
					t.Fatalf("? did not open help independently of limits:\n%s", frame)
				}
				press(m, tea.KeyEscape, false)
			}
			checkHelp()
			handoff := p.Item{ID: "signin", Turn: "turn", State: p.ItemRunning, Kind: p.ItemQuestion,
				Detail: &p.ItemDetail{Computer: &p.ComputerNotice{Event: "handoff_waiting"}},
				Display: p.Display{
					Title: m.words("Biv is waiting for you in its browser window.", "Biv가 브라우저 창에서 기다리고 있어요."),
					Next:  m.words("Finish signing in or completing the check in that window, then choose Continue here.", "그 창에서 로그인이나 확인을 마친 뒤 여기서 계속하기를 선택해 주세요."),
				}}
			s.Items[handoff.ID], s.Order = handoff, append(s.Order, handoff.ID)
			s.ActiveTurns = map[p.TurnID]p.Turn{"turn": {ID: "turn", Thread: "one", Provider: "openai"}}
			s.Questions = map[string]p.Question{"q": {ID: "q", Turn: "turn", Display: handoff.Display, Choices: []p.Choice{{ID: "continue", Label: m.words("Continue", "계속하기")}}}}
			m.Update(s)
			signin := draw()
			checkHelp()
			if draw() != signin {
				t.Fatal("closing help changed the pending card")
			}
			if m.gates.front() == nil || m.itemLine(handoff) != "" || !strings.Contains(signin, m.words("here.", "계속하기를 선택")) {
				t.Fatalf("sign-in action must be on the open card only:\n%s", signin)
			}
			checkGolden(t, fmt.Sprintf("usage-%s-%dx%d", lang, size[0], size[1]), strings.Join([]string{active, paused, limits, signin}, "\n---\n"))
		}
	}
}

func TestModelsOnlyReadingAndStartedSwitch(t *testing.T) {
	m := New(Options{Language: "en", DraftDir: t.TempDir()}, nil)
	m.now = func() time.Time { return time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC) }
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(view.State{Quota: []p.QuotaWindow{{Provider: "openai", Window: "five_hour", RemainingPercent: new(17.0)}}})
	m.OpenLimits()
	if frame := ansi.Strip(m.View().Content); !strings.Contains(frame, "ChatGPT") || !strings.Contains(frame, "17% left") {
		t.Fatalf("models-only snapshot lost measured window:\n%s", frame)
	}
	i := p.Item{Kind: p.ItemNotice, State: p.ItemRunning, Display: p.Display{Title: "Subscription changed", Summary: "Continuing with ChatGPT."},
		Detail: &p.ItemDetail{Notice: &p.NoticeDetail{Kind: "route_switch"}}}
	if line := strings.TrimSpace(ansi.Strip(m.itemLine(i))); line != i.Display.Summary {
		t.Fatalf("started switch is not one plain line: %q", line)
	}
}

func TestResultPlanUsageFrames(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	at := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)
	for _, lang := range []string{"ko", "en"} {
		for _, size := range [][2]int{{80, 24}, {120, 36}} {
			for _, scenario := range []string{"change", "under-one", "elsewhere"} {
				m := New(Options{Language: lang, Thread: "one", Workspace: "bookshop", DraftDir: t.TempDir()}, nil)
				m.now = func() time.Time { return at }
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				u := p.PlanUsage{Provider: "openai", Windows: []p.PlanWindowChange{
					{Window: "week", ResetsAt: at.AddDate(0, 0, 1), BeforeUsedPercent: 2, AfterUsedPercent: 3},
					{Window: "session", ResetsAt: at.Add(time.Hour), BeforeUsedPercent: 6.8, AfterUsedPercent: 8.8},
				}}
				switch scenario {
				case "change":
					if lang != "en" || size[0] != 80 {
						u.Windows[1].EstimatedUsedPercent = new(2.0)
					}
				case "under-one":
					u.Windows[1].AfterUsedPercent = 6.95
					u.Windows[1].EstimatedUsedPercent = new(0.15)
				case "elsewhere":
					u.Windows[1].EstimatedUsedPercent = new(1.5)
					u.Elsewhere = &p.PlanActivity{Window: "week", UsedPercent: 1.3, AgeMS: 60000}
				}
				card := p.Item{ID: "card", Kind: p.ItemEvidence, State: p.ItemCompleted, Detail: &p.ItemDetail{Evidence: &p.EvidenceDetail{
					Files: []string{"guide.html"}, Lines: []p.EvidenceLine{{Text: m.words("Guide opens.", "안내 페이지가 열려요."), Mark: "checked"}},
					Usage: []p.PlanUsage{u},
				}}}
				m.Update(detailState(card))
				frame := ansi.Strip(m.View().Content)
				rows := strings.Split(frame, "\n")
				if len(rows) != size[1] {
					t.Fatalf("%v: %d rows", size, len(rows))
				}
				for _, row := range rows {
					if ansi.StringWidth(row) > size[0] {
						t.Fatalf("%v: row overflow %q", size, row)
					}
				}
				checkGolden(t, fmt.Sprintf("result-plan-%s-%s-%dx%d", scenario, lang, size[0], size[1]), frame)
			}
		}
	}
}
