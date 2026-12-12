package screen

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func finishingScene(t *testing.T, lang string, w, h int) (*Model, *time.Time) {
	t.Helper()
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("REDUCED_MOTION", "")
	t.Setenv("BIV_MOTION", "")
	t.Setenv("NO_COLOR", "1")
	now := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)
	m := New(Options{Language: lang, Workspace: "bookshop", Thread: "one", DraftDir: t.TempDir(), Zone: time.UTC,
		Clock: func() time.Time { return now }}, nil)
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m, &now
}

func saveFinishingScene(t *testing.T, name string, m *Model) {
	t.Helper()
	frame := ansi.Strip(m.View().Content)
	if n := strings.Count(frame, "\n") + 1; n != m.frame.Height {
		t.Fatalf("height %d, want %d", n, m.frame.Height)
	}
	for row := range strings.SplitSeq(frame, "\n") {
		if ansi.StringWidth(row) > m.frame.Width {
			t.Fatalf("overflow: %q", row)
		}
	}
	checkGolden(t, name, frame)
	writeDesignerFrame(t, name, m, frame)
}

func TestLimitsFreshnessFrames(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		for _, size := range [][2]int{{64, 24}, {80, 24}, {120, 36}} {
			for _, sc := range []struct {
				name string
				age  time.Duration
			}{{"checking", 0}, {"now", time.Minute - 1}, {"minutes", 10*time.Minute - 1},
				{"late", 10 * time.Minute}, {"hours", 2*time.Hour - 1}, {"unconfirmed", 0}} {
				if size[0] == 64 && sc.name != "now" {
					continue
				}
				name := fmt.Sprintf("limits-%s-%s-%dx%d", sc.name, lang, size[0], size[1])
				t.Run(name, func(t *testing.T) {
					m, now := finishingScene(t, lang, size[0], size[1])
					reset := now.Add(4 * time.Hour)
					windows := []p.QuotaWindow{
						{Provider: "openai", Window: "five_hour", UsedPercent: 25, ResetsAt: &reset},
						{Provider: "anthropic", Window: "five_hour", UsedPercent: 80, ResetsAt: &reset},
					}
					m.plan.peer = &planReads{}
					state := view.State{Auth: []p.AuthState{{Provider: "openai", State: p.SignedIn}, {Provider: "anthropic", State: p.SignedIn}}, Quota: windows}
					m.Update(state)
					switch sc.name {
					case "checking":
					case "unconfirmed":
						m.Update(planRead{})
					default:
						m.Update(planRead{result: p.QuotaResult{Windows: windows}})
						*now = now.Add(sc.age)
						state.Quota, state.QuotaUpdate = windows[1:], &p.Change{Seq: 1}
						m.Update(state)
						m.Update(planTick{m.plan.gen})
					}
					m.OpenLimits()
					saveFinishingScene(t, name, m)
				})
			}
		}
	}
}

func TestFinishingChromeFrames(t *testing.T) {
	for _, lang := range []string{"ko", "en"} {
		for _, scene := range []string{"lost", "reconnecting", "unavailable", "unavailable-draft", "restored", "stopped", "first", "shimmer", "list"} {
			name := "finish-" + scene + "-" + lang + "-80x24"
			t.Run(name, func(t *testing.T) {
				m, now := finishingScene(t, lang, 80, 24)
				switch scene {
				case "first", "shimmer":
					m.peer = &composerPeer{}
					request := m.words("Check our shop hours", "가게 영업시간을 확인해 줘")
					m.insert(request)
					cmd := press(m, tea.KeyEnter, false)
					m.Update(cmd())
					m.Update(view.State{ActiveTurns: map[p.TurnID]p.Turn{"t": {ID: "t", Thread: "one", StartedAt: *now}},
						Order: []p.ItemID{"u"}, Items: map[p.ItemID]p.Item{"u": {ID: "u", Turn: "t", Role: p.RoleUser, Kind: p.ItemMessage, State: p.ItemCompleted, Text: request}}})
					if scene == "shimmer" {
						*now = now.Add(2 * time.Second)
					}
				case "list":
					m.list = &conversationList{}
					for i, state := range []p.TurnState{p.TurnRunning, p.TurnWaiting, p.TurnFailed, p.TurnCompleted, p.TurnStopped, ""} {
						m.list.threads = append(m.list.threads, p.Thread{LastState: state, Title: fmt.Sprintf(m.words("Shop task %d", "가게 작업 %d"), i+1), UpdatedAt: *now})
					}
				case "stopped":
					m.Update(view.State{FailedTurns: map[p.ThreadID]p.Turn{"one": {ID: "t", State: p.TurnFailed}}})
				case "unavailable", "unavailable-draft":
					m.link = unavailable
					if scene == "unavailable-draft" {
						m.insert(m.words("Keep the address", "주소는 그대로 두세요"))
					}
				default:
					m.link = map[string]linkPhase{"lost": lost, "reconnecting": reconnecting, "restored": restored}[scene]
				}
				saveFinishingScene(t, name, m)
			})
		}
	}
}

