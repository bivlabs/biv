package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

var studyClock = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func studyLead(t *testing.T, used float64, q core.Request, calls ...provider.ToolCall) []core.Event {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var turns atomic.Int32
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if strings.Contains(in.Messages[0].Content, "study-member") {
			return provider.Turn{Text: "done"}, nil
		}
		if n := int(turns.Add(1)) - 1; n < len(calls) {
			return provider.Turn{ToolCalls: calls[n : n+1]}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}}
	cfg := core.Config{Directory: t.TempDir(), Credentials: credentials{}, Clock: func() time.Time { return studyClock },
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	e, err := newTestEngine(t, t.Context(), fixtureConfig(t, cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	if used >= 0 {
		if err := e.Quota.Record(quota.Status{Provider: string(q.Provider), Auth: string(q.Auth), Source: "query", ObservedAt: studyClock,
			Windows: []quota.Window{{Name: "weekly", UsedPercent: used}}}); err != nil {
			t.Fatal(err)
		}
	}
	run := offerRun(t, e, q)
	return runEvents(t, e, run.ID)
}

func studyRequest(t *testing.T, loop bool) core.Request {
	q := existingBriefRequest(t)
	q.Prompt, q.Auth, q.Research, q.MaxTurns = "lead", provider.OAuth, true, 10
	if loop {
		q.Loop = core.LoopRequest{Version: 1, Reads: 8}
	} else {
		q.MaxTasks, q.TaskTurns = 2, 9
	}
	return q
}

func studyBrief(t *testing.T, scale looprules.Scale) provider.ToolCall {
	b := looprules.Brief{Kind: looprules.Change, Goal: "Build the shop", ForWhom: "owner", DoneWhen: []string{"the shop opens"},
		FilesEstimate: 1, Scale: scale, PlanPage: "Study, then build the shop."}
	if scale == looprules.Feature || scale == looprules.NewProduct {
		b.Alternatives = alternativesWays("static", looprules.ByBiv)
	}
	return toolCall(t, "brief", "set_brief", b)
}

func studyTeam(t *testing.T, id string, roles ...string) provider.ToolCall {
	var tasks []map[string]any
	for _, role := range roles {
		tasks = append(tasks, map[string]any{"request_id": id + "-" + role, "prompt": "study-member " + role, "role": role,
			"context": "a shop for handmade cups", "instructions": "look it up and return the pages you read", "max_turns": 1})
	}
	return toolCall(t, id, "task_team", map[string]any{"request_id": id, "tasks": tasks})
}

type studyLog struct {
	run      core.Run
	studies  int
	teams    map[string]core.TeamReceipt
	refused  map[string]bool
	lent     int
	attempts int
}

func studyRead(t *testing.T, events []core.Event) studyLog {
	t.Helper()
	log := studyLog{teams: map[string]core.TeamReceipt{}, refused: map[string]bool{}}
	for _, ev := range events {
		switch {
		case ev.Kind == "state" && ev.Run != nil:
			log.run = *ev.Run
		case ev.Kind == "team_created" && ev.Team != nil:
			log.teams[ev.Team.Request.RequestID] = *ev.Team
		case ev.Kind == "research_lent":
			log.lent += ev.ReadsLent
		case ev.Kind == "research_attempt":
			log.attempts++
		case ev.Message != nil && ev.Message.Role == provider.ToolRole:
			if ev.Message.ToolCallID == "brief" {
				var result struct {
					Saved    bool `json:"saved"`
					Research struct {
						StudyHelpers int `json:"study_helpers"`
					} `json:"research"`
				}
				if err := json.Unmarshal([]byte(ev.Message.Content), &result); err != nil || !result.Saved {
					t.Fatalf("brief not saved: %s (%v)", ev.Message.Content, err)
				}
				log.studies = result.Research.StudyHelpers
			}
			if ev.Message.IsError {
				log.refused[ev.Message.ToolCallID] = true
			}
		}
	}
	return log
}

func TestHelpersAtOnceFollowTheStatedScale(t *testing.T) {
	log := studyRead(t, studyLead(t, 30, studyRequest(t, true),
		studyTeam(t, "first", "a", "b", "c"), studyTeam(t, "over", "d", "e"),
		studyBrief(t, looprules.NewProduct), studyTeam(t, "wider", "d", "e"), studyTeam(t, "past", "f", "g")))
	if log.run.Request.MaxTasks != 4 || log.run.ScaledHelpers == nil || *log.run.ScaledHelpers != (turnpolicy.ScaledHelpers{SmallChange: 2, NewProduct: 6}) {
		t.Fatalf("admitted %d helpers, scaled %+v", log.run.Request.MaxTasks, log.run.ScaledHelpers)
	}
	for id, want := range map[string]bool{"first": true, "over": false, "wider": true, "past": false} {
		if _, ok := log.teams[id]; ok != want || log.refused[id] == want {
			t.Fatalf("team %s admitted %t refused %t, want admitted %t", id, ok, log.refused[id], want)
		}
	}

	small := studyRead(t, studyLead(t, 30, studyRequest(t, true),
		studyBrief(t, looprules.SmallChange), studyTeam(t, "three", "a", "b", "c"), studyTeam(t, "two", "a", "b")))
	if _, ok := small.teams["three"]; ok || !small.refused["three"] || len(small.teams["two"].Members) != 2 {
		t.Fatalf("small change: teams %v refused %v", small.teams, small.refused)
	}
}

func TestNewProductStudyTeamGetsLentShares(t *testing.T) {
	log := studyRead(t, studyLead(t, 30, studyRequest(t, true),
		studyBrief(t, looprules.NewProduct), studyTeam(t, "study", turnpolicy.StudyRoles...)))
	team, ok := log.teams["study"]
	if log.studies != len(turnpolicy.StudyRoles) || !ok || len(team.Members) != 3 {
		t.Fatalf("study helpers %d, team %+v", log.studies, team)
	}
	for _, m := range team.Members {
		if m.Request.ReadShare != 6 || !m.Request.Research {
			t.Fatalf("member %s: share %d research %t", m.ID, m.Request.ReadShare, m.Request.Research)
		}
	}
	if log.lent != 18 || log.lent+log.attempts > 24 {
		t.Fatalf("lent %d, lead lookups %d", log.lent, log.attempts)
	}
}

func TestLeadStudiesAloneWithoutRoomForTheTeam(t *testing.T) {
	for _, tc := range []struct {
		name  string
		used  float64
		reads int
	}{{"under a fifth of the plan left", 85, 8}, {"no report", -1, 8}, {"two reads", 30, 2}, {"no reads", 30, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			q := studyRequest(t, true)
			q.Loop.Reads = tc.reads
			log := studyRead(t, studyLead(t, tc.used, q, studyBrief(t, looprules.NewProduct)))
			if log.studies != 0 || log.lent != 0 {
				t.Fatalf("study helpers %d, lent %d", log.studies, log.lent)
			}
		})
	}
}

func TestSmallChangeAndRequestsWithoutTheLoopLendNothing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		loop  bool
		calls func(t *testing.T) []provider.ToolCall
	}{
		{"small change", true, func(t *testing.T) []provider.ToolCall {
			return []provider.ToolCall{studyBrief(t, looprules.SmallChange), studyTeam(t, "team", "a", "b")}
		}},
		{"without the loop", false, func(t *testing.T) []provider.ToolCall {
			return []provider.ToolCall{studyTeam(t, "team", "a", "b")}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := studyRequest(t, tc.loop)
			log := studyRead(t, studyLead(t, 30, q, tc.calls(t)...))
			team := log.teams["team"]
			if log.studies != 0 || log.lent != 0 || len(team.Members) != 2 {
				t.Fatalf("study helpers %d, lent %d, team %+v", log.studies, log.lent, team)
			}
			for _, m := range team.Members {
				if m.Request.ReadShare != 0 || m.Request.Research != log.run.Request.Research ||
					fmt.Sprint(m.Request.Browser) != fmt.Sprint(log.run.Request.Browser) {
					t.Fatalf("member %s: share %d research %t browser %v", m.ID, m.Request.ReadShare, m.Request.Research, m.Request.Browser)
				}
			}
			if !tc.loop && log.run.ScaledHelpers != nil {
				t.Fatalf("scaled helpers without the loop: %+v", log.run.ScaledHelpers)
			}
		})
	}
}
