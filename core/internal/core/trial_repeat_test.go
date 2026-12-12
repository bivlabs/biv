package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/turnvcs"
	"github.com/bivlabs/biv/core/internal/vcs"
)

type trialRig struct {
	t              *testing.T
	e              *core.Engine
	r              core.Request
	git            func(...string) string
	reached, goOn  chan struct{}
	mu             sync.Mutex
	now            time.Time
	script         map[string][]provider.ToolCall
	session        core.SessionID
	failCombine    bool
	stopPutAwayMid bool
}

type trialStopRefs struct {
	vcs.TrialRefs
	rig *trialRig
}

func (s trialStopRefs) PutAway(ctx context.Context, root, turn string, trials []vcs.Kept) ([]vcs.Removed, []string, error) {
	s.rig.mu.Lock()
	stop := s.rig.stopPutAwayMid
	s.rig.stopPutAwayMid = false
	s.rig.mu.Unlock()
	if !stop || len(trials) < 2 {
		return s.TrialRefs.PutAway(ctx, root, turn, trials)
	}
	moved, stayed, err := s.TrialRefs.PutAway(ctx, root, turn, trials[:1])
	return moved, stayed, errors.Join(err, errors.New("git stopped partway"))
}

func newTrialRig(t *testing.T) *trialRig {
	copyTestHome(t)
	g := &trialRig{t: t, now: time.Date(2030, 1, 1, 9, 0, 0, 0, time.UTC), script: map[string][]provider.ToolCall{},
		reached: make(chan struct{}, 1), goOn: make(chan struct{}, 1)}
	for _, w := range trialWays {
		g.script[w] = trialHelper(w)
	}
	cfg := core.Config{ModelConcurrency: core.ModelConcurrency{Total: 6, PerWorkspace: 6, PerAuthRoute: 6},
		Clock: func() time.Time { g.mu.Lock(); defer g.mu.Unlock(); return g.now }}
	turnvcs.Bind(&cfg, vcs.New())
	combine := cfg.TurnCombine
	cfg.TurnCombine = func(ctx context.Context, run core.Run, p core.SavePoint, branches []string) (vcs.Combined, error) {
		g.mu.Lock()
		fail := g.failCombine
		g.failCombine = false
		g.mu.Unlock()
		if fail {
			return vcs.Combined{}, errors.New("the person moved to another branch")
		}
		return combine(ctx, run, p, branches)
	}
	cfg.TrialRefs = trialStopRefs{TrialRefs: cfg.TrialRefs, rig: g}
	g.e = changeEngine(t, cfg, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		prompt, last := trialPrompt(in), in.Messages[len(in.Messages)-1]
		switch {
		case last.ToolCallID == "first-"+prompt:
			select {
			case g.reached <- struct{}{}:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			select {
			case <-g.goOn:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		case last.Role == provider.User:
			g.mu.Lock()
			calls := g.script[prompt]
			g.mu.Unlock()
			if len(calls) != 0 {
				return provider.Turn{ToolCalls: calls}, nil
			}
		}
		return provider.Turn{Text: "done"}, nil
	}})
	g.r = request(t)
	g.r.AllowWrite, g.r.Loop.Version, g.r.Auth = true, 1, provider.OAuth
	g.r.MaxTasks, g.r.MaxTurns, g.r.TaskTurns, g.r.Timeout = 4, 20, 16, 120
	g.git = copyGit(t, g.r.Workspace)
	g.git("init", "-q", "-b", "main")
	g.git("-c", "user.name=Person", "-c", "user.email=person@example.invalid", "commit", "-q", "--allow-empty", "-m", "start")
	if err := g.e.Quota.Record(quota.Status{Provider: string(g.r.Provider), Auth: string(g.r.Auth), Source: "response", ObservedAt: g.now,
		Windows: []quota.Window{{Name: "weekly", UsedPercent: 10}}}); err != nil {
		t.Fatal(err)
	}
	return g
}

func trialGoalBrief(t *testing.T, id, goal, recommended, by string, trial bool) provider.ToolCall {
	ways := &looprules.Alternatives{Recommended: recommended, Why: "Seeing them decides", By: by, Trial: trial}
	for _, w := range trialWays {
		ways.Options = append(ways.Options, looprules.Alternative{ID: w, Approach: "A " + w + " layout", TradeOff: "Looks " + w})
	}
	b := looprules.Brief{Kind: looprules.Change, Goal: "Build the " + goal + " page", GoalID: goal, ForWhom: "owner",
		DoneWhen: []string{"list works"}, FinishIDs: []string{"list"}, FilesEstimate: 1, Scale: looprules.Feature, Alternatives: ways}
	return toolCall(t, id, "set_brief", b)
}

