package core

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type UsageCounter = protocol.UsageCounter

type UsageGroup struct {
	Provider       provider.Name           `json:"provider"`
	Auth           provider.AuthMode       `json:"auth"`
	Model          string                  `json:"model"`
	Purpose        string                  `json:"purpose"`
	Attempts       int                     `json:"attempts"`
	Succeeded      int                     `json:"succeeded"`
	Failed         int                     `json:"failed"`
	OutcomeUnknown int                     `json:"outcome_unknown"`
	UsageEvents    int                     `json:"usage_events"`
	Tokens         map[string]UsageCounter `json:"tokens"`
}

type UsageSource struct {
	RunID    RunID  `json:"run_id"`
	Sequence uint64 `json:"sequence"`
}

type UsageReport struct {
	ObservedAt time.Time              `json:"observed_at"`
	Workspace  string                 `json:"workspace,omitempty"`
	Scope      string                 `json:"scope"`
	Billing    string                 `json:"billing"`
	Quota      string                 `json:"quota"`
	Sources    []UsageSource          `json:"sources"`
	Groups     []UsageGroup           `json:"groups"`
	Zone       string                 `json:"zone,omitempty"`
	Days       []protocol.UsageBucket `json:"days,omitempty"`
	Plan       []protocol.PlanShare   `json:"plan,omitempty"`

	Conversations     []protocol.UsageBucket `json:"conversations,omitempty"`
	MoreConversations int                    `json:"more_conversations,omitempty"`
}

type usageAttempt struct {
	purpose string
	metrics *ModelMetrics
	usage   *provider.Usage
	at      time.Time
}

func appendUsageAttempt(out []usageAttempt, event Event) []usageAttempt {
	purpose := event.Purpose
	if purpose == "" {
		purpose = "generation"
	}
	switch {
	case event.Kind == "model_request":
		out = append(out, usageAttempt{purpose: "generation"})
	case event.Kind == "compaction_started":
		out = append(out, usageAttempt{purpose: "compaction"})
	case event.Kind == "model_metrics" && event.ModelMetrics != nil:
		if len(out) == 0 || out[len(out)-1].metrics != nil || out[len(out)-1].purpose != purpose {
			out = append(out, usageAttempt{purpose: purpose})
		}
		a := &out[len(out)-1]
		a.metrics = event.ModelMetrics
		if purpose == "generation" && !a.metrics.Succeeded {
			a.purpose = "failed_attempt"
		}
	case event.Kind == "usage" && event.Usage != nil:
		if len(out) == 0 || out[len(out)-1].usage != nil || out[len(out)-1].purpose != purpose {
			out = append(out, usageAttempt{purpose: purpose})
		}
		out[len(out)-1].usage = event.Usage
	default:
		return out
	}
	out[len(out)-1].at = event.Time
	return out
}

type usageRun struct {
	run      Run
	attempts []usageAttempt
	turns    []usageTurn
	start    *PlanReading
}

type usageTurn struct {
	at         time.Time
	start, end *PlanReading
}

func (u *usageRun) observe(event Event) {
	u.attempts = appendUsageAttempt(u.attempts, event)
	switch r := event.PlanReading; {
	case r == nil:
	case event.Kind == "message":
		u.start = r
	default:
		u.turns = append(u.turns, usageTurn{at: event.Time, start: u.start, end: r})
	}
}

func readUsageRun(e *Engine, id RunID) (usageRun, error) {
	e.mu.Lock()
	j := e.runs[id].journal
	e.mu.Unlock()
	j.mu.Lock()
	defer j.mu.Unlock()
	u := usageRun{run: j.run}
	err := j.scanLocked(0, u.run.Sequence, func(event Event) error {
		u.observe(event)
		return nil
	})
	return u, err
}

func usageTurns(u usageRun) []usageTurn {
	r := u.run
	if r.ParentRunID != "" || r.Depth != 0 || r.Request.Loop.Version != 1 || r.Request.Auth != provider.OAuth || MemoryExtractionRun(r) {
		return nil
	}
	if len(u.turns) == 0 && r.State != Running {
		return []usageTurn{{at: r.UpdatedAt}}
	}
	return u.turns
}

