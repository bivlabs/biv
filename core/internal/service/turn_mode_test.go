package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

var planModeWriters = []string{"write_file", "edit_file", "append_file", "run_command", "process_start"}

type planModeCalls struct {
	mu     sync.Mutex
	tools  map[string][][]string
	system map[string][]string
}

func (c *planModeCalls) backend() *recoveryBackend {
	return &recoveryBackend{call: func(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
		var names []string
		for _, tool := range in.Tools {
			names = append(names, tool.Name)
		}
		c.mu.Lock()
		if c.tools == nil {
			c.tools, c.system = map[string][][]string{}, map[string][]string{}
		}
		c.tools[in.RunID] = append(c.tools[in.RunID], names)
		c.system[in.RunID] = append(c.system[in.RunID], in.System)
		c.mu.Unlock()
		last := in.Messages[len(in.Messages)-1]
		if last.Role == provider.User && strings.Contains(last.Content, "plan the page") {
			brief := `{"kind":"plan_only","scale":"small_change","goal":"a plan for the page","goal_id":"page-plan","for_whom":"owner","done_when":["planned"],"finish_ids":["planned"],"files_estimate":1,"plan_page":"Add the page."}`
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "brief", Name: "set_brief", Arguments: json.RawMessage(brief)}}}, nil
		}
		return provider.Turn{Text: "answered"}, nil
	}}
}

func (c *planModeCalls) of(id p.TurnID) ([][]string, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.tools[string(id)]), slices.Clone(c.system[string(id)])
}

func planModeTurn(t *testing.T, f signInFixture, key, text string, options *p.TurnOptions) (core.Run, []core.Event) {
	t.Helper()
	q := f.q
	q.RequestKey, q.Text, q.Options = key, text, options
	start, err := f.s.StartTurn(f.ctx, f.who, q)
	storagecheck.OK(t, err)
	run, events := terminal(t, f, core.RunID(start.Turn.ID))
	if run.State != core.Completed || run.Request.Loop.Version != 1 {
		t.Fatalf("%s: %s, loop %+v: %s", key, run.State, run.Request.Loop, run.Error)
	}
	return run, events
}

func planModeOffersWriters(calls [][]string) bool {
	return slices.ContainsFunc(calls, func(names []string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return slices.Contains(planModeWriters, n) })
	})
}

func TestPlanModeChangesNothingUntilBuildCarriesThePlan(t *testing.T) {
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false, "write", "exec")
	var calls planModeCalls
	f.s.Engine.SetOAuthBackend(provider.OpenAI, calls.backend())
	plan, events := planModeTurn(t, f, "plan", "plan the page", &p.TurnOptions{Mode: p.TurnModePlan, ToolsOff: []string{p.ToolGroupWeb}})
	more, _ := planModeTurn(t, f, "more", "use a table", &p.TurnOptions{Mode: p.TurnModePlan})
	for _, run := range []core.Run{plan, more} {
		offers, _ := calls.of(p.TurnID(run.ID))
		if run.Request.ToolsOff == nil || !slices.Contains(run.Request.ToolsOff.Groups, p.ToolGroupChanges) ||
			len(offers) == 0 || planModeOffersWriters(offers) || !slices.Contains(offers[0], "set_brief") {
			t.Fatalf("planning turn %s left out %+v and offered %v", run.ID, run.Request.ToolsOff, offers)
		}
	}
	if !slices.Equal(plan.Request.ToolsOff.Groups, []string{p.ToolGroupWeb, p.ToolGroupChanges}) {
		t.Fatalf("plan with words left out %v", plan.Request.ToolsOff.Groups)
	}
	recorded := slices.IndexFunc(events, func(ev core.Event) bool { return ev.Brief != nil && ev.Brief.Kind == looprules.PlanOnly })
	if recorded < 0 {
		t.Fatal("the planning turn recorded no plan_only brief")
	}
	build, _ := planModeTurn(t, f, "build", "now build it", &p.TurnOptions{Mode: p.TurnModeGo})
	offers, system := calls.of(p.TurnID(build.ID))
	if build.Request.ToolsOff != nil || !planModeOffersWriters(offers) || len(system) == 0 ||
		!strings.Contains(system[0], fmt.Sprintf(`"from_turn":%q`, plan.ID)) || !strings.Contains(system[0], `"goal_id":"page-plan"`) {
		t.Fatalf("build left out %+v, offered %v, system carries the plan: %t", build.Request.ToolsOff, offers,
			len(system) > 0 && strings.Contains(system[0], string(plan.ID)))
	}
	for _, run := range []core.Run{plan, build} {
		if !run.Request.AllowWrite || !run.Request.AllowExec || run.Request.SourceRunID != "" {
			t.Fatalf("%s grants write %t exec %t, source %q", run.ID, run.Request.AllowWrite, run.Request.AllowExec, run.Request.SourceRunID)
		}
	}
	_, planSystem := calls.of(p.TurnID(plan.ID))
	if strings.Contains(planSystem[0], `"from_turn"`) {
		t.Fatal("a planning turn carried a plan")
	}
}

func TestBuildWithoutARecordedPlanIsAnOrdinaryTurn(t *testing.T) {
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false, "write", "exec")
	var calls planModeCalls
	f.s.Engine.SetOAuthBackend(provider.OpenAI, calls.backend())
	planModeTurn(t, f, "chat", "hello", nil)
	build, _ := planModeTurn(t, f, "build", "now build it", &p.TurnOptions{Mode: p.TurnModeGo})
	offers, system := calls.of(p.TurnID(build.ID))
	if build.Request.ToolsOff != nil || !planModeOffersWriters(offers) || len(system) == 0 || strings.Contains(system[0], `"from_turn"`) {
		t.Fatalf("build without a plan left out %+v, offered %v", build.Request.ToolsOff, offers)
	}
}

func TestTurnModeRefusedBeforeAnyRun(t *testing.T) {
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false)
	for i, mode := range []string{p.TurnModeGo, "draft", "Plan"} {
		q := f.q
		q.RequestKey, q.Options = fmt.Sprintf("refused-%d", i), &p.TurnOptions{Mode: mode}
		if _, err := f.s.StartTurn(f.ctx, f.who, q); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%q: %v", mode, err)
		}
	}
	if runs := f.s.Engine.List(); len(runs) != 0 {
		t.Fatalf("a refused turn started %d runs", len(runs))
	}
}