func (g *trialRig) submit(prompt string) core.Run {
	g.t.Helper()
	next := g.r
	next.RequestID, next.Prompt, next.SessionID = prompt, prompt, g.session
	run, err := g.e.Submit(g.t.Context(), next)
	if err != nil {
		g.t.Fatal(err)
	}
	if g.session == "" {
		g.session = run.SessionID
	}
	return run
}

func (g *trialRig) trialsMade(prompt, goal string, ways ...string) map[string]vcs.Kept {
	t := g.t
	t.Helper()
	g.mu.Lock()
	g.script[prompt] = []provider.ToolCall{trialGoalBrief(t, "brief", goal, ways[0], looprules.ByBiv, true), saveWrite("first-"+prompt, "first-"+prompt)}
	g.mu.Unlock()
	lead := g.submit(prompt)
	confirmReply(t, g.e, lead.ID, confirmCardFor(t, g.e, lead.ID, "first-"+prompt), "")
	reached, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	select {
	case <-g.reached:
	case <-reached.Done():
		t.Fatalf("%s: the lead did not reach its trials", prompt)
	}
	for _, way := range ways {
		q := core.TaskRequest{RequestID: prompt + "-" + way, Prompt: way, Mode: "work", AllowWrite: true, OwnCopy: true, TrialOf: way, MaxTurns: 2, Timeout: 60}
		helper, err := g.e.Delegate(t.Context(), lead.ID, q)
		if err != nil {
			t.Fatalf("trial %s: %v", way, err)
		}
		if final := completed(t, g.e, helper.ID); final.State != core.Completed {
			t.Fatalf("trial %s: %s %s", way, final.State, final.Error)
		}
	}
	g.goOn <- struct{}{}
	if run := completed(t, g.e, lead.ID); run.State != core.Completed {
		t.Fatalf("lead %s: %s", run.State, run.Error)
	}
	kept := map[string]vcs.Kept{}
	for _, k := range runEvent(t, g.e, lead.ID, func(ev core.Event) bool { return ev.TurnRange != nil }).TurnRange.Copies {
		if k.Tip == "" || k.Goal != goal {
			t.Fatalf("trial copy %+v", k)
		}
		kept[k.Trial] = k
	}
	return kept
}

func (g *trialRig) turn(prompt string, calls ...provider.ToolCall) core.Run {
	g.t.Helper()
	g.mu.Lock()
	g.script[prompt] = calls
	g.mu.Unlock()
	run := completed(g.t, g.e, g.submit(prompt).ID)
	if run.State != core.Completed {
		g.t.Fatalf("%s: %s %s", prompt, run.State, run.Error)
	}
	return run
}

func (g *trialRig) pick(prompt, goal, way string, first ...provider.ToolCall) core.Run {
	g.t.Helper()
	calls := append([]provider.ToolCall{trialGoalBrief(g.t, "brief", goal, way, looprules.ByPerson, true)}, first...)
	return g.turn(prompt, append(calls, trialCall("pick", "pick_trial", map[string]string{"way": way}))...)
}

func (g *trialRig) picked(run core.Run) core.TrialsSettled {
	g.t.Helper()
	var out struct {
		Trials core.TrialsSettled `json:"trials"`
	}
	if err := json.Unmarshal([]byte(changeResult(g.t, g.e, run, "pick", false)), &out); err != nil {
		g.t.Fatal(err)
	}
	return out.Trials
}

func trialAway(run core.Run, k vcs.Kept) vcs.Removed {
	return vcs.Removed{Branch: k.Branch, Ref: "refs/biv/removed/" + string(run.ID) + "/" + strings.TrimPrefix(k.Branch, "biv/"), Tip: k.Tip}
}

func (g *trialRig) settled(run core.Run) core.TrialsSettled {
	g.t.Helper()
	return *runEvent(g.t, g.e, run.ID, func(ev core.Event) bool { return ev.Kind == "trials_settled" }).Trials
}

