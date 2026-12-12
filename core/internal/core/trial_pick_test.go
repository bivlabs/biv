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
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/turnvcs"
	"github.com/bivlabs/biv/core/internal/vcs"
)

var trialWays = []string{"static", "cards", "app"}

func trialBrief(t *testing.T, id, recommended, by string, trial bool) provider.ToolCall {
	ways := &looprules.Alternatives{Recommended: recommended, Why: "Seeing them decides", By: by, Trial: trial}
	for _, w := range trialWays {
		ways.Options = append(ways.Options, looprules.Alternative{ID: w, Approach: "A " + w + " layout", TradeOff: "Looks " + w})
	}
	return alternativesBriefCall(t, id, ways)
}

func trialCall(id, name string, args any) provider.ToolCall {
	raw, _ := json.Marshal(args)
	return provider.ToolCall{ID: id, Name: name, Arguments: raw}
}

func trialPrompt(in provider.Input) string {
	for _, m := range slices.Backward(in.Messages) {
		if m.Role == provider.User {
			return m.Content
		}
	}
	return ""
}

func trialHelper(way string) []provider.ToolCall {
	if way == "app" {
		return []provider.ToolCall{trialCall("write", "write_file", map[string]string{"path": "app.js", "content": "app"})}
	}
	return []provider.ToolCall{trialCall("write", "write_file", map[string]string{"path": "index.html", "content": way})}
}

