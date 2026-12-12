package screen

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
)

type usedPlanPeerFake struct {
	*historyPeer
	offered bool
	asked   []p.UsageReadParams
	result  p.UsageReadResult
	err     error
}

func (f *usedPlanPeerFake) PlanUsageAvailable() bool { return f.offered }

func (f *usedPlanPeerFake) ReadPlanUsage(_ context.Context, q p.UsageReadParams) (p.UsageReadResult, error) {
	f.asked = append(f.asked, q)
	return f.result, f.err
}

func usedPlanFortnight() p.UsageReadResult {
	var r p.UsageReadResult
	first := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	for i := range 14 {
		d := p.UsageBucket{Day: first.AddDate(0, 0, i).Format(time.DateOnly), Turns: i + 1, Measured: i,
			Plan: []p.PlanShare{{Provider: "openai", Window: "five_hour", EstimatedUsedPercent: float64(i + 1), Turns: i}}}
		if i == 13 {
			d.Plan = append(d.Plan, p.PlanShare{Provider: "anthropic", Window: "seven_day", EstimatedUsedPercent: 2.5, Turns: 1})
		}
		r.Days = append(r.Days, d)
	}
	r.Conversations = []p.UsageBucket{
		{Thread: "other", Turns: 9, Measured: 9, Plan: []p.PlanShare{{Provider: "openai", Window: "five_hour", EstimatedUsedPercent: 40, Turns: 9}}},
		{Thread: "one", Turns: 3, Measured: 2, Plan: []p.PlanShare{{Provider: "openai", Window: "seven_day", EstimatedUsedPercent: 1.5, Turns: 2}}},
	}
	return r
}

func usedPlanScene(t *testing.T, lang string, w, h int, offered bool, result p.UsageReadResult) (*Model, *usedPlanPeerFake) {
	t.Helper()
	m, now := finishingScene(t, lang, w, h)
	reset, weekly := now.Add(4*time.Hour), now.Add(48*time.Hour)
	windows := []p.QuotaWindow{
		{Provider: "openai", Window: "five_hour", UsedPercent: 25, ResetsAt: &reset},
		{Provider: "openai", Window: "seven_day", UsedPercent: 32, ResetsAt: &weekly},
	}
	m.plan.peer = &planReads{}
	m.Update(view.State{Auth: []p.AuthState{{Provider: "openai", State: p.SignedIn}}, Quota: windows})
	m.Update(planRead{result: p.QuotaResult{Windows: windows}})
	m.options.Connection = &conn.Client{}
	bindCommandFlows(m)
	fake := &usedPlanPeerFake{historyPeer: &historyPeer{history: map[p.ThreadID]p.ThreadReadResult{}}, offered: offered, result: result}
	m.threads = fake
	return m, fake
}

func usedPlanReplies(cmd tea.Cmd) []usedPlanReply {
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		var out []usedPlanReply
		for _, c := range msg {
			out = append(out, usedPlanReplies(c)...)
		}
		return out
	case usedPlanReply:
		return []usedPlanReply{msg}
	}
	return nil
}

func usedPlanOpen(t *testing.T, m *Model) []usedPlanReply {
	t.Helper()
	replies := usedPlanReplies(m.options.Flows.Limits(m))
	if !limitsOpen(m) {
		t.Fatal("the /limits flow did not open the card")
	}
	return replies
}

func usedPlanRowCount(m *Model) int {
	rows, _ := limitsRows(m)
	return len(rows)
}