func TestTrialPickRepeatsAfterItsCombineFails(t *testing.T) {
	g := newTrialRig(t)
	tips := g.trialsMade("trials", "shop", "static", "cards")
	first := g.pick("pick-cards", "shop", "cards")
	hidden := trialAway(first, tips["static"]).Ref
	if moved := g.picked(first).Moved; !slices.Equal(moved, []vcs.Removed{trialAway(first, tips["static"])}) {
		t.Fatalf("first pick moved %+v", moved)
	}

	g.mu.Lock()
	g.failCombine = true
	g.mu.Unlock()
	failed := g.pick("pick-static", "shop", "static", undoCall(first.ID))
	changeResult(t, g.e, failed, "pick", true)
	back := g.settled(failed)
	if back.Restored != hidden || back.Branch != tips["static"].Branch || back.Combined || len(back.Moved) != 0 ||
		g.git("rev-parse", back.Branch) != tips["static"].Tip || g.git("for-each-ref", hidden) != "" {
		t.Fatalf("the failed pick recorded %+v", back)
	}

	again := g.pick("pick-static-again", "shop", "static")
	got := g.picked(again)
	cardsAway := trialAway(again, tips["cards"])
	if !got.Combined || got.Branch != tips["static"].Branch || got.Restored != "" || !slices.Equal(got.Moved, []vcs.Removed{cardsAway}) {
		t.Fatalf("the repeated pick %+v", got)
	}
	if b, err := os.ReadFile(filepath.Join(g.r.Workspace, "index.html")); err != nil || string(b) != "static" {
		t.Fatalf("the picked trial did not land: %q %v", b, err)
	}
}

func TestTrialPickRepeatsAfterPutAwayStopsPartway(t *testing.T) {
	g := newTrialRig(t)
	tips := g.trialsMade("trials", "shop", "static", "cards", "app")
	g.mu.Lock()
	g.stopPutAwayMid = true
	g.mu.Unlock()
	failed := g.pick("pick-cards", "shop", "cards")
	changeResult(t, g.e, failed, "pick", true)
	movedFirst, rest := tips["static"], tips["app"]
	s := g.settled(failed)
	if len(s.Moved) == 1 && s.Moved[0].Branch == rest.Branch {
		movedFirst, rest = rest, movedFirst
	}
	firstAway := trialAway(failed, movedFirst)
	if !s.Combined || !slices.Equal(s.Moved, []vcs.Removed{firstAway}) ||
		g.git("rev-parse", firstAway.Ref) != firstAway.Tip || g.git("rev-parse", rest.Branch) != rest.Tip {
		t.Fatalf("the stopped pick recorded %+v", s)
	}

	again := g.pick("pick-cards-again", "shop", "cards")
	restAway := trialAway(again, rest)
	if got := g.picked(again); !got.Combined || !slices.Equal(got.Moved, []vcs.Removed{restAway}) || len(got.Stayed) != 0 {
		t.Fatalf("the repeated pick %+v", got)
	}

	g.mu.Lock()
	g.now = g.now.Add(8 * 24 * time.Hour)
	g.mu.Unlock()
	week := g.turn("week", trialGoalBrief(t, "brief", "shop", "cards", looprules.ByPerson, false))
	pruned := runEvent(t, g.e, week.ID, func(ev core.Event) bool { return ev.Kind == "trials_pruned" }).Trials
	if !slices.Equal(pruned.Pruned, []string{firstAway.Ref, restAway.Ref}) || g.git("for-each-ref", "refs/biv/removed/") != "" {
		t.Fatalf("pruned %+v", pruned)
	}
}

func TestTrialsBelongToTheirBrief(t *testing.T) {
	g := newTrialRig(t)
	shop := g.trialsMade("shop", "shop", "static", "cards")
	menu := g.trialsMade("menu", "menu", "cards", "app")
	refs := func() string { return g.git("for-each-ref", "--format=%(refname) %(objectname)") }

	before := refs()
	stray := g.pick("menu-static", "menu", "static")
	changeResult(t, g.e, stray, "pick", true)
	if _, err := os.Lstat(filepath.Join(g.r.Workspace, "index.html")); refs() != before || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a later brief picked an earlier brief's trial: %v", err)
	}

	picked := g.pick("menu-cards", "menu", "cards")
	appAway := trialAway(picked, menu["app"])
	if got := g.picked(picked); !got.Combined || got.Branch != menu["cards"].Branch || !slices.Equal(got.Moved, []vcs.Removed{appAway}) {
		t.Fatalf("picked %+v", got)
	}
	for _, k := range shop {
		if g.git("rev-parse", "refs/heads/"+k.Branch) != k.Tip {
			t.Fatalf("an earlier brief's trial %s was put away", k.Branch)
		}
	}
}
