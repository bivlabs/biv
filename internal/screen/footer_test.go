package screen

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func TestFooterQuotaFrames(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_THEME", "dark")
	t.Setenv("NO_COLOR", "1")
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reset := now.Add(6 * time.Hour)
	for _, lang := range []string{"en", "ko"} {
		for _, size := range [][2]int{{80, 24}, {120, 36}} {
			width, height := size[0], size[1]
			m := New(Options{Language: lang, Workspace: "bookshop", Thread: "thread", DraftDir: t.TempDir()}, nil)
			m.now = func() time.Time { return now }
			m.Update(tea.WindowSizeMsg{Width: width, Height: height})
			s := view.State{Auth: []p.AuthState{{Provider: "openai", State: p.SignedIn}}, ActiveTurns: map[p.TurnID]p.Turn{
				"t": {ID: "t", Thread: "thread", Provider: "openai", StartedAt: now.Add(-14 * time.Second)},
			}, Quota: []p.QuotaWindow{
				{Provider: "Other", UsedPercent: 99},
				{Provider: "openai", UsedPercent: 100, ResetsAt: &now},
				{Provider: "openai", Window: "week", UsedPercent: 21},
				{Provider: "openai", Window: "day", UsedPercent: 38},
			}}
			var rows []string
			for _, used := range []float64{38, 88} {
				s.Quota[3].UsedPercent, s.Quota[3].ResetsAt = used, &reset
				s.QuotaUpdate = &p.Change{Seq: s.Seq + 1}
				s.Seq++
				m.Update(s)
				lines := strings.Split(ansi.Strip(m.View().Content), "\n")
				if len(lines) != height || ansi.StringWidth(lines[height-1]) != width {
					t.Fatalf("not a pinned single-line footer: %q", lines)
				}
				rows = append(rows, lines[height-1])
			}
			checkGolden(t, fmt.Sprintf("footer-%s-%dx%d", lang, width, height), strings.Join(rows, "\n"))
			s.ActiveTurns, s.Quota, s.QuotaUpdate = nil, nil, nil
			m.Update(s)
			if last := strings.Split(ansi.Strip(m.View().Content), "\n")[height-1]; !strings.Contains(last, "%") {
				t.Fatal("the last reading left the footer when the engine's brief report lapsed")
			}
			unread := New(Options{Language: lang, Workspace: "bookshop", Thread: "thread", DraftDir: t.TempDir()}, nil)
			unread.Update(tea.WindowSizeMsg{Width: width, Height: height})
			unread.Update(s)
			if last := strings.Split(ansi.Strip(unread.View().Content), "\n")[height-1]; strings.Contains(last, "%") {
				t.Fatal("unknown quota became a number")
			}
		}
	}
}

func TestRunningMarkTurnsOnOneBeat(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	working := view.State{ActiveTurns: map[p.TurnID]p.Turn{
		"t": {ID: "t", Thread: "thread", StartedAt: now.Add(-135 * time.Second)},
	}}
	footer := func(m *Model) string {
		lines := strings.Split(ansi.Strip(m.View().Content), "\n")
		return lines[len(lines)-1]
	}
	for _, motion := range []string{"", "off"} {
		t.Setenv("BIV_MOTION", motion)
		m := New(Options{Language: "ko", Thread: "thread", DraftDir: t.TempDir()}, nil)
		m.now = func() time.Time { return now }
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m.Update(working)
		if motion == "off" {
			if got := footer(m); !strings.HasPrefix(got, "◌ 작업 중 · 2분 15초") || m.motionPending {
				t.Fatalf("still mark with motion off: %q, beat pending=%t", got, m.motionPending)
			}
			continue
		}
		if !m.motionPending {
			t.Fatal("the beat did not start with the work")
		}
		var marks []string
		for range 3 {
			marks = append(marks, strings.Fields(footer(m))[0])
			if _, cmd := m.Update(motionTick{}); cmd == nil {
				t.Fatal("the beat stopped while work runs")
			}
		}
		if got := footer(m); !slices.Equal(marks, []string{"⠋", "⠙", "⠹"}) || !strings.HasPrefix(got, "⠸ 작업 중 · 2분 15초") {
			t.Fatalf("marks %v, then %q", marks, got)
		}
		m.Update(view.State{})
		if _, cmd := m.Update(motionTick{}); cmd != nil || m.motionPending {
			t.Fatal("the beat kept running after the work ended")
		}
	}
	for sec, want := range map[int][2]string{59: {"59초", "59s"}, 60: {"1분 0초", "1m 0s"}, 346: {"5분 46초", "5m 46s"}} {
		if ko, en := parts.Words("ko").Footer.Elapsed(sec), parts.Words("en").Footer.Elapsed(sec); ko != want[0] || en != want[1] {
			t.Errorf("%d seconds: %q, %q", sec, ko, en)
		}
	}
}

type planReads struct {
	calls  int
	result p.QuotaResult
	err    error
}

