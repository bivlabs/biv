package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/protocol"
)

const (
	quotaFresh        = quota.FreshFor
	quotaQueryTimeout = 20 * time.Second
)

type QuotaQuery struct {
	Provider provider.Name     `json:"provider"`
	Auth     provider.AuthMode `json:"auth"`
}

type PlanReading struct {
	Provider   string                 `json:"provider"`
	ObservedAt time.Time              `json:"observed_at"`
	Windows    []quota.Window         `json:"windows"`
	Elsewhere  *protocol.PlanActivity `json:"elsewhere,omitempty"`
	Previous   *PlanObservation       `json:"previous,omitempty"`
}

type PlanObservation struct {
	ObservedAt time.Time      `json:"observed_at"`
	Windows    []quota.Window `json:"windows"`
}

func ComparePlan(start, end *PlanReading) []protocol.PlanUsage {
	if start == nil || end == nil || start.Provider != end.Provider || end.ObservedAt.Before(start.ObservedAt) {
		return nil
	}
	u := protocol.PlanUsage{Provider: end.Provider, Elsewhere: start.Elsewhere}
	highest, tightComparable := -1.0, false
	for _, after := range end.Windows {
		if after.ResetAt != nil && !after.ResetAt.After(end.ObservedAt) {
			continue
		}
		comparable := false
		for _, before := range start.Windows {
			if before.Name == after.Name && before.ResetAt != nil && after.ResetAt != nil &&
				before.ResetAt.Equal(*after.ResetAt) && before.UsedPercent <= after.UsedPercent {
				change := protocol.PlanWindowChange{Window: after.Name, ResetsAt: *after.ResetAt,
					BeforeUsedPercent: before.UsedPercent, AfterUsedPercent: after.UsedPercent}
				change.EstimatedUsedPercent = new(estimatedUsed(change, start, end.ObservedAt))
				u.Windows = append(u.Windows, change)
				comparable = true
				break
			}
		}
		if after.UsedPercent > highest {
			highest, tightComparable = after.UsedPercent, comparable
		}
	}
	if !tightComparable {
		return nil
	}
	return []protocol.PlanUsage{u}
}

func estimatedUsed(change protocol.PlanWindowChange, start *PlanReading, end time.Time) float64 {
	delta := change.AfterUsedPercent - change.BeforeUsedPercent
	prior := start.Previous
	if prior == nil || !prior.ObservedAt.Before(start.ObservedAt) {
		return delta
	}
	for _, w := range prior.Windows {
		rise := change.BeforeUsedPercent - w.UsedPercent
		if w.Name == change.Window && w.ResetAt != nil && w.ResetAt.Equal(change.ResetsAt) && rise > 0 {
			gap, length := start.ObservedAt.Sub(prior.ObservedAt), end.Sub(start.ObservedAt)
			others := rise * min(1, float64(length)/float64(gap))
			return max(0, delta-others)
		}
	}
	return delta
}

func reading(s quota.Status) *PlanReading {
	return &PlanReading{Provider: s.Provider, ObservedAt: s.ObservedAt, Windows: s.Windows}
}

func startPlanReading(ctx context.Context, e *Engine, request Request) *PlanReading {
	if request.Loop.Version != 1 || request.Auth != provider.OAuth {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, waitOr(e.waits.planRead, 2*time.Second))
	defer cancel()
	answer := make(chan *PlanReading, 1)
	go func() { answer <- samplePlan(ctx, e, request) }()
	select {
	case <-ctx.Done():
		return nil
	case r := <-answer:
		if ctx.Err() != nil {
			return nil
		}
		return r
	}
}

func samplePlan(ctx context.Context, e *Engine, request Request) *PlanReading {
	statuses, err := e.Quota.List()
	if err != nil && !errors.Is(err, quota.ErrUnreadable) {
		return nil
	}
	now := e.now()
	var previous quota.Status
	for _, s := range statuses {
		if s.Provider == string(request.Provider) && s.Auth == string(request.Auth) &&
			s.BindingID == request.AuthBindingID && !s.ObservedAt.After(now) {
			if now.Sub(s.ObservedAt) <= quota.FreshFor {
				return reading(s)
			}
			previous = s
			break
		}
	}
	backend, err := e.routes.Backend(ctx, request.Provider, request.Auth)
	reader, ok := backend.(provider.QuotaReader)
	if err != nil || !ok || ctx.Err() != nil {
		return nil
	}
	status, err := queryProviderQuota(ctx, e, reader, request)
	if err != nil || ctx.Err() != nil || e.Quota.Record(status) != nil {
		return nil
	}
	r := reading(status)
	if !previous.ObservedAt.IsZero() {
		r.Previous = &PlanObservation{ObservedAt: previous.ObservedAt}
		for _, w := range previous.Windows {
			r.Previous.Windows = append(r.Previous.Windows, quota.Window{Name: w.Name, UsedPercent: w.UsedPercent, ResetAt: w.ResetAt})
		}
	}
	for _, w := range r.Windows {
		for _, old := range previous.Windows {
			delta := w.UsedPercent - old.UsedPercent
			if w.Name == old.Name && w.ResetAt != nil && old.ResetAt != nil && w.ResetAt.Equal(*old.ResetAt) &&
				w.ResetAt.After(r.ObservedAt) && delta >= 1 && (r.Elsewhere == nil || delta > r.Elsewhere.UsedPercent) {
				r.Elsewhere = &protocol.PlanActivity{Window: w.Name, UsedPercent: delta, AgeMS: r.ObservedAt.Sub(previous.ObservedAt).Milliseconds()}
			}
		}
	}
	return r
}

