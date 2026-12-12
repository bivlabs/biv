package core

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	burstWindow     = 10 * time.Minute
	burstMinimum    = 3
	defaultSwitchAt = 20
	defaultStopAt   = 3
)

type FailureSummary struct {
	Day              string             `json:"day"`
	From             time.Time          `json:"from"`
	To               time.Time          `json:"to"`
	ObservedAt       time.Time          `json:"observed_at"`
	Failures         int                `json:"failures"`
	Unknown          int                `json:"unknown"`
	UnknownRatio     float64            `json:"unknown_ratio"`
	ByReasonRoute    []ReasonRouteCount `json:"by_reason_route"`
	ByAction         []ActionOutcomes   `json:"by_action"`
	WaitedMS         int64              `json:"waited_ms"`
	FailedRuns       []FailedRunCount   `json:"failed_runs"`
	Bursts           []FailureBurst     `json:"bursts"`
	NewProviderCodes []string           `json:"new_provider_codes"`
	PlanLines        []FailurePlanLine  `json:"plan_lines"`
}

type ReasonRouteCount struct {
	Reason string `json:"failure_reason"`
	FailureRoute
	Count int `json:"count"`
}

type ActionOutcomes struct {
	Action        string  `json:"failure_action"`
	Total         int     `json:"total"`
	Recovered     int     `json:"recovered"`
	Exhausted     int     `json:"exhausted"`
	Stopped       int     `json:"stopped"`
	Unresolved    int     `json:"unresolved"`
	RecoveredRate float64 `json:"recovered_rate"`
	ExhaustedRate float64 `json:"exhausted_rate"`
}

type FailedRunCount struct {
	Reason   string `json:"failure_reason,omitempty"`
	Category string `json:"category"`
	Count    int    `json:"count"`
}

type FailureBurst struct {
	Reason string    `json:"failure_reason"`
	Count  int       `json:"count"`
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
}

type FailurePlanLine struct {
	RunID       RunID     `json:"run_id"`
	Sequence    uint64    `json:"sequence"`
	Time        time.Time `json:"time"`
	Reason      string    `json:"failure_reason"`
	Provider    string    `json:"provider"`
	Auth        string    `json:"auth"`
	Slot        string    `json:"slot,omitempty"`
	UsedPercent *float64  `json:"quota_used_pct,omitempty"`
	SwitchAt    int       `json:"switch_at_percent"`
	StopAt      int       `json:"stop_at_percent"`
	Line        string    `json:"line"`
}

type summaryFailure struct {
	run      RunID
	sequence uint64
	at       time.Time
	decision RecoveryDecision
	outcome  string
}