func TestCheckingUsesOnlyConfirmedShownPlans(t *testing.T) {
	m, now := finishingScene(t, "en", 80, 24)
	m.plan.peer = &planReads{}
	shown := []p.QuotaWindow{{Provider: "openai", Window: "five_hour"}}
	state := view.State{Auth: []p.AuthState{{Provider: "openai", State: p.SignedIn}}, Quota: shown}
	m.Update(state)
	last := func() string {
		_, checked := limitsRows(m)
		return checked
	}
	checking := last()
	m.Update(planRead{result: p.QuotaResult{Windows: shown}})
	fresh := last()
	*now = now.Add(time.Minute - 1)
	m.Update(planTick{m.plan.gen})
	if last() != fresh || fresh == checking {
		t.Fatal("a recent confirmed reading was replaced while checking")
	}
	*now = now.Add(time.Nanosecond)
	state.Quota, state.QuotaUpdate = []p.QuotaWindow{{Provider: "unlisted"}}, &p.Change{Seq: 1}
	m.Update(state)
	if last() != checking {
		t.Fatal("an unlisted plan suppressed the spinner for an old visible reading")
	}
}

func TestFirstRowLifecycle(t *testing.T) {
	for _, motion := range []bool{false, true} {
		t.Run(fmt.Sprint(motion), func(t *testing.T) {
			m, now := finishingScene(t, "ko", 80, 24)
			m.frame.Full = false
			m.peer = &composerPeer{}
			if motion {
				t.Setenv("NO_COLOR", "")
				m.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
			}
			m.insert("check")
			cmd := press(m, tea.KeyEnter, false)
			if cmd == nil || m.waitingSince == nil || m.motionPending != motion {
				t.Fatal("submit did not enter the live state with the appropriate beat")
			}
			line := func() string { return ansi.Strip(firstRow(m, *now)) }
			plain := func() string { return ansi.Strip(m.View().Content) }
			before := line()
			if strings.Count(plain(), before) != 1 || strings.Contains(before, "░") {
				t.Fatal("expected one live row without shimmer immediately after Enter")
			}
			*now = now.Add(2*time.Second - 1)
			if line() != before {
				t.Fatal("shimmer appeared before two seconds")
			}
			*now = now.Add(time.Nanosecond)
			if got := line(); strings.HasSuffix(got, "█░░░░░") != motion || !motion && got != before {
				t.Fatal("incorrect shimmer at two seconds:", got)
			}
			*now = now.Add(parts.Beat)
			if motion && !strings.HasSuffix(line(), "░█░░░░") {
				t.Fatal("shimmer did not advance")
			}
			msg := cmd()
			if motion {
				batch, ok := msg.(tea.BatchMsg)
				if !ok || len(batch) != 2 {
					t.Fatalf("expected submission and animation beat, got %T", msg)
				}
				msg = batch[0]()
			}
			m.Update(msg)
			state := view.State{ActiveTurns: map[p.TurnID]p.Turn{"t": {ID: "t", Thread: "one"}}, Items: map[p.ItemID]p.Item{}}
			state.Order = []p.ItemID{"u", "h"}
			state.Items["u"] = p.Item{ID: "u", Turn: "t", Role: p.RoleUser, Kind: p.ItemMessage, State: p.ItemCompleted, Text: "check"}
			state.Items["h"] = p.Item{ID: "h", Turn: "t", Kind: p.ItemThinking, State: p.ItemCompleted}
			m.printing = true
			m.Update(state)
			if m.waitingSince == nil || !strings.Contains(plain(), line()) {
				t.Fatal("the receipt, user echo or hidden item dismissed the live row")
			}
			state.Order = append(state.Order, "a")
			state.Items["a"] = p.Item{ID: "a", Turn: "t", Role: p.RoleBiv, Kind: p.ItemMessage, State: p.ItemRunning, Text: "Yes"}
			m.Update(state)
			if m.waitingSince != nil || strings.Contains(plain(), before) || strings.Contains(ansi.Strip(strings.Join(m.printQueue, "\n")), before) {
				t.Fatal("the first response retained or printed the live row")
			}
		})
	}
}
