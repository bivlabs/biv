package core

import (
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/protocol"
)

func TestUsageSpansDaysAndConversationsSumToTheTotal(t *testing.T) {
	zone := time.FixedZone("KST", 9*3600)
	at := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2026, month, day, hour, minute, 0, 0, zone).UTC()
	}
	used := func(input int64, output *int64) *provider.Usage {
		return &provider.Usage{Known: true, Normalized: &provider.TokenUsage{TotalInputTokens: &input, OutputTokens: output}}
	}
	reset, refilled := at(12, 9, 0, 0), at(12, 10, 0, 0)
	reading := func(when time.Time, percent float64, reset time.Time) *PlanReading {
		return &PlanReading{Provider: "openai", ObservedAt: when, Windows: []quota.Window{{Name: "seven_day", UsedPercent: percent, ResetAt: &reset}}}
	}
	five, three, two := int64(5), int64(3), int64(2)
	subscription := Request{Provider: provider.OpenAI, Auth: provider.OAuth, Loop: LoopRequest{Version: 1}, Workspace: "/w"}
	apiKey := Request{Provider: provider.OpenAI, Auth: provider.APIKey, Workspace: "/w"}
	helper := subscription
	helper.Loop = LoopRequest{}
	learning := helper
	learning.MemoryExtraction = &MemoryExtraction{SessionID: "s2"}
	runs := []struct {
		run    Run
		events []Event
	}{
		{Run{ID: "old", SessionID: "s3", SessionIndex: 1, State: Completed, Request: apiKey}, []Event{
			{Kind: "model_request", Time: at(11, 30, 12, 0)}, {Kind: "usage", Time: at(11, 30, 12, 1), Usage: used(1000, &five)}}},
		{Run{ID: "r1", SessionID: "s1", SessionIndex: 1, State: Completed, Request: subscription}, []Event{
			{Kind: "message", Time: at(12, 1, 23, 30), PlanReading: reading(at(12, 1, 23, 30), 10, reset)},
			{Kind: "model_request", Time: at(12, 1, 23, 31)}, {Kind: "usage", Time: at(12, 1, 23, 40), Usage: used(100, &five)},
			{Kind: "completion_verdict", Time: at(12, 2, 0, 30), PlanReading: reading(at(12, 2, 0, 30), 12.5, reset)}}},
		{Run{ID: "h1", SessionID: "h1", ParentRunID: "r1", RootRunID: "r1", Depth: 1, State: Completed, Request: helper}, []Event{
			{Kind: "model_request", Time: at(12, 2, 1, 0)}, {Kind: "usage", Time: at(12, 2, 1, 1), Usage: used(40, &three)}}},
		{Run{ID: "r2", SessionID: "s2", SessionIndex: 1, State: Completed, Request: apiKey}, []Event{
			{Kind: "model_request", Time: at(12, 3, 9, 0)}, {Kind: "usage", Time: at(12, 3, 9, 1), Usage: used(7, nil)}}},
		{Run{ID: "r3", SessionID: "s1", SessionIndex: 2, State: Completed, Request: subscription}, []Event{
			{Kind: "message", Time: at(12, 3, 7, 0), PlanReading: reading(at(12, 3, 7, 0), 40, reset)},
			{Kind: "state", Time: at(12, 3, 8, 0), PlanReading: reading(at(12, 3, 8, 0), 1, refilled)}}},
		{Run{ID: "x1", SessionID: "x1", SessionIndex: 1, State: Completed, Request: learning}, []Event{
			{Kind: "model_request", Time: at(12, 3, 9, 30)}, {Kind: "usage", Time: at(12, 3, 9, 31), Usage: used(20, &two)}}},
	}
	all := map[RunID]Run{}
	for _, r := range runs {
		all[r.run.ID] = r.run
	}
	tally := newUsageTally(time.Date(2026, 12, 3, 10, 0, 0, 0, zone), 3)
	for _, r := range runs {
		u := usageRun{run: r.run}
		for _, event := range r.events {
			u.observe(event)
		}
		if err := tally.add(u, usageConversation(r.run, all)); err != nil {
			t.Fatal(err)
		}
	}
	total := tally.total.bucket()
	if len(tally.days) != 3 || tally.days[0].out.Day != "2026-12-01" || tally.days[2].out.Day != "2026-12-03" {
		t.Fatalf("days: %+v", tally.days)
	}
	if total.Turns != 2 || total.Measured != 1 || len(total.Plan) != 1 ||
		total.Plan[0] != (protocol.PlanShare{Provider: "openai", Window: "seven_day", EstimatedUsedPercent: 2.5, Turns: 1}) {
		t.Fatalf("plan total: %+v", total)
	}
	if in := tally.total.tokens["total_input"]; in.Value == nil || *in.Value != 147 || in.Reported != 3 {
		t.Fatalf("the old run or the learning was counted as conversation tokens: %+v", in)
	}
	if out := tally.total.tokens["output"]; out.Value == nil || *out.Value != 8 || out.Reported != 2 || out.Unreported != 1 {
		t.Fatalf("an unreported output was lost or invented: %+v", out)
	}
	if w := tally.total.tokens["cache_write"]; w.Value != nil || w.Unreported != 3 {
		t.Fatalf("a never-reported counter became a number: %+v", w)
	}
	if b := tally.total.background["total_input"]; b.Value == nil || *b.Value != 20 || b.Reported != 1 {
		t.Fatalf("learning: %+v", b)
	}
	if d := tally.days[1].bucket(); d.Turns != 1 || len(d.Plan) != 1 || *d.Tokens.TotalInput.Value != 40 {
		t.Fatalf("the share must land on the day the turn ended: %+v", d)
	}
	if len(tally.conversations) != 2 || tally.conversations["s3"] != nil {
		t.Fatalf("conversations: %v", tally.conversations)
	}
	s1, s2 := tally.conversations["s1"].bucket(), tally.conversations["s2"].bucket()
	if *s1.Tokens.TotalInput.Value != 140 || s1.Turns != 2 || s1.Measured != 1 {
		t.Fatalf("a helper's use belongs to its root's conversation: %+v", s1)
	}
	if s2.Turns != 0 || *s2.Background.TotalInput.Value != 20 || *s2.Tokens.TotalInput.Value != 7 {
		t.Fatalf("learning belongs to the conversation it learned from: %+v", s2)
	}
	for _, parts := range [][]*usageSum{tally.days, {tally.conversations["s1"], tally.conversations["s2"]}} {
		var turns, measured int
		var plan float64
		tokens, background := map[string]UsageCounter{}, map[string]UsageCounter{}
		for _, part := range parts {
			b := part.bucket()
			turns, measured = turns+b.Turns, measured+b.Measured
			for _, s := range b.Plan {
				plan += s.EstimatedUsedPercent
			}
			usageSpansAddCounters(tokens, part.tokens)
			usageSpansAddCounters(background, part.background)
		}
		if turns != total.Turns || measured != total.Measured || plan != total.Plan[0].EstimatedUsedPercent {
			t.Fatalf("parts do not sum to the total: %d %d %g", turns, measured, plan)
		}
		for _, name := range []string{"total_input", "ordinary_input", "cache_read", "cache_write", "output"} {
			if !usageSpansSameCounter(tokens[name], tally.total.tokens[name]) || !usageSpansSameCounter(background[name], tally.total.background[name]) {
				t.Fatalf("%s: parts %+v/%+v, total %+v/%+v", name, tokens[name], background[name], tally.total.tokens[name], tally.total.background[name])
			}
		}
	}
}

