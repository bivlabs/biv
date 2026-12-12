package screen

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

const usedPlanDays = 14

type usedPlanPeer interface {
	PlanUsageAvailable() bool
	ReadPlanUsage(context.Context, p.UsageReadParams) (p.UsageReadResult, error)
}

type usedPlanState struct {
	asked  int
	cancel context.CancelFunc
	shown  bool
	used   parts.UsedState
}

type usedPlanReply struct {
	asked  int
	thread p.ThreadID
	result p.UsageReadResult
	err    error
}

func init() {
	register(feature{name: "used-plan", rank: 30, message: usedPlanMessage})
}

func usedPlanAsk(m *Model) tea.Cmd {
	s := slot[usedPlanState](m)
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.asked++
	s.shown, s.used = false, parts.UsedState{}
	peer, ok := m.threads.(usedPlanPeer)
	if !ok || !peer.PlanUsageAvailable() {
		return nil
	}
	workspace := m.options.Workspace
	if t := m.state.Threads[m.options.Thread]; t.Workspace != "" {
		workspace = t.Workspace
	}
	asked, thread := s.asked, m.options.Thread
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	s.cancel = cancel
	return func() tea.Msg {
		defer cancel()
		r, err := peer.ReadPlanUsage(ctx, p.UsageReadParams{Workspace: workspace, Days: usedPlanDays})
		return usedPlanReply{asked: asked, thread: thread, result: r, err: err}
	}
}

func usedPlanMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	r, ok := msg.(usedPlanReply)
	if !ok {
		return false, nil
	}
	s := slot[usedPlanState](m)
	if r.asked != s.asked || !limitsOpen(m) || r.thread != m.options.Thread || r.err != nil {
		return true, nil
	}
	s.cancel = nil
	s.shown, s.used = true, usedPlanFill(r.result, r.thread)
	return true, nil
}

func usedPlanRows(m *Model) []string {
	s := slot[usedPlanState](m)
	if !s.shown {
		return nil
	}
	return append([]string{""}, parts.UsedRows(m.frame, s.used)...)
}

func usedPlanFill(r p.UsageReadResult, thread p.ThreadID) parts.UsedState {
	var s parts.UsedState
	for _, c := range r.Conversations {
		if thread != "" && c.Thread == thread {
			s.Conversation = usedPlanSpan([]p.UsageBucket{c})
			s.Elsewhere = c.Elsewhere
			break
		}
	}
	n := len(r.Days)
	this, last := r.Days[max(0, n-7):], r.Days[max(0, n-14):max(0, n-7)]
	s.ThisWeek, s.LastWeek = usedPlanSpan(this), usedPlanSpan(last)
	for _, d := range r.Days[max(0, n-14):] {
		s.Elsewhere = s.Elsewhere || d.Elsewhere
	}
	return s
}

func usedPlanSpan(buckets []p.UsageBucket) parts.UsedSpan {
	var span parts.UsedSpan
	at := map[[2]string]int{}
	for _, b := range buckets {
		span.Turns += b.Turns
		span.Measured += b.Measured
		for _, share := range b.Plan {
			key := [2]string{share.Provider, share.Window}
			i, seen := at[key]
			if !seen {
				i = len(span.Plan)
				at[key] = i
				span.Plan = append(span.Plan, p.PlanShare{Provider: share.Provider, Window: share.Window})
			}
			span.Plan[i].EstimatedUsedPercent += share.EstimatedUsedPercent
			span.Plan[i].Turns += share.Turns
		}
	}
	return span
}