func countTokens(tokens map[string]UsageCounter, usage *provider.Usage) error {
	var normalized provider.TokenUsage
	if usage != nil && usage.Normalized != nil {
		normalized = *usage.Normalized
	}
	for name, value := range map[string]*int64{
		"total_input": normalized.TotalInputTokens, "ordinary_input": normalized.OrdinaryInputTokens,
		"cache_read": normalized.CacheReadTokens, "cache_write": normalized.CacheWriteTokens,
		"output": normalized.OutputTokens,
	} {
		counter := tokens[name]
		if value == nil {
			counter.Unreported++
		} else {
			if *value < 0 || counter.Value != nil && *counter.Value > math.MaxInt64-*value {
				return fmt.Errorf("%w: usage sum is invalid or exceeds int64", ErrInvalid)
			}
			sum := *value
			if counter.Value != nil {
				sum += *counter.Value
			}
			counter.Value = &sum
			counter.Reported++
		}
		tokens[name] = counter
	}
	return nil
}

func usageWorkspace(workspace string) (string, error) {
	if workspace == "" {
		return "", nil
	}
	if !filepath.IsAbs(workspace) {
		return "", fmt.Errorf("%w: absolute workspace required", ErrInvalid)
	}
	return filepath.Clean(workspace), nil
}

func usageZone(now time.Time) string { return now.Format("MST-07:00") }

func (e *Engine) Usage(ctx context.Context, q UsageSpanQuery) (UsageReport, error) {
	workspace, err := usageWorkspace(q.Workspace)
	if err != nil {
		return UsageReport{}, err
	}
	spans, err := UsageSpans(ctx, e, q)
	if err != nil {
		return UsageReport{}, err
	}
	report := UsageReport{ObservedAt: spans.ObservedAt, Workspace: workspace,
		Scope: "retained-core-journals", Billing: "unmeasured", Quota: "unmeasured",
		Sources: []UsageSource{}, Groups: []UsageGroup{}, Zone: spans.Zone, Days: spans.Days,
		Conversations: spans.Conversations, MoreConversations: spans.MoreConversations}
	plan := newUsageSum()
	groups := make(map[string]*UsageGroup)
	for _, listed := range e.List() {
		if workspace != "" && listed.Request.Workspace != workspace {
			continue
		}
		u, err := readUsageRun(e, listed.ID)
		if err != nil {
			return UsageReport{}, err
		}
		run := u.run
		report.Sources = append(report.Sources, UsageSource{run.ID, run.Sequence})
		for _, turn := range usageTurns(u) {
			plan.addTurn(ComparePlan(turn.start, turn.end), turn.at)
		}
		for _, a := range u.attempts {
			route := run.Request
			key := string(route.Provider) + "\x00" + string(route.Auth) + "\x00" + route.Model + "\x00" + a.purpose
			g := groups[key]
			if g == nil {
				g = &UsageGroup{Provider: route.Provider, Auth: route.Auth, Model: route.Model,
					Purpose: a.purpose, Tokens: make(map[string]UsageCounter)}
				groups[key] = g
			}
			g.Attempts++
			switch {
			case a.metrics == nil:
				g.OutcomeUnknown++
			case a.metrics.Succeeded:
				g.Succeeded++
			default:
				g.Failed++
			}
			if a.usage != nil {
				g.UsageEvents++
			}
			if err := countTokens(g.Tokens, a.usage); err != nil {
				return UsageReport{}, err
			}
		}
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		report.Groups = append(report.Groups, *groups[key])
	}
	sort.Slice(report.Sources, func(i, j int) bool { return report.Sources[i].RunID < report.Sources[j].RunID })
	report.Plan = plan.bucket().Plan
	return report, nil
}

func TreeUsage(e *Engine, tree TaskList) (protocol.UsageSplit, error) {
	split := newUsageSplit()
	for _, task := range tree.Tasks {
		u, err := readUsageRun(e, task.ID)
		if err != nil {
			return protocol.UsageSplit{}, err
		}
		for _, a := range u.attempts {
			if err := split.add(u.run, a); err != nil {
				return protocol.UsageSplit{}, err
			}
		}
	}
	out := split.out()
	out.Billing = "unmeasured"
	return out, nil
}

