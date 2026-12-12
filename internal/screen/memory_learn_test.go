package screen

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

const (
	memoryLearnFirst  = p.ThreadID("attended-first")
	memoryLearnSecond = p.ThreadID("attended-second")
	memoryLearnThird  = p.ThreadID("attended-third")
)

type memoryLearnCalls struct {
	got []memoryLearnTarget
	err error
}

func (c *memoryLearnCalls) extract(_ context.Context, workspace string, thread p.ThreadID) error {
	c.got = append(c.got, memoryLearnTarget{thread, workspace})
	return c.err
}

func memoryLearnModel(t *testing.T, first p.ThreadID, extract func(context.Context, string, p.ThreadID) error) (*Model, time.Time) {
	t.Helper()
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	m := New(Options{Workspace: dir, DraftDir: t.TempDir(), Clock: func() time.Time { return now },
		Learn: MemoryLearner{Idle: time.Hour, Extract: extract}}, nil)
	account := []p.AuthState{{Provider: "openai", State: p.SignedIn}}
	m.live.Auth, m.state.Auth = account, account
	m.plan.seen = map[string]planReading{"openai": {at: now, confirmed: true,
		windows: []p.QuotaWindow{{Provider: "openai", Window: "five_hour", UsedPercent: 30}}}}
	m.options.Thread = first
	memoryLearnSynced(m)
	return m, now
}

func memoryLearnDrive(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			memoryLearnDrive(m, c)
		}
	case memoryLearnDone:
		_, next := memoryLearnMessage(m, msg)
		memoryLearnDrive(m, next)
	}
}

func memoryLearnOpen(m *Model, thread p.ThreadID) tea.Msg {
	m.request = &conversationRequest{action: "open", cancel: func() {}}
	return conversationReply{owner: m.request, history: p.ThreadReadResult{Thread: p.Thread{ID: thread, Workspace: m.options.Workspace}}}
}

func TestMemoryLearnLeavingAConversationExtractsItOnce(t *testing.T) {
	for _, path := range []string{"open", "go-back"} {
		t.Run(path, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := &memoryLearnCalls{}
				m, _ := memoryLearnModel(t, memoryLearnFirst, calls.extract)
				folder := m.options.Workspace
				msg := memoryLearnOpen(m, memoryLearnSecond)
				if path == "go-back" {
					msg = goBackReply{conversationReply: msg.(conversationReply)}
				}
				_, cmd := m.Update(msg)
				memoryLearnDrive(m, cmd)
				want := []memoryLearnTarget{{memoryLearnFirst, folder}}
				if m.options.Thread != memoryLearnSecond || !slices.Equal(calls.got, want) {
					t.Fatalf("on %s, extracted %v", m.options.Thread, calls.got)
				}
				memoryLearnDrive(m, memoryLearnSynced(m))
				if !slices.Equal(calls.got, want) {
					t.Fatalf("extracted again: %v", calls.got)
				}
			})
		})
	}
}

func TestMemoryLearnIdleExtractsOnce(t *testing.T) {
	calls := &memoryLearnCalls{}
	m, _ := memoryLearnModel(t, memoryLearnFirst, calls.extract)
	stale := memoryLearnSlot(m).gen
	memoryLearnSubmitted(m, submitResult{})
	if memoryLearnArm(m) == nil {
		t.Fatal("no idle timer after a send")
	}
	_, cmd := memoryLearnMessage(m, memoryLearnTick{stale})
	memoryLearnDrive(m, cmd)
	if len(calls.got) != 0 {
		t.Fatalf("a stale timer extracted %v", calls.got)
	}
	if memoryLearnArm(m) != nil {
		t.Fatal("a second timer in the same quiet spell")
	}
	_, cmd = memoryLearnMessage(m, memoryLearnTick{memoryLearnSlot(m).gen})
	memoryLearnDrive(m, cmd)
	if !slices.Equal(calls.got, []memoryLearnTarget{{memoryLearnFirst, m.options.Workspace}}) {
		t.Fatalf("idle extracted %v", calls.got)
	}
}

func TestMemoryLearnGuardsStartNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		first, second p.ThreadID
		prepare       func(*Model, time.Time)
	}{
		"unattended": {first: "unattended-first", second: "unattended-second"},
		"undeclared": {first: "first", second: "second"},
		"no bridge":  {prepare: func(m *Model, _ time.Time) { m.options.Learn.Extract = nil }},
		"turn running": {prepare: func(m *Model, _ time.Time) {
			m.live.ActiveTurns = map[p.TurnID]p.Turn{"other": {ID: "other", Thread: memoryLearnThird}}
		}},
		"stale reading": {prepare: func(m *Model, now time.Time) {
			r := m.plan.seen["openai"]
			r.at = now.Add(-memoryLearnFresh - time.Second)
			m.plan.seen["openai"] = r
		}},
		"under 20 percent": {prepare: func(m *Model, _ time.Time) {
			left := 19.0
			m.plan.seen["openai"].windows[0].RemainingPercent = &left
		}},
		"snapshot only": {prepare: func(m *Model, _ time.Time) {
			r := m.plan.seen["openai"]
			r.confirmed = false
			m.plan.seen["openai"] = r
		}},
		"no plan reading": {prepare: func(m *Model, _ time.Time) { m.plan.seen = nil }},
		"api key route": {prepare: func(m *Model, _ time.Time) {
			m.live.Auth, m.state.Auth = []p.AuthState{}, []p.AuthState{}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				first, second := memoryLearnFirst, memoryLearnSecond
				if tc.first != "" {
					first, second = tc.first, tc.second
				}
				calls := &memoryLearnCalls{}
				m, now := memoryLearnModel(t, first, calls.extract)
				if tc.prepare != nil {
					tc.prepare(m, now)
				}
				_, cmd := m.Update(memoryLearnOpen(m, second))
				memoryLearnDrive(m, cmd)
				_, cmd = memoryLearnMessage(m, memoryLearnTick{memoryLearnSlot(m).gen})
				memoryLearnDrive(m, cmd)
				if len(calls.got) != 0 {
					t.Fatalf("extracted %v", calls.got)
				}
				if name == "turn running" {
					m.live.ActiveTurns = map[p.TurnID]p.Turn{}
					memoryLearnDrive(m, memoryLearnSynced(m))
					if len(calls.got) == 0 || calls.got[0] != (memoryLearnTarget{memoryLearnFirst, m.options.Workspace}) {
						t.Fatalf("after the turn ended, extracted %v", calls.got)
					}
				}
			})
		})
	}
}

func TestMemoryLearnRunsOneAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release, started := make(chan struct{}), make(chan p.ThreadID, 2)
		extract := func(_ context.Context, _ string, thread p.ThreadID) error {
			started <- thread
			if thread == memoryLearnFirst {
				<-release
			}
			return nil
		}
		m, _ := memoryLearnModel(t, memoryLearnFirst, extract)
		m.options.Learn.Idle = 0
		first := memoryLearnSwitched(memoryLearnTo(m, memoryLearnSecond))
		done := make(chan tea.Msg, 1)
		go func() { done <- first() }()
		if got := <-started; got != memoryLearnFirst {
			t.Fatalf("first extraction read %s", got)
		}
		if second := memoryLearnSwitched(memoryLearnTo(m, memoryLearnThird)); second != nil {
			t.Fatal("a second extraction started while one ran")
		}
		close(release)
		_, next := memoryLearnMessage(m, <-done)
		memoryLearnDrive(m, next)
		if got := <-started; got != memoryLearnSecond || len(started) != 0 {
			t.Fatalf("then extracted %s", got)
		}
	})
}

func memoryLearnTo(m *Model, thread p.ThreadID) *Model {
	m.options.Thread = thread
	return m
}

func TestMemoryLearnQuitCancelsTheExtractionInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopped := make(chan error, 1)
		calls := 0
		extract := func(ctx context.Context, _ string, _ p.ThreadID) error {
			calls++
			<-ctx.Done()
			stopped <- ctx.Err()
			return ctx.Err()
		}
		m, _ := memoryLearnModel(t, memoryLearnFirst, extract)
		m.options.Learn.Idle = 0
		cmd := memoryLearnSwitched(memoryLearnTo(m, memoryLearnSecond))
		go cmd()
		synctest.Wait()
		memoryLearnQuit(m)
		select {
		case err := <-stopped:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("stopped with %v", err)
			}
		default:
			t.Fatal("the extraction was still running after Biv quit")
		}
		if next := memoryLearnSwitched(memoryLearnTo(m, memoryLearnThird)); next != nil || calls != 1 {
			t.Fatalf("learning went on after quitting: %d calls", calls)
		}
	})
}

func TestMemoryLearnFailureLeavesTheConversationUntouched(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := &memoryLearnCalls{err: errors.New("engine refused")}
		m, _ := memoryLearnModel(t, memoryLearnFirst, calls.extract)
		_, cmd := m.Update(memoryLearnOpen(m, memoryLearnSecond))
		m.insert("half a thought")
		before := struct {
			thread        p.ThreadID
			input, notice string
			order         int
		}{m.options.Thread, m.input.text, m.notice, len(m.state.Order)}
		memoryLearnDrive(m, cmd)
		after := before
		after.thread, after.input, after.notice, after.order = m.options.Thread, m.input.text, m.notice, len(m.state.Order)
		if len(calls.got) != 1 || after != before || memoryLearnSlot(m).running != nil {
			t.Fatalf("calls %v, before %+v, after %+v", calls.got, before, after)
		}
	})
}