func quotaStatus(request Request, reported *provider.Quota, source string, now time.Time) quota.Status {
	status := quota.Status{Provider: string(request.Provider), Auth: string(request.Auth),
		BindingID: request.AuthBindingID, ObservedAt: now.UTC(), Source: source}
	for _, window := range reported.Windows {
		entry := quota.Window{Name: window.Name, UsedPercent: window.UsedPercent, Minutes: window.Minutes}
		if !window.ResetAt.IsZero() {
			at := window.ResetAt.UTC()
			entry.ResetAt = &at
		}
		status.Windows = append(status.Windows, entry)
	}
	return status
}

func (e *Engine) recordQuota(request Request, reported *provider.Quota, source string) (quota.Status, error) {
	if reported == nil || len(reported.Windows) == 0 {
		return quota.Status{}, nil
	}
	return storeQuota(e, quotaStatus(request, reported, source, e.now()))
}

func storeQuota(e *Engine, status quota.Status) (quota.Status, error) {
	if err := e.Quota.Record(status); err != nil {
		return quota.Status{}, fmt.Errorf("record quota status: %w", err)
	}
	return status, nil
}

func (e *Engine) QueryQuota(ctx context.Context, query QuotaQuery) (quota.Status, error) {
	if query.Auth != provider.OAuth {
		return quota.Status{}, fmt.Errorf("%w: plan windows belong to a subscription route", ErrInvalid)
	}
	backend, err := e.routes.Backend(ctx, query.Provider, query.Auth)
	if err != nil {
		return quota.Status{}, err
	}
	reader, ok := backend.(provider.QuotaReader)
	if !ok {
		return quota.Status{}, fmt.Errorf("%w: this provider cannot be asked for plan windows", ErrInvalid)
	}
	request, release, err := e.acquireAuth(ctx, Request{Provider: query.Provider, Auth: query.Auth})
	if err != nil {
		return quota.Status{}, err
	}
	if release != nil {
		defer release()
	}
	statuses, err := e.Quota.List()
	if err != nil && !errors.Is(err, quota.ErrUnreadable) {
		return quota.Status{}, err
	}
	now := e.now()
	for _, status := range statuses {
		if status.Provider == string(request.Provider) && status.Auth == string(request.Auth) &&
			status.BindingID == request.AuthBindingID && !status.ObservedAt.After(now) && now.Sub(status.ObservedAt) < quotaFresh {
			return status, nil
		}
	}
	status, err := queryProviderQuota(ctx, e, reader, request)
	if err != nil {
		return quota.Status{}, err
	}
	return storeQuota(e, status)
}