func TestUsageSpansMarkOtherActivityLeftOut(t *testing.T) {
	zone := time.FixedZone("KST", 9*3600)
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, zone).UTC() }
	reset, refilled := at(9, 0), at(10, 0)
	other := &protocol.PlanActivity{Window: "seven_day", UsedPercent: 2, AgeMS: 60000}
	reading := func(when time.Time, percent float64, reset time.Time, elsewhere *protocol.PlanActivity) *PlanReading {
		return &PlanReading{Provider: "openai", ObservedAt: when, Elsewhere: elsewhere,
			Windows: []quota.Window{{Name: "seven_day", UsedPercent: percent, ResetAt: &reset}}}
	}
	subscription := Request{Provider: provider.OpenAI, Auth: provider.OAuth, Loop: LoopRequest{Version: 1}, Workspace: "/w"}
	turn := func(id RunID, session SessionID, day int, start, end *PlanReading) (Run, []Event) {
		return Run{ID: id, SessionID: session, SessionIndex: 1, State: Completed, Request: subscription}, []Event{
			{Kind: "message", Time: at(day, 9), PlanReading: start}, {Kind: "completion_verdict", Time: at(day, 10), PlanReading: end}}
	}
	tally := newUsageTally(time.Date(2026, 12, 3, 12, 0, 0, 0, zone), 3)
	for _, r := range []struct {
		id      RunID
		session SessionID
		day     int
		start   *PlanReading
		end     *PlanReading
	}{
		{"seen", "s1", 1, reading(at(1, 9), 10, reset, other), reading(at(1, 10), 13, reset, nil)},
		{"alone", "s2", 2, reading(at(2, 9), 20, reset, nil), reading(at(2, 10), 21, reset, nil)},
		{"unmeasured", "s3", 3, reading(at(3, 9), 30, reset, other), reading(at(3, 10), 1, refilled, nil)},
	} {
		run, events := turn(r.id, r.session, r.day, r.start, r.end)
		u := usageRun{run: run}
		for _, event := range events {
			u.observe(event)
		}
		if err := tally.add(u, run.SessionID); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]bool{"total": tally.total.bucket().Elsewhere}
	for i, d := range tally.days {
		got[fmt.Sprintf("day%d", i+1)] = d.bucket().Elsewhere
	}
	for id, c := range tally.conversations {
		got[string(id)] = c.bucket().Elsewhere
	}
	want := map[string]bool{"total": true, "day1": true, "day2": false, "day3": false, "s1": true, "s2": false, "s3": false}
	if !maps.Equal(got, want) {
		t.Fatalf("elsewhere %v, want %v", got, want)
	}
	if d := tally.days[2].bucket(); d.Turns != 1 || d.Measured != 0 {
		t.Fatalf("the refilled turn must stay unmeasured: %+v", d)
	}
}