func (e *Engine) FailureSummary(day string) (FailureSummary, error) {
	now := time.Now()
	if day == "" {
		day = now.Format(time.DateOnly)
	}
	from, err := time.ParseInLocation(time.DateOnly, day, time.Local)
	if err != nil || from.Format(time.DateOnly) != day {
		return FailureSummary{}, fmt.Errorf("%w: day must be YYYY-MM-DD", ErrInvalid)
	}
	to := from.AddDate(0, 0, 1)
	within := func(at time.Time) bool { return !at.Before(from) && at.Before(to) }
	summary := FailureSummary{Day: day, From: from, To: to, ObservedAt: now.UTC(), ByReasonRoute: []ReasonRouteCount{},
		ByAction: []ActionOutcomes{}, FailedRuns: []FailedRunCount{}, Bursts: []FailureBurst{},
		NewProviderCodes: []string{}, PlanLines: []FailurePlanLine{}}
	var failures []*summaryFailure
	firstSeen := map[string]time.Time{}
	failedRuns := map[FailedRunCount]int{}
	for _, listed := range e.List() {
		e.mu.Lock()
		j := e.runs[listed.ID].journal
		e.mu.Unlock()
		j.mu.Lock()
		run := j.run
		var pending []*summaryFailure
		settle := func(outcome string) {
			for _, failure := range pending {
				failure.outcome = outcome
			}
			pending = nil
		}
		err := j.scanLocked(0, run.Sequence, func(event Event) error {
			switch {
			case event.Recovery != nil && event.Recovery.FailureReason != "":
				decision := *event.Recovery
				if code := decision.ProviderCode; code != "" {
					if first, ok := firstSeen[code]; !ok || event.Time.Before(first) {
						firstSeen[code] = event.Time
					}
				}
				if decision.Route == nil {
					decision.Route = &FailureRoute{Provider: run.Request.Provider, Auth: run.Request.Auth,
						Model: run.Request.Model, Slot: run.Request.ModelSlot}
				}
				failure := &summaryFailure{run: run.ID, sequence: event.Sequence, at: event.Time, decision: decision}
				if decision.Outcome == "" {
					pending = append(pending, failure)
				} else {
					settle("exhausted")
					failure.outcome = decision.Outcome
				}
				if within(event.Time) {
					failures = append(failures, failure)
				}
			case event.ModelMetrics != nil && event.ModelMetrics.Succeeded:
				settle("recovered")
			}
			return nil
		})
		j.mu.Unlock()
		if err != nil {
			return FailureSummary{}, err
		}
		if run.State == Failed && run.Failure != nil && within(run.UpdatedAt) {
			failedRuns[FailedRunCount{Reason: run.Failure.FailureReason, Category: run.Failure.Category}]++
		}
	}
	slices.SortFunc(failures, func(a, b *summaryFailure) int { return a.at.Compare(b.at) })
	routes := map[ReasonRouteCount]int{}
	actions := map[string]*ActionOutcomes{}
	times := map[string][]time.Time{}
	for _, failure := range failures {
		decision := failure.decision
		summary.Failures++
		if decision.FailureReason == "unknown" {
			summary.Unknown++
		}
		routes[ReasonRouteCount{Reason: decision.FailureReason, FailureRoute: *decision.Route}]++
		action := actions[decision.FailureAction]
		if action == nil {
			action = &ActionOutcomes{Action: decision.FailureAction}
			actions[decision.FailureAction] = action
		}
		action.Total++
		switch failure.outcome {
		case "recovered":
			action.Recovered++
		case "exhausted":
			action.Exhausted++
		case "stopped":
			action.Stopped++
		default:
			action.Unresolved++
		}
		summary.WaitedMS += decision.DelayMS
		times[decision.FailureReason] = append(times[decision.FailureReason], failure.at)
		line, err := e.planLine(failure)
		if err != nil {
			return FailureSummary{}, err
		}
		summary.PlanLines = append(summary.PlanLines, line)
	}
	if summary.Failures > 0 {
		summary.UnknownRatio = float64(summary.Unknown) / float64(summary.Failures)
	}
	for key, count := range routes {
		key.Count = count
		summary.ByReasonRoute = append(summary.ByReasonRoute, key)
	}
	slices.SortFunc(summary.ByReasonRoute, func(a, b ReasonRouteCount) int {
		return strings.Compare(a.Reason+"\x00"+string(a.Provider)+"\x00"+string(a.Auth)+"\x00"+a.Model+"\x00"+a.Account+"\x00"+a.Slot,
			b.Reason+"\x00"+string(b.Provider)+"\x00"+string(b.Auth)+"\x00"+b.Model+"\x00"+b.Account+"\x00"+b.Slot)
	})
	for _, action := range actions {
		action.RecoveredRate = float64(action.Recovered) / float64(action.Total)
		action.ExhaustedRate = float64(action.Exhausted) / float64(action.Total)
		summary.ByAction = append(summary.ByAction, *action)
	}
	slices.SortFunc(summary.ByAction, func(a, b ActionOutcomes) int { return strings.Compare(a.Action, b.Action) })
	for key, count := range failedRuns {
		key.Count = count
		summary.FailedRuns = append(summary.FailedRuns, key)
	}
	slices.SortFunc(summary.FailedRuns, func(a, b FailedRunCount) int {
		return strings.Compare(a.Reason+"\x00"+a.Category, b.Reason+"\x00"+b.Category)
	})
	reasons := make([]string, 0, len(times))
	for reason := range times {
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)
	for _, reason := range reasons {
		summary.Bursts = append(summary.Bursts, bursts(reason, times[reason])...)
	}
	for code, first := range firstSeen {
		if within(first) {
			summary.NewProviderCodes = append(summary.NewProviderCodes, code)
		}
	}
	sort.Strings(summary.NewProviderCodes)
	return summary, nil
}

func bursts(reason string, times []time.Time) []FailureBurst {
	var found []FailureBurst
	for i := 0; i < len(times); {
		j := i
		for j < len(times) && times[j].Sub(times[i]) <= burstWindow {
			j++
		}
		if j-i >= burstMinimum {
			found = append(found, FailureBurst{Reason: reason, Count: j - i, From: times[i], To: times[j-1]})
			i = j
			continue
		}
		i++
	}
	return found
}

func (e *Engine) planLine(failure *summaryFailure) (FailurePlanLine, error) {
	decision := failure.decision
	line := FailurePlanLine{RunID: failure.run, Sequence: failure.sequence, Time: failure.at, Reason: decision.FailureReason,
		Provider: string(decision.Route.Provider), Auth: string(decision.Route.Auth), Slot: decision.Route.Slot,
		UsedPercent: decision.QuotaUsedPct, SwitchAt: defaultSwitchAt, StopAt: defaultStopAt, Line: "unknown"}
	if line.Slot != "" {
		slot, found, err := e.Roster.Slot(line.Slot)
		if err != nil {
			return FailurePlanLine{}, err
		}
		if found {
			line.SwitchAt, line.StopAt = slot.SwitchAt, slot.StopAt
		}
	}
	if line.UsedPercent != nil {
		switch left := 100 - *line.UsedPercent; {
		case left <= float64(line.StopAt):
			line.Line = "stop"
		case left <= float64(line.SwitchAt):
			line.Line = "switch"
		default:
			line.Line = "above"
		}
	}
	return line, nil
}