const (
	usageDefaultDays      = 14
	usageMaxDays          = 35
	usageMaxConversations = 100
)

type UsageSpanQuery struct {
	Workspace string
	Days      int
	Now       time.Time
}

func UsageSpans(ctx context.Context, e *Engine, q UsageSpanQuery) (protocol.UsageReadResult, error) {
	workspace, err := usageWorkspace(q.Workspace)
	if q.Days == 0 {
		q.Days = usageDefaultDays
	}
	if err == nil && (q.Days < 1 || q.Days > usageMaxDays) {
		err = fmt.Errorf("%w: days must be 1 to %d", ErrInvalid, usageMaxDays)
	}
	if err != nil {
		return protocol.UsageReadResult{}, err
	}
	t := newUsageTally(q.Now, q.Days)
	all := e.List()
	runs := make(map[RunID]Run, len(all))
	for _, r := range all {
		runs[r.ID] = r
	}
	for _, listed := range all {
		if err := ctx.Err(); err != nil {
			return protocol.UsageReadResult{}, err
		}
		if workspace != "" && listed.Request.Workspace != workspace || !listed.CreatedAt.Before(t.to) ||
			listed.State != Running && listed.UpdatedAt.Before(t.from) {
			continue
		}
		u, err := readUsageRun(e, listed.ID)
		if err != nil {
			return protocol.UsageReadResult{}, err
		}
		if err := t.add(u, usageConversation(u.run, runs)); err != nil {
			return protocol.UsageReadResult{}, err
		}
	}
	out := protocol.UsageReadResult{ObservedAt: q.Now.UTC(), Zone: usageZone(q.Now), Billing: "unmeasured",
		From: t.from, To: t.to, Total: t.total.bucket(), Days: []protocol.UsageBucket{}, Conversations: []protocol.UsageBucket{}}
	for _, d := range t.days {
		out.Days = append(out.Days, d.bucket())
	}
	latest := slices.SortedFunc(func(yield func(*usageSum) bool) {
		for _, c := range t.conversations {
			if !yield(c) {
				return
			}
		}
	}, func(a, b *usageSum) int {
		return cmp.Or(b.last.Compare(a.last), cmp.Compare(a.out.Thread, b.out.Thread))
	})
	out.MoreConversations = max(0, len(latest)-usageMaxConversations)
	latest = latest[:min(len(latest), usageMaxConversations)]
	labels := map[string]map[SessionID]SessionLabel{}
	for _, c := range latest {
		b := c.bucket()
		first := usageFirstRun(SessionID(b.Thread), all)
		b.Workspace = first.Request.Workspace
		if first.ID != "" && labels[b.Workspace] == nil {
			ls, err := e.SessionLabels(b.Workspace)
			if err != nil {
				return protocol.UsageReadResult{}, err
			}
			labels[b.Workspace] = make(map[SessionID]SessionLabel, len(ls))
			for _, l := range ls {
				labels[b.Workspace][l.SessionID] = l
			}
		}
		if b.Title, err = SessionTitle(e, labels[b.Workspace][SessionID(b.Thread)], first); err != nil {
			return protocol.UsageReadResult{}, err
		}
		out.Conversations = append(out.Conversations, b)
	}
	return out, nil
}

func usageConversation(run Run, runs map[RunID]Run) SessionID {
	if x := run.Request.MemoryExtraction; x != nil {
		return x.SessionID
	}
	for run.ParentRunID != "" {
		parent, ok := runs[run.ParentRunID]
		if !ok {
			break
		}
		run = parent
	}
	return run.SessionID
}

func usageFirstRun(session SessionID, runs []Run) Run {
	for _, r := range runs {
		if r.SessionID == session && r.SessionIndex == 1 && r.ParentRunID == "" && r.Depth == 0 && !MemoryExtractionRun(r) {
			return r
		}
	}
	return Run{}
}