func TestUsageSplitCountsEveryAttemptOnceByRole(t *testing.T) {
	zone := time.FixedZone("KST", 9*3600)
	at := func(minute int) time.Time { return time.Date(2026, 12, 3, 9, minute, 0, 0, zone).UTC() }
	used := func(input int64, output *int64) *provider.Usage {
		return &provider.Usage{Known: true, Normalized: &provider.TokenUsage{TotalInputTokens: &input, OutputTokens: output}}
	}
	five, three, two := int64(5), int64(3), int64(2)
	lead := Request{Provider: provider.OpenAI, Auth: provider.OAuth, Loop: LoopRequest{Version: 1}, Workspace: "/w"}
	helper := lead
	helper.Loop = LoopRequest{}
	learning := helper
	learning.MemoryExtraction = &MemoryExtraction{SessionID: "s1"}
	check := helper
	check.Goal = &GoalReference{ID: "goal", Purpose: goalCheckPurpose, CheckOf: "r1"}
	runs := []struct {
		run    Run
		events []Event
	}{
		{Run{ID: "r1", SessionID: "s1", SessionIndex: 1, State: Completed, Request: lead}, []Event{
			{Kind: "model_request", Time: at(0)}, {Kind: "usage", Time: at(1), Usage: used(100, &five)},
			{Kind: "compaction_started", Time: at(2)}, {Kind: "usage", Purpose: "compaction", Time: at(3), Usage: used(10, nil)}}},
		{Run{ID: "h1", SessionID: "h1", ParentRunID: "r1", RootRunID: "r1", Depth: 1, State: Completed, Request: helper}, []Event{
			{Kind: "model_request", Time: at(4)}, {Kind: "usage", Time: at(5), Usage: used(40, &three)}}},
		{Run{ID: "h2", SessionID: "h2", ParentRunID: "r1", RootRunID: "r1", Depth: 1, State: Completed, Request: helper}, []Event{
			{Kind: "model_request", Time: at(6)}, {Kind: "model_metrics", Time: at(7), ModelMetrics: &ModelMetrics{}},
			{Kind: "usage", Purpose: "failed_attempt", Time: at(8), Usage: used(30, nil)}}},
		{Run{ID: "x1", SessionID: "x1", SessionIndex: 1, State: Completed, Request: learning}, []Event{
			{Kind: "model_request", Time: at(9)}, {Kind: "usage", Time: at(10), Usage: used(20, &two)}}},
		{Run{ID: "g1", SessionID: "g1", SessionIndex: 1, State: Completed, Request: check}, []Event{
			{Kind: "model_request", Time: at(11)}, {Kind: "usage", Time: at(12), Usage: used(5, nil)}}},
	}
	all := map[RunID]Run{}
	for _, r := range runs {
		all[r.run.ID] = r.run
	}
	tally := newUsageTally(time.Date(2026, 12, 3, 12, 0, 0, 0, zone), 1)
	for _, r := range runs {
		u := usageRun{run: r.run}
		for _, event := range r.events {
			u.observe(event)
		}
		if err := tally.add(u, usageConversation(r.run, all)); err != nil {
			t.Fatal(err)
		}
	}
	input := func(c protocol.UsageCounter) [2]int64 {
		if c.Value == nil {
			return [2]int64{-1, int64(c.Reported)}
		}
		return [2]int64{*c.Value, int64(c.Reported)}
	}
	for _, tc := range []struct {
		name                      string
		split                     protocol.UsageSplit
		lead, helpers, other, sum [2]int64
		helperRuns, helperOutputs int
	}{
		{"total", *tally.total.bucket().Split, [2]int64{100, 1}, [2]int64{70, 2}, [2]int64{35, 3}, [2]int64{205, 6}, 2, 1},
		{"s1", *tally.conversations["s1"].bucket().Split, [2]int64{100, 1}, [2]int64{70, 2}, [2]int64{30, 2}, [2]int64{200, 5}, 2, 1},
		{"g1", *tally.conversations["g1"].bucket().Split, [2]int64{-1, 0}, [2]int64{-1, 0}, [2]int64{5, 1}, [2]int64{5, 1}, 0, 0},
	} {
		s := tc.split
		if input(s.Lead.TotalInput) != tc.lead || input(s.Helpers.TotalInput) != tc.helpers || input(s.Other.TotalInput) != tc.other ||
			input(s.Total.TotalInput) != tc.sum || s.HelperRuns != tc.helperRuns || s.Helpers.Output.Reported != tc.helperOutputs || s.Billing != "" {
			t.Fatalf("%s: %+v", tc.name, s)
		}
	}
	for _, s := range append([]*usageSum{tally.total}, tally.days...) {
		both := map[string]UsageCounter{}
		usageSpansAddCounters(both, s.tokens)
		usageSpansAddCounters(both, s.background)
		parts := map[string]UsageCounter{}
		for _, role := range s.split.roles {
			usageSpansAddCounters(parts, role)
		}
		for _, name := range []string{"total_input", "ordinary_input", "cache_read", "cache_write", "output"} {
			if !usageSpansSameCounter(both[name], s.split.total[name]) || !usageSpansSameCounter(parts[name], s.split.total[name]) {
				t.Fatalf("%s: tokens+background %+v, roles %+v, total %+v", name, both[name], parts[name], s.split.total[name])
			}
		}
	}
}

func usageSpansAddCounters(into, from map[string]UsageCounter) {
	for name, c := range from {
		sum := into[name]
		sum.Reported, sum.Unreported = sum.Reported+c.Reported, sum.Unreported+c.Unreported
		if c.Value != nil {
			v := *c.Value
			if sum.Value != nil {
				v += *sum.Value
			}
			sum.Value = &v
		}
		into[name] = sum
	}
}

func usageSpansSameCounter(a, b UsageCounter) bool {
	return a.Reported == b.Reported && a.Unreported == b.Unreported && (a.Value == nil) == (b.Value == nil) &&
		(a.Value == nil || *a.Value == *b.Value)
}