func TestTrialsArePickedAndTheOthersPutAway(t *testing.T) {
	copyTestHome(t)
	var mu sync.Mutex
	now := time.Date(2030, 1, 1, 9, 0, 0, 0, time.UTC)
	cfg := core.Config{ModelConcurrency: core.ModelConcurrency{Total: 6, PerWorkspace: 6, PerAuthRoute: 6},
		Clock: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }}
	turnvcs.Bind(&cfg, vcs.New())
	opened := make(chan string, 4)
	cfg.OpenBrowserURL = func(_ context.Context, url string) error { opened <- url; return nil }
	ready, leadGo := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var shown string
	script := map[string][]provider.ToolCall{
		"trials": {trialBrief(t, "brief", "static", looprules.ByBiv, true), saveWrite("first", "first")},
	}
	for _, w := range trialWays {
		script[w] = trialHelper(w)
	}
	e := changeEngine(t, cfg, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		prompt, last := trialPrompt(in), in.Messages[len(in.Messages)-1]
		switch {
		case prompt == "trials" && last.ToolCallID == "first":
			once.Do(func() { close(ready) })
			select {
			case <-leadGo:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			mu.Lock()
			page := shown
			mu.Unlock()
			return provider.Turn{ToolCalls: []provider.ToolCall{trialCall("show", "show_in_browser", map[string]string{"url": page})}}, nil
		case last.Role == provider.User:
			mu.Lock()
			calls := script[prompt]
			mu.Unlock()
			if len(calls) != 0 {
				return provider.Turn{ToolCalls: calls}, nil
			}
		}
		return provider.Turn{Text: "done"}, nil
	}})
	r := request(t)
	r.AllowWrite, r.Loop.Version, r.Auth, r.Prompt = true, 1, provider.OAuth, "trials"
	r.MaxTasks, r.MaxTurns, r.TaskTurns, r.Timeout = 4, 20, 16, 120
	r.Browser = &browser.Policy{Caller: "fixture", Modes: []string{"local"}, MaxReads: 4, Priority: "interactive"}
	git := copyGit(t, r.Workspace)
	git("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(r.Workspace, "notes"), []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "notes")
	git("-c", "user.name=Person", "-c", "user.email=person@example.invalid", "commit", "-qm", "start")
	git("branch", "biv/static")
	mine := git("rev-parse", "biv/static")
	if err := e.Quota.Record(quota.Status{Provider: string(r.Provider), Auth: string(r.Auth), Source: "response", ObservedAt: now,
		Windows: []quota.Window{{Name: "weekly", UsedPercent: 10}}}); err != nil {
		t.Fatal(err)
	}

	lead, err := e.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	confirmReply(t, e, lead.ID, confirmCardFor(t, e, lead.ID, "first"), "")
	select {
	case <-ready:
	case <-time.After(30 * time.Second):
		t.Fatal("the lead did not reach its trials")
	}
	trial := func(way string) core.TaskRequest {
		return core.TaskRequest{RequestID: way, Prompt: way, Mode: "work", AllowWrite: true, OwnCopy: true, TrialOf: way, MaxTurns: 2, Timeout: 60}
	}
	for name, bad := range map[string]func(*core.TaskRequest){
		"unknown way": func(q *core.TaskRequest) { q.TrialOf = "nope" },
		"too long":    func(q *core.TaskRequest) { q.MaxTurns = 31 },
		"too slow":    func(q *core.TaskRequest) { q.Timeout = 601 },
		"no copy":     func(q *core.TaskRequest) { q.OwnCopy = false },
	} {
		q := trial("static")
		q.RequestID = "bad"
		bad(&q)
		if _, err := e.Delegate(t.Context(), lead.ID, q); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%s was admitted: %v", name, err)
		}
	}
	pages := map[string][]string{}
	for _, way := range trialWays {
		helper, err := e.Delegate(t.Context(), lead.ID, trial(way))
		if err != nil {
			t.Fatalf("trial %s: %v", way, err)
		}
		if final := completed(t, e, helper.ID); final.State != core.Completed {
			t.Fatalf("trial %s: %s %s", way, final.State, final.Error)
		}
		status, err := e.TaskStatus(t.Context(), lead.ID, helper.ID, false)
		if err != nil || status.WorkingCopy == nil {
			t.Fatalf("trial %s status: %+v %v", way, status.WorkingCopy, err)
		}
		pages[way] = status.WorkingCopy.Pages
	}
	again := trial("cards")
	again.RequestID = "cards-again"
	if _, err := e.Delegate(t.Context(), lead.ID, again); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("a second trial of one way was admitted: %v", err)
	}
	if len(pages["static"]) != 1 || len(pages["cards"]) != 1 || len(pages["app"]) != 0 || filepath.Base(pages["static"][0]) != "index.html" {
		t.Fatalf("trial pages %v", pages)
	}
	if b, err := os.ReadFile(pages["static"][0]); err != nil || string(b) != "static" {
		t.Fatalf("the static trial's page: %q %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(r.Workspace, "index.html")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a trial reached the person's folder: %v", err)
	}
	wantURL, err := filepath.EvalSymlinks(pages["static"][0])
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	shown = pages["static"][0]
	mu.Unlock()
	close(leadGo)
	if run := completed(t, e, lead.ID); run.State != core.Completed {
		t.Fatalf("lead %s: %s", run.State, run.Error)
	}
	changeResult(t, e, lead, "show", false)
	if ev := runEvent(t, e, lead.ID, func(ev core.Event) bool { return ev.Kind == "trial_opened" }); ev.Text != "static" {
		t.Fatalf("the opened trial was recorded as %q", ev.Text)
	}
	select {
	case url := <-opened:
		if url != "file://"+wantURL {
			t.Fatalf("opened %s", url)
		}
	default:
		t.Fatal("the trial's page was not opened")
	}
	span := runEvent(t, e, lead.ID, func(ev core.Event) bool { return ev.TurnRange != nil }).TurnRange
	tips := map[string]vcs.Kept{}
	for _, k := range span.Copies {
		if k.Tip == "" || git("rev-parse", k.Branch) != k.Tip {
			t.Fatalf("trial copy %+v", k)
		}
		tips[k.Trial] = k
	}
	if tips["static"].Branch != "biv/static-2" || tips["cards"].Branch != "biv/cards" || tips["app"].Branch != "biv/app" {
		t.Fatalf("trial branches %+v", tips)
	}

	turn := func(prompt string, calls ...provider.ToolCall) core.Run {
		t.Helper()
		mu.Lock()
		script[prompt] = calls
		mu.Unlock()
		next := r
		next.RequestID, next.Prompt, next.SessionID = prompt, prompt, lead.SessionID
		run := offerRun(t, e, next)
		if run.State != core.Completed {
			t.Fatalf("%s: %s %s", prompt, run.State, run.Error)
		}
		return run
	}
	refs := func() string { return git("for-each-ref", "--format=%(refname) %(objectname)") }

	before := refs()
	turn("nothing", trialBrief(t, "brief", "static", looprules.ByBiv, false))
	if refs() != before {
		t.Fatal("a turn with no pick changed a branch")
	}

	theirs := git("commit-tree", "-p", tips["app"].Tip, "-m", "mine", tips["app"].Tip+"^{tree}")
	git("update-ref", "refs/heads/biv/app", theirs)
	if err := os.WriteFile(filepath.Join(r.Workspace, "notes"), []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	head := git("rev-parse", "HEAD")
	early := turn("pick-cards", trialCall("early", "pick_trial", map[string]string{"way": "cards"}))
	changeResult(t, e, early, "early", true)
	picked := turn("pick-cards-2", trialBrief(t, "brief", "cards", looprules.ByPerson, true), trialCall("pick", "pick_trial", map[string]string{"way": "cards"}))
	var out struct {
		vcs.Combined
		Trials core.TrialsSettled `json:"trials"`
	}
	if err := json.Unmarshal([]byte(changeResult(t, e, picked, "pick", false)), &out); err != nil {
		t.Fatal(err)
	}
	hidden := "refs/biv/removed/" + string(picked.ID) + "/static-2"
	if !out.Trials.Combined || !slices.Equal(out.Combined.Combined, []string{"biv/cards"}) || !slices.Equal(out.Trials.Stayed, []string{"biv/app"}) ||
		!slices.Equal(out.Trials.Moved, []vcs.Removed{{Branch: "biv/static-2", Ref: hidden, Tip: tips["static"].Tip}}) {
		t.Fatalf("picked %+v", out)
	}
	if b, err := os.ReadFile(filepath.Join(r.Workspace, "index.html")); err != nil || string(b) != "cards" || git("log", "-1", "--format=%s") != "Combine biv/cards" ||
		git("show", "HEAD:index.html") != "cards" || git("merge-base", "--is-ancestor", head, "HEAD") != "" {
		t.Fatalf("the picked trial did not land as one commit: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(r.Workspace, "notes")); err != nil || string(b) != "edited" ||
		git("rev-parse", "biv/static") != mine || git("rev-parse", "biv/app") != theirs || git("rev-parse", "biv/cards") != tips["cards"].Tip ||
		git("rev-parse", hidden) != tips["static"].Tip || git("for-each-ref", "refs/heads/biv/static-2") != "" {
		t.Fatal("picking removed something Biv did not make for a trial, or kept the unpicked one")
	}

	repick := turn("pick-static", trialBrief(t, "brief", "static", looprules.ByPerson, true), undoCall(picked.ID),
		trialCall("repick", "pick_trial", map[string]string{"way": "static"}))
	if err := json.Unmarshal([]byte(changeResult(t, e, repick, "repick", false)), &out); err != nil {
		t.Fatal(err)
	}
	cardsAway := "refs/biv/removed/" + string(repick.ID) + "/cards"
	if out.Trials.Branch != "biv/static-2" || out.Trials.Restored != hidden ||
		!slices.Equal(out.Trials.Moved, []vcs.Removed{{Branch: "biv/cards", Ref: cardsAway, Tip: tips["cards"].Tip}}) {
		t.Fatalf("repicked %+v", out)
	}
	if b, err := os.ReadFile(filepath.Join(r.Workspace, "index.html")); err != nil || string(b) != "static" ||
		git("for-each-ref", hidden) != "" || git("rev-parse", "biv/static") != mine {
		t.Fatalf("the static trial did not come back: %q %v", b, err)
	}

	git("update-ref", "refs/biv/removed/manual/x", tips["cards"].Tip)
	mu.Lock()
	now = now.Add(6 * 24 * time.Hour)
	mu.Unlock()
	turn("six-days", trialBrief(t, "brief", "static", looprules.ByPerson, false))
	if git("rev-parse", cardsAway) != tips["cards"].Tip {
		t.Fatal("a put-away trial was deleted before a week passed")
	}
	mu.Lock()
	now = now.Add(2 * 24 * time.Hour)
	mu.Unlock()
	week := turn("eight-days", trialBrief(t, "brief", "static", looprules.ByPerson, false))
	pruned := runEvent(t, e, week.ID, func(ev core.Event) bool { return ev.Kind == "trials_pruned" }).Trials
	if !slices.Equal(pruned.Pruned, []string{cardsAway}) || git("for-each-ref", cardsAway) != "" ||
		git("rev-parse", "refs/biv/removed/manual/x") != tips["cards"].Tip || git("rev-parse", "biv/app") != theirs {
		t.Fatalf("pruned %+v", pruned)
	}
}

func TestTrialsNeedSomeoneWatching(t *testing.T) {
	copyTestHome(t)
	cfg := core.Config{}
	turnvcs.Bind(&cfg, vcs.New())
	ready, release := make(chan struct{}), make(chan struct{})
	e := changeEngine(t, cfg, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		switch last := in.Messages[len(in.Messages)-1]; {
		case last.Role == provider.User && last.Content == "unattended":
			return provider.Turn{ToolCalls: []provider.ToolCall{trialBrief(t, "refused", "static", looprules.ByBiv, true),
				trialBrief(t, "brief", "static", looprules.ByBiv, false)}}, nil
		case last.ToolCallID == "brief":
			close(ready)
			select {
			case <-release:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		}
		return provider.Turn{Text: "done"}, nil
	}})
	r := request(t)
	r.Unattended, r.AllowWrite, r.Loop.Version, r.Prompt, r.MaxTasks, r.MaxTurns = true, true, 1, "unattended", 2, 10
	git := copyGit(t, r.Workspace)
	git("init", "-q", "-b", "main")
	git("-c", "user.name=Person", "-c", "user.email=person@example.invalid", "commit", "-q", "--allow-empty", "-m", "start")
	lead, err := e.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(30 * time.Second):
		t.Fatal("the lead did not record its brief")
	}
	q := core.TaskRequest{RequestID: "static", Prompt: "static", Mode: "work", AllowWrite: true, OwnCopy: true, TrialOf: "static", MaxTurns: 2, Timeout: 60}
	if _, err := e.Delegate(t.Context(), lead.ID, q); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("an unattended lead started a trial: %v", err)
	}
	close(release)
	run := completed(t, e, lead.ID)
	if msg := changeResult(t, e, run, "refused", true); !strings.Contains(msg, tools.ErrArguments.Error()) {
		t.Fatalf("an unattended brief asked for trials: %s", msg)
	}
}