func (r *planReads) QuotaRead(context.Context) (p.QuotaResult, error) {
	r.calls++
	return r.result, r.err
}

func TestFooterAlwaysSaysWhatItKnowsOfThePlan(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	peer := &planReads{}
	m := New(Options{Language: "ko", Thread: "thread", DraftDir: t.TempDir()}, nil)
	m.now = func() time.Time { return now }
	m.plan.peer = peer
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	footer := func() string {
		lines := strings.Split(ansi.Strip(m.View().Content), "\n")
		return lines[len(lines)-1]
	}
	signedIn := []p.AuthState{{Provider: "openai", State: p.SignedIn}}
	idle := view.State{Auth: signedIn}
	working := idle
	working.ActiveTurns = map[p.TurnID]p.Turn{"t": {ID: "t", Thread: "thread", Provider: "openai", StartedAt: now}}
	read := view.State{Auth: signedIn, Seq: 1, QuotaUpdate: &p.Change{Seq: 1}, Quota: []p.QuotaWindow{{Provider: "openai", UsedPercent: 38}}}

	m.Update(idle)
	if got := footer(); !m.plan.asking || m.plan.every != planPaceIdle || !strings.HasPrefix(got, "○ 준비됨 · ChatGPT 확인 중 ") {
		t.Fatalf("at the start: asking=%t pace=%s %q", m.plan.asking, m.plan.every, got)
	}
	m.Update(planRead{})
	if got := footer(); !strings.HasPrefix(got, "○ 준비됨 · ChatGPT 잔여량 미확인 ") {
		t.Fatalf("an answer without a reading: %q", got)
	}
	m.Update(read)
	m.Update(idle)
	now = now.Add(9 * time.Minute)
	if got := footer(); !strings.HasPrefix(got, "○ 준비됨 · ChatGPT 62% 남음 ") {
		t.Fatalf("the reading did not stay after the engine's report lapsed: %q", got)
	}
	now = now.Add(3 * time.Minute)
	if got := footer(); !strings.HasPrefix(got, "○ 준비됨 · ChatGPT 62% 남음 (12분 전) ") {
		t.Fatalf("an old reading does not say its age: %q", got)
	}

	stale := m.plan.gen
	m.Update(working)
	if m.plan.every != planPaceWorking || m.plan.gen == stale || m.plan.asking {
		t.Fatalf("starting work: pace=%s gen=%d asking=%t", m.plan.every, m.plan.gen, m.plan.asking)
	}
	if m.Update(planTick{stale}); m.plan.asking {
		t.Fatal("a tick from the old pace asked again")
	}
	if m.Update(planTick{m.plan.gen}); !m.plan.asking || m.plan.every != planPaceWorking {
		t.Fatalf("the working tick: asking=%t pace=%s", m.plan.asking, m.plan.every)
	}
	m.Update(planRead{})
	if m.Update(idle); !m.plan.asking || m.plan.every != planPaceIdle {
		t.Fatalf("the end of a turn: asking=%t pace=%s", m.plan.asking, m.plan.every)
	}
	m.Update(planRead{})
	if _, ok := m.plan.read()().(planRead); !ok || peer.calls != 1 {
		t.Fatalf("a read did not ask the engine once: %d", peer.calls)
	}

	m.Update(view.State{Auth: []p.AuthState{{Provider: "openai", State: p.SignedOut}}})
	if got := footer(); strings.Contains(got, "ChatGPT") {
		t.Fatalf("signed out, the footer still names the plan: %q", got)
	}
}

func TestIdleFooterSubscriptions(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("NO_COLOR", "1")
	for _, lang := range []string{"ko", "en"} {
		for _, size := range [][2]int{{80, 24}, {120, 36}} {
			now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
			m := New(Options{Language: lang, Workspace: "bookshop", Thread: "thread", DraftDir: t.TempDir(), Clock: func() time.Time { return now }}, nil)
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			s := view.State{Auth: []p.AuthState{{Provider: "openai", State: p.SignedIn}},
				Quota: []p.QuotaWindow{{Provider: "anthropic", UsedPercent: 53}, {Provider: "openai", UsedPercent: 38}}}
			m.Update(s)
			one := ansi.Strip(m.View().Content)
			s.Auth = append(s.Auth, p.AuthState{Provider: "anthropic", State: p.SignedIn})
			m.Update(s)
			two := ansi.Strip(m.View().Content)
			checkGolden(t, fmt.Sprintf("footer-idle-%s-%dx%d", lang, size[0], size[1]), one+"\n---\n"+two)

			s.ActiveTurns = map[p.TurnID]p.Turn{"t": {Thread: "thread", Provider: "anthropic"}}
			m.Update(s)
			footer := func() string {
				rows := strings.Split(ansi.Strip(m.View().Content), "\n")
				return rows[len(rows)-1]
			}
			if got := footer(); !strings.Contains(got, "47%") || !strings.Contains(got, "62%") || strings.Index(got, "47%") > strings.Index(got, "62%") {
				t.Fatalf("a running turn did not show both plans with its own first: %q", got)
			}
			s.ActiveTurns = nil
			m.Update(s)
			m.Update(tea.WindowSizeMsg{Width: 60, Height: 24})
			now = now.Add(12 * time.Minute)
			if got := footer(); !strings.Contains(got, "62%") || strings.Contains(got, "Claude") || ansi.StringWidth(got) != 60 {
				t.Fatalf("narrow footer did not keep only the first account: %q", got)
			}
		}
	}
}