func TestUsedPlanFillSumsWeeksAndPicksThisConversation(t *testing.T) {
	r := usedPlanFortnight()
	got := usedPlanFill(r, "one")
	want := parts.UsedState{
		Conversation: parts.UsedSpan{Turns: 3, Measured: 2, Plan: []p.PlanShare{{Provider: "openai", Window: "seven_day", EstimatedUsedPercent: 1.5, Turns: 2}}},
		ThisWeek: parts.UsedSpan{Turns: 77, Measured: 70, Plan: []p.PlanShare{
			{Provider: "openai", Window: "five_hour", EstimatedUsedPercent: 77, Turns: 70},
			{Provider: "anthropic", Window: "seven_day", EstimatedUsedPercent: 2.5, Turns: 1},
		}},
		LastWeek: parts.UsedSpan{Turns: 28, Measured: 21, Plan: []p.PlanShare{{Provider: "openai", Window: "five_hour", EstimatedUsedPercent: 28, Turns: 21}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	for _, thread := range []p.ThreadID{"absent", ""} {
		if s := usedPlanFill(r, thread); !reflect.DeepEqual(s.Conversation, parts.UsedSpan{}) || s.ThisWeek.Turns != 77 {
			t.Fatalf("thread %q: %+v", thread, s)
		}
	}
}

func TestUsedPlanElsewhereFollowsTheBuckets(t *testing.T) {
	for _, tc := range []struct {
		name string
		mark func(*p.UsageReadResult)
		want bool
	}{
		{"none", func(*p.UsageReadResult) {}, false},
		{"last week", func(r *p.UsageReadResult) { r.Days[3].Elsewhere = true }, true},
		{"today", func(r *p.UsageReadResult) { r.Days[13].Elsewhere = true }, true},
		{"this conversation", func(r *p.UsageReadResult) { r.Conversations[1].Elsewhere = true }, true},
		{"another conversation", func(r *p.UsageReadResult) { r.Conversations[0].Elsewhere = true }, false},
	} {
		r := usedPlanFortnight()
		tc.mark(&r)
		if got := usedPlanFill(r, "one").Elsewhere; got != tc.want {
			t.Errorf("%s: elsewhere %t, want %t", tc.name, got, tc.want)
		}
	}
}

func TestUsedPlanAsksOnlyWhenOffered(t *testing.T) {
	m, fake := usedPlanScene(t, "en", 120, 36, false, usedPlanFortnight())
	m.OpenLimits()
	plain := usedPlanRowCount(m)
	press(m, tea.KeyEscape, false)
	if replies := usedPlanOpen(t, m); len(replies) != 0 || len(fake.asked) != 0 {
		t.Fatalf("asked without the feature: %d replies, %v", len(replies), fake.asked)
	}
	if n := usedPlanRowCount(m); n != plain || slot[usedPlanState](m).shown {
		t.Fatalf("the section showed without the feature: %d rows, want %d", n, plain)
	}

	press(m, tea.KeyEscape, false)
	fake.offered = true
	m.Update(view.State{Threads: map[p.ThreadID]p.Thread{"one": {ID: "one", Workspace: "/work/bookshop"}}})
	replies := usedPlanOpen(t, m)
	if len(replies) != 1 || len(fake.asked) != 1 || fake.asked[0] != (p.UsageReadParams{Workspace: "/work/bookshop", Days: usedPlanDays}) {
		t.Fatalf("replies %d, asked %+v", len(replies), fake.asked)
	}
	if usedPlanRowCount(m) != plain {
		t.Fatal("the section showed before the answer")
	}
	m.Update(replies[0])
	s := slot[usedPlanState](m)
	if !s.shown || !reflect.DeepEqual(s.used, usedPlanFill(fake.result, "one")) {
		t.Fatalf("answer not kept: %+v", s)
	}
	if n, want := usedPlanRowCount(m), plain+1+len(parts.UsedRows(m.frame, s.used)); n != want {
		t.Fatalf("rows %d, want %d", n, want)
	}
}

func TestUsedPlanDropsLateReplies(t *testing.T) {
	for _, tc := range []string{"closed", "reopened", "other conversation", "failed"} {
		t.Run(tc, func(t *testing.T) {
			m, fake := usedPlanScene(t, "en", 120, 36, true, usedPlanFortnight())
			replies := usedPlanOpen(t, m)
			if len(replies) != 1 {
				t.Fatalf("%d replies", len(replies))
			}
			late := replies[0]
			switch tc {
			case "closed":
				press(m, tea.KeyEscape, false)
			case "reopened":
				press(m, tea.KeyEscape, false)
				if len(usedPlanOpen(t, m)) != 1 {
					t.Fatal("reopening did not ask again")
				}
			case "other conversation":
				m.options.Thread = "two"
			case "failed":
				fake.err = errors.New("engine refused")
				late = usedPlanReplies(m.options.Flows.Limits(m))[0]
			}
			m.Update(late)
			if slot[usedPlanState](m).shown {
				t.Fatal("a late or failed reply was shown")
			}
		})
	}
}

func TestUsedPlanStatesFrames(t *testing.T) {
	empty := p.UsageReadResult{Days: make([]p.UsageBucket, 14)}
	unmeasured := usedPlanFortnight()
	for _, list := range [][]p.UsageBucket{unmeasured.Days, unmeasured.Conversations} {
		for i := range list {
			list[i].Measured, list[i].Plan = 0, nil
		}
	}
	measured := usedPlanFortnight()
	measured.Days[12].Elsewhere = true
	for _, sc := range []struct {
		name    string
		result  p.UsageReadResult
		turns   int
		measure bool
		away    bool
	}{
		{"empty", empty, 0, false, false},
		{"not-measured", unmeasured, 3 + 77 + 28, false, false},
		{"measured", measured, 3 + 77 + 28, true, true},
	} {
		for _, lang := range []string{"en", "ko"} {
			for _, size := range [][2]int{{80, 24}, {120, 36}} {
				if size[0] == 120 && sc.name != "measured" {
					continue
				}
				name := fmt.Sprintf("limits-used-%s-%s-%dx%d", sc.name, lang, size[0], size[1])
				t.Run(name, func(t *testing.T) {
					m, _ := usedPlanScene(t, lang, size[0], size[1], true, sc.result)
					replies := usedPlanOpen(t, m)
					if len(replies) != 1 {
						t.Fatalf("%d replies", len(replies))
					}
					m.Update(replies[0])
					u := slot[usedPlanState](m).used
					turns := u.Conversation.Turns + u.ThisWeek.Turns + u.LastWeek.Turns
					measured := u.Conversation.Measured > 0 || u.ThisWeek.Measured > 0 || u.LastWeek.Measured > 0
					if turns != sc.turns || measured != sc.measure || u.Elsewhere != sc.away {
						t.Fatalf("state: turns %d measured %t elsewhere %t", turns, measured, u.Elsewhere)
					}
					saveFinishingScene(t, name, m)
				})
			}
		}
	}
}