func TestTrialsPutAwayAreDeletedAtStart(t *testing.T) {
	copyTestHome(t)
	var mu sync.Mutex
	now := time.Date(2030, 1, 1, 9, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	chats := []string{"continued", "left"}
	ready, release := map[string]chan struct{}{}, map[string]chan struct{}{}
	script := map[string][]provider.ToolCall{"static": trialHelper("static"), "cards": trialHelper("cards")}
	for _, c := range chats {
		ready[c], release[c] = make(chan struct{}), make(chan struct{})
		script["trials-"+c] = []provider.ToolCall{trialBrief(t, "brief", "static", looprules.ByBiv, true), saveWrite("first", "first")}
		script["pick-"+c] = []provider.ToolCall{trialBrief(t, "brief", "cards", looprules.ByPerson, true), trialCall("pick", "pick_trial", map[string]string{"way": "cards"})}
	}
	script["later-continued"] = []provider.ToolCall{trialBrief(t, "brief", "cards", looprules.ByPerson, false)}
	b := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		prompt, last := trialPrompt(in), in.Messages[len(in.Messages)-1]
		if c, ok := strings.CutPrefix(prompt, "trials-"); ok && last.ToolCallID == "first" {
			close(ready[c])
			select {
			case <-release[c]:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		} else if calls := script[prompt]; last.Role == provider.User && len(calls) != 0 {
			return provider.Turn{ToolCalls: calls}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}}
	open := func() *core.Engine {
		t.Helper()
		cfg := core.Config{Directory: dir, Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: b},
			ModelConcurrency: core.ModelConcurrency{Total: 6, PerWorkspace: 6, PerAuthRoute: 6},
			Clock:            func() time.Time { mu.Lock(); defer mu.Unlock(); return now }}
		turnvcs.Bind(&cfg, vcs.New())
		e, err := newTestEngine(t, t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	gits, hidden := map[string]func(...string) string{}, map[string]string{}
	for _, c := range chats {
		mu.Lock()
		observed := now
		mu.Unlock()
		if err := e.Quota.Record(quota.Status{Provider: string(provider.OpenAI), Auth: string(provider.OAuth), Source: "response", ObservedAt: observed,
			Windows: []quota.Window{{Name: "weekly", UsedPercent: 10}}}); err != nil {
			t.Fatal(err)
		}
		r := request(t)
		r.AllowWrite, r.Loop.Version, r.Auth, r.Prompt, r.RequestID = true, 1, provider.OAuth, "trials-"+c, "trials-"+c
		r.MaxTasks, r.MaxTurns, r.TaskTurns, r.Timeout = 4, 20, 16, 120
		git := copyGit(t, r.Workspace)
		git("init", "-q", "-b", "main")
		git("-c", "user.name=Person", "-c", "user.email=person@example.invalid", "commit", "-q", "--allow-empty", "-m", "start")
		gits[c] = git
		lead, err := e.Submit(t.Context(), r)
		if err != nil {
			t.Fatal(err)
		}
		confirmReply(t, e, lead.ID, confirmCardFor(t, e, lead.ID, "first"), "")
		reached, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		select {
		case <-ready[c]:
		case <-reached.Done():
			t.Fatalf("%s: the lead did not reach its trials", c)
		}
		for _, way := range []string{"static", "cards"} {
			q := core.TaskRequest{RequestID: way, Prompt: way, Mode: "work", AllowWrite: true, OwnCopy: true, TrialOf: way, MaxTurns: 2, Timeout: 60}
			helper, err := e.Delegate(t.Context(), lead.ID, q)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, e, helper.ID); final.State != core.Completed {
				t.Fatalf("trial %s: %s %s", way, final.State, final.Error)
			}
		}
		close(release[c])
		if run := completed(t, e, lead.ID); run.State != core.Completed {
			t.Fatalf("lead %s: %s", run.State, run.Error)
		}
		turn := func(prompt string) core.Run {
			next := r
			next.RequestID, next.Prompt, next.SessionID = prompt, prompt, lead.SessionID
			run := offerRun(t, e, next)
			if run.State != core.Completed {
				t.Fatalf("%s: %s %s", prompt, run.State, run.Error)
			}
			return run
		}
		picked := turn("pick-" + c)
		changeResult(t, e, picked, "pick", false)
		hidden[c] = "refs/biv/removed/" + string(picked.ID) + "/static"
		if git("for-each-ref", "--format=%(refname)", hidden[c]) != hidden[c] {
			t.Fatalf("%s: the unpicked trial was not put away", c)
		}
		if c == "continued" {
			mu.Lock()
			now = now.Add(24 * time.Hour)
			mu.Unlock()
			turn("later-continued")
		}
	}
	gits["left"]("update-ref", "refs/biv/removed/manual/x", gits["left"]("rev-parse", "biv/cards"))
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	now = now.Add(7 * 24 * time.Hour)
	mu.Unlock()
	reopened := open()
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, c := range chats {
		if gits[c]("for-each-ref", hidden[c]) != "" || gits[c]("for-each-ref", "--format=%(refname)", "refs/heads/biv/cards") != "refs/heads/biv/cards" {
			t.Fatalf("%s: after a week the start left the put-away trial, or deleted the picked one", c)
		}
	}
	if gits["left"]("for-each-ref", "--format=%(refname)", "refs/biv/removed/manual/x") != "refs/biv/removed/manual/x" {
		t.Fatal("the start deleted a ref no pick moved")
	}
}