func queryProviderQuota(ctx context.Context, e *Engine, reader provider.QuotaReader, request Request) (quota.Status, error) {
	credential, err := e.credentialsForRequest(ctx, request)
	if err != nil {
		return quota.Status{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, quotaQueryTimeout)
	defer cancel()
	reported, err := reader.ReadQuota(ctx, credential)
	if err != nil {
		return quota.Status{}, err
	}
	if reported == nil {
		return quota.Status{}, fmt.Errorf("%w: the provider reported no plan windows", ErrInvalid)
	}
	return quotaStatus(request, reported, "query", e.now()), nil
}

func interactiveReadCap(q *Request, reads int) {
	o := turnpolicy.Interactive(turnpolicy.Grants{Write: q.AllowWrite, Exec: q.AllowExec}, false, reads)
	q.Research, q.Browser = o.Research, o.Browser
}

func reportedResearchBudget(statuses []quota.Status, q Request, stop int, now time.Time) int {
	if q.Auth == provider.OAuth {
		if w := quota.LimitingWindow(statuses, string(q.Provider), string(q.Auth), q.AuthBindingID, q.Model, now); w != nil {
			return turnpolicy.ResearchBudget(&w.UsedPercent, stop)
		}
	}
	return turnpolicy.ResearchBudget(nil, stop)
}

type usageTally struct {
	from, to      time.Time
	day           map[string]int
	total         *usageSum
	days          []*usageSum
	conversations map[SessionID]*usageSum
}

func newUsageTally(now time.Time, days int) *usageTally {
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	t := &usageTally{from: today.AddDate(0, 0, 1-days), to: today.AddDate(0, 0, 1), day: map[string]int{},
		total: newUsageSum(), conversations: map[SessionID]*usageSum{}}
	for i := range days {
		s := newUsageSum()
		s.out.Day = t.from.AddDate(0, 0, i).Format(time.DateOnly)
		t.day[s.out.Day] = i
		t.days = append(t.days, s)
	}
	return t
}

func (t *usageTally) sums(at time.Time, conversation SessionID) []*usageSum {
	i, ok := t.day[at.In(t.from.Location()).Format(time.DateOnly)]
	if !ok || at.Before(t.from) || !at.Before(t.to) {
		return nil
	}
	out := []*usageSum{t.total, t.days[i]}
	if conversation != "" {
		c := t.conversations[conversation]
		if c == nil {
			c = newUsageSum()
			c.out.Thread = protocol.ThreadID(conversation)
			t.conversations[conversation] = c
		}
		out = append(out, c)
	}
	return out
}

func (t *usageTally) add(u usageRun, conversation SessionID) error {
	background := MemoryExtractionRun(u.run)
	for _, a := range u.attempts {
		for _, s := range t.sums(a.at, conversation) {
			s.seen(a.at)
			tokens := s.tokens
			if background {
				tokens = s.background
			}
			if err := countTokens(tokens, a.usage); err != nil {
				return err
			}
			if err := s.split.add(u.run, a); err != nil {
				return err
			}
		}
	}
	for _, turn := range usageTurns(u) {
		shares := ComparePlan(turn.start, turn.end)
		for _, s := range t.sums(turn.at, conversation) {
			s.addTurn(shares, turn.at)
		}
	}
	return nil
}

type usageSum struct {
	out                protocol.UsageBucket
	tokens, background map[string]UsageCounter
	split              *usageSplit
	plan               map[[2]string]*protocol.PlanShare
	last               time.Time
}

func newUsageSum() *usageSum {
	return &usageSum{tokens: map[string]UsageCounter{}, background: map[string]UsageCounter{},
		split: newUsageSplit(), plan: map[[2]string]*protocol.PlanShare{}}
}

func usageTokens(m map[string]UsageCounter) protocol.UsageTokens {
	return protocol.UsageTokens{TotalInput: m["total_input"], OrdinaryInput: m["ordinary_input"],
		CacheRead: m["cache_read"], CacheWrite: m["cache_write"], Output: m["output"]}
}

func (s *usageSum) seen(at time.Time) {
	if at.After(s.last) {
		s.last = at
	}
}

func (s *usageSum) addTurn(shares []protocol.PlanUsage, at time.Time) {
	s.seen(at)
	s.out.Turns++
	if len(shares) == 0 {
		return
	}
	s.out.Measured++
	for _, u := range shares {
		s.out.Elsewhere = s.out.Elsewhere || u.Elsewhere != nil
		for _, w := range u.Windows {
			if w.EstimatedUsedPercent == nil {
				continue
			}
			key := [2]string{u.Provider, w.Window}
			share := s.plan[key]
			if share == nil {
				share = &protocol.PlanShare{Provider: u.Provider, Window: w.Window}
				s.plan[key] = share
			}
			share.EstimatedUsedPercent += *w.EstimatedUsedPercent
			share.Turns++
		}
	}
}

func (s *usageSum) bucket() protocol.UsageBucket {
	out := s.out
	split := s.split.out()
	out.Tokens, out.Background, out.Split = usageTokens(s.tokens), usageTokens(s.background), &split
	out.Plan = []protocol.PlanShare{}
	for _, key := range slices.SortedFunc(func(yield func([2]string) bool) {
		for key := range s.plan {
			if !yield(key) {
				return
			}
		}
	}, func(a, b [2]string) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1])) }) {
		out.Plan = append(out.Plan, *s.plan[key])
	}
	return out
}

const (
	usageLead = iota
	usageHelpers
	usageOther
)

type usageSplit struct {
	roles   [3]map[string]UsageCounter
	total   map[string]UsageCounter
	helpers map[RunID]bool
}

func newUsageSplit() *usageSplit {
	s := &usageSplit{total: map[string]UsageCounter{}, helpers: map[RunID]bool{}}
	for i := range s.roles {
		s.roles[i] = map[string]UsageCounter{}
	}
	return s
}

func usageRole(run Run, purpose string) int {
	goal := run.Request.Goal
	switch {
	case purpose != "generation" && purpose != "failed_attempt", MemoryExtractionRun(run),
		goal != nil && (goal.Purpose == goalCheckPurpose || goal.Purpose == memoryReflectionPurpose):
		return usageOther
	case run.ParentRunID != "" || run.Depth != 0:
		return usageHelpers
	}
	return usageLead
}

func (s *usageSplit) add(run Run, a usageAttempt) error {
	role := usageRole(run, a.purpose)
	if role == usageHelpers {
		s.helpers[run.ID] = true
	}
	if err := countTokens(s.roles[role], a.usage); err != nil {
		return err
	}
	return countTokens(s.total, a.usage)
}

func (s *usageSplit) out() protocol.UsageSplit {
	return protocol.UsageSplit{Lead: usageTokens(s.roles[usageLead]), Helpers: usageTokens(s.roles[usageHelpers]),
		Other: usageTokens(s.roles[usageOther]), Total: usageTokens(s.total), HelperRuns: len(s.helpers)}
}