func TestFooterAgeFollowsOnlyQuotaConfirmations(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	m := New(Options{Language: "en", DraftDir: t.TempDir(), Clock: func() time.Time { return now }}, nil)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	windows := []p.QuotaWindow{{Provider: "openai", UsedPercent: 38}, {Provider: "anthropic", UsedPercent: 25}}
	m.Update(conn.Event{Attach: &p.AttachResult{Mode: p.AttachSnapshot, Incarnation: "test", Snapshot: &p.Snapshot{
		Auth: []p.AuthState{{Provider: "openai", State: p.SignedIn}, {Provider: "anthropic", State: p.SignedIn}}, Quota: windows,
	}}})
	peer := &planReads{result: p.QuotaResult{Windows: windows[:1]}}
	m.plan.peer = peer
	check := func(first, second int) {
		t.Helper()
		lines := strings.Split(ansi.Strip(m.View().Content), "\n")
		got := lines[len(lines)-1]
		for i, minutes := range []int{first, second} {
			label := fmt.Sprintf(m.frame.Copy.Footer.Remaining, []int{62, 75}[i])
			if minutes != 0 {
				label += " (" + fmt.Sprintf(m.frame.Copy.Footer.Ago, minutes) + ")"
			}
			if !strings.Contains(got, label) || minutes == 0 && strings.Contains(got, label+" (") {
				t.Fatalf("missing %q or incorrect age: %q", label, got)
			}
		}
	}
	for range 3 {
		now = now.Add(5 * time.Minute)
		m.Update(m.plan.read()())
	}
	check(0, 15)
	peer.err = errors.New("read failed")
	for range 3 {
		now = now.Add(5 * time.Minute)
		m.Update(m.plan.read()())
	}
	check(15, 30)
	notify := func(method, params string) {
		m.Update(conn.Event{Notification: &p.Message{Method: method, Params: []byte(params)}})
	}
	notify("quota/updated", `{"seq":1,"windows":[{"provider":"anthropic","used_percent":25}]}`)
	check(15, 0)
	now = now.Add(12 * time.Minute)
	notify("thread/updated", `{"seq":2,"thread":{"id":"other","title":"Unrelated"}}`)
	check(27, 12)
	notify("quota/updated", `{"seq":1,"windows":[{"provider":"anthropic","used_percent":25}]}`)
	check(27, 12)
	m.Update(conn.Event{Attach: &p.AttachResult{Mode: p.AttachSnapshot, Incarnation: "again", Snapshot: &p.Snapshot{
		Auth: m.state.Auth, Quota: windows,
	}}})
	check(27, 12)
}

func TestPlanWatchReadingsWhileWorkingPutThePayingPlanFirst(t *testing.T) {
	accounts := []p.AuthState{{Provider: "openai", State: p.SignedIn}, {Provider: "anthropic", State: p.SignedIn}, {Provider: "other", State: p.SignedOut}}
	var w planWatch
	providers := func(turn *p.Turn) []string {
		var out []string
		for _, r := range w.readings(turn, accounts, time.Unix(0, 0)) {
			out = append(out, r.Provider)
		}
		return out
	}
	if got := providers(&p.Turn{Provider: "anthropic"}); !slices.Equal(got, []string{"anthropic", "openai"}) {
		t.Fatalf("working: %v", got)
	}
	if got := providers(nil); !slices.Equal(got, []string{"openai", "anthropic"}) {
		t.Fatalf("idle: %v", got)
	}
}

func TestPlanWatchReadsAPlanJustSignedIn(t *testing.T) {
	w := planWatch{peer: &planReads{}}
	now := time.Unix(0, 0)
	one := []p.AuthState{{Provider: "openai", State: p.SignedIn}, {Provider: "anthropic", State: p.SignedOut}}
	w.watch(view.State{}, one, now, false, false)
	if !w.asking {
		t.Fatal("the first watch did not read")
	}
	w.asking = false
	if w.watch(view.State{}, one, now, false, false); w.asking {
		t.Fatal("nothing new, yet it read again")
	}
	two := []p.AuthState{{Provider: "openai", State: p.SignedIn}, {Provider: "anthropic", State: p.SignedIn}}
	if w.watch(view.State{}, two, now, false, false); !w.asking {
		t.Fatal("a plan just signed in was not read at once")
	}
}
