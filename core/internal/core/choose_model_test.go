package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
)

const chooseTool = "choose_model"

type chooseScript struct {
	mu      sync.Mutex
	args    map[string]string
	offered map[string]bool
	helper  chan struct{}
}

func (s *chooseScript) complete(_ context.Context, in provider.Input) (provider.Turn, error) {
	first, last := in.Messages[0].Content, in.Messages[len(in.Messages)-1]
	s.mu.Lock()
	defer s.mu.Unlock()
	if last.Role == provider.ToolRole && last.ToolCallID == "spawn" {
		id := regexp.MustCompile(`"id":"([^"]+)","session_id"`).FindStringSubmatch(last.Content)
		if id == nil {
			return provider.Turn{}, fmt.Errorf("spawn result has no run ID")
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "wait", Name: "task_wait", Arguments: json.RawMessage(`{"id":"` + id[1] + `"}`)}}}, nil
	}
	if last.Role != provider.User {
		return provider.Turn{Text: "done"}, nil
	}
	key := last.Content
	if first == "helper work" {
		key = "helper work"
		select {
		case <-s.helper:
		default:
			close(s.helper)
		}
	}
	s.offered[key] = slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == chooseTool })
	if key == "spawn" {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "spawn", Name: "task_spawn", Arguments: json.RawMessage(`{"request_id":"helper","prompt":"helper work","mode":"plan","allow_write":false,"allow_exec":false,"allow_delegate":false,"max_turns":2,"max_tokens":10,"timeout_seconds":5}`)}}}, nil
	}
	if args, ok := s.args[key]; ok {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "call-" + key, Name: chooseTool, Arguments: json.RawMessage(args)}}}, nil
	}
	return provider.Turn{Text: "done"}, nil
}

type chooseCatalogBackend struct {
	backend
	models []provider.ModelInfo
}

func (b chooseCatalogBackend) ModelCatalog(context.Context, provider.Credential) (provider.ModelCatalog, error) {
	return provider.ModelCatalog{Provider: provider.OpenAI, Auth: provider.OAuth, Source: "fixture", Models: b.models, Native: json.RawMessage("null")}, nil
}

func chooseEngine(t *testing.T, args map[string]string, claude bool, catalog []provider.ModelInfo, roster modelroster.Document) (*core.Engine, *chooseScript) {
	t.Helper()
	script := &chooseScript{args: args, offered: map[string]bool{}, helper: make(chan struct{})}
	var adapter provider.Backend = backend{script.complete}
	if catalog != nil {
		adapter = chooseCatalogBackend{backend{script.complete}, catalog}
	}
	backends := map[provider.Name]provider.Backend{provider.OpenAI: adapter}
	if claude {
		backends[provider.Anthropic] = backend{script.complete}
	}
	e, err := newTestEngine(t, t.Context(), fixtureConfig(t, core.Config{Directory: t.TempDir(), Credentials: credentials{}, Backends: backends}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := e.Roster.Put(t.Context(), roster); err != nil {
		t.Fatal(err)
	}
	return e, script
}

func chooseRoster(openai, anthropic []string) modelroster.Document {
	doc := modelroster.Empty()
	doc.Providers["openai"], doc.Providers["anthropic"] = openai, anthropic
	return doc
}

func chooseRun(t *testing.T, e *core.Engine, prompt string, unattended bool) (core.Run, modelroster.ChoiceResult, bool) {
	t.Helper()
	r := request(t)
	r.RequestID, r.Prompt, r.Loop, r.Unattended = prompt, prompt, core.LoopRequest{Version: 1}, unattended
	run := offerRun(t, e, r)
	for _, ev := range runEvents(t, e, run.ID) {
		if m := ev.Message; m != nil && m.Role == provider.ToolRole {
			var got modelroster.ChoiceResult
			if !m.IsError {
				if err := json.Unmarshal([]byte(m.Content), &got); err != nil {
					t.Fatal(err)
				}
			}
			return run, got, m.IsError
		}
	}
	t.Fatal("no tool result")
	return run, modelroster.ChoiceResult{}, false
}

func chooseRoute(t *testing.T, e *core.Engine, run core.Run) *modelroster.Choice {
	t.Helper()
	route, err := e.Roster.ConversationRoute(string(run.SessionID))
	if err != nil {
		t.Fatal(err)
	}
	return route
}

func TestChooseModelPicksTheFastModelForThisConversationOnly(t *testing.T) {
	e, _ := chooseEngine(t, map[string]string{"faster": `{"profile":"fast","scope":"conversation"}`}, false, nil,
		chooseRoster([]string{"gpt-6.1-sol", "gpt-6.1-mini"}, nil))
	run, got, failed := chooseRun(t, e, "faster", false)
	if failed || got.Result != "changed" || got.Model != "gpt-6.1-mini" || got.Scope != "conversation" || got.Applies != "next_turn" {
		t.Fatalf("faster = %+v failed=%t", got, failed)
	}
	if route := chooseRoute(t, e, run); route == nil || *route != (modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-mini"}) {
		t.Fatalf("route = %+v", route)
	}
	r := request(t)
	r.RequestID, r.Prompt, r.Loop = "other", "other", core.LoopRequest{Version: 1}
	if route := chooseRoute(t, e, offerRun(t, e, r)); route != nil {
		t.Fatalf("another conversation got %+v", route)
	}
	if pin, err := e.Roster.Default(); err != nil || pin != nil {
		t.Fatalf("this conversation's choice pinned %+v %v", pin, err)
	}
}

func TestChooseModelRefusalsLeaveTheChoiceAsItIs(t *testing.T) {
	e, _ := chooseEngine(t, map[string]string{
		"paid":    `{"model":"fixture","scope":"always"}`,
		"nowhere": `{"model":"gpt-unknown","scope":"conversation"}`,
		"cheap":   `{"profile":"cheap","scope":"conversation"}`,
	}, false, nil, chooseRoster([]string{"gpt-6.1-sol"}, nil))
	for prompt, reason := range map[string]string{"paid": "api_key_route", "nowhere": "not_on_routes", "cheap": ""} {
		run, got, failed := chooseRun(t, e, prompt, false)
		if failed != (reason == "") || got.Reason != reason || (reason != "" && got.Result != "refused") {
			t.Fatalf("%s = %+v failed=%t", prompt, got, failed)
		}
		if route := chooseRoute(t, e, run); route != nil {
			t.Fatalf("%s stored %+v", prompt, route)
		}
	}
	if pin, err := e.Roster.Default(); err != nil || pin != nil {
		t.Fatalf("a refusal pinned %+v %v", pin, err)
	}
}

func TestChooseModelKeepsTheClaudeRouteForAttendedRuns(t *testing.T) {
	e, _ := chooseEngine(t, map[string]string{"claude": `{"model":"claude-haiku-5","scope":"conversation"}`}, true, nil,
		chooseRoster([]string{"gpt-6.1-sol"}, []string{"claude-haiku-5"}))
	run, got, failed := chooseRun(t, e, "claude", true)
	if failed || got.Result != "refused" || got.Reason != "unavailable_here" || chooseRoute(t, e, run) != nil {
		t.Fatalf("unattended = %+v failed=%t", got, failed)
	}
	r := request(t)
	r.RequestID, r.Prompt, r.Loop = "attended", "claude", core.LoopRequest{Version: 1}
	run = offerRun(t, e, r)
	if route := chooseRoute(t, e, run); route == nil || route.Provider != "anthropic" || route.Model != "claude-haiku-5" {
		t.Fatalf("attended route = %+v", route)
	}
}

func TestChooseModelReadsVisionOnlyFromTheSubscriptionCatalog(t *testing.T) {
	catalog := []provider.ModelInfo{
		{Provider: provider.OpenAI, Auth: provider.OAuth, Model: "gpt-6.1-mini", Capabilities: json.RawMessage(`{"input_modalities":["text"]}`)},
		{Provider: provider.OpenAI, Auth: provider.OAuth, Model: "gpt-6.1-sol", Capabilities: json.RawMessage(`{"input_modalities":["text","image"]}`)},
	}
	e, _ := chooseEngine(t, map[string]string{"see": `{"profile":"vision","scope":"conversation"}`}, false, catalog,
		chooseRoster([]string{"gpt-6.1-mini", "gpt-6.1-sol", "gpt-6.1-retired"}, nil))
	_, got, failed := chooseRun(t, e, "see", false)
	if failed || got.Model != "gpt-6.1-sol" || got.Facts == nil || got.Facts.Vision != (modelroster.Fact{Value: modelroster.FactYes, Source: "catalog"}) {
		t.Fatalf("vision = %+v failed=%t", got, failed)
	}
}

func TestChooseModelOfferedToTopLevelLoopRunsOnly(t *testing.T) {
	e, script := chooseEngine(t, nil, false, nil, chooseRoster(nil, nil))
	legacy := request(t)
	legacy.RequestID, legacy.Prompt = "legacy", "legacy"
	offerRun(t, e, legacy)
	for _, prompt := range []string{"lead", "print"} {
		r := request(t)
		r.RequestID, r.Prompt, r.Loop, r.Unattended = prompt, prompt, core.LoopRequest{Version: 1}, prompt == "print"
		offerRun(t, e, r)
	}
	spawn := request(t)
	spawn.RequestID, spawn.Prompt, spawn.Loop, spawn.MaxTasks, spawn.MaxTurns = "spawn", "spawn", core.LoopRequest{Version: 1}, 1, 8
	offerRun(t, e, spawn)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	select {
	case <-script.helper:
	case <-ctx.Done():
		t.Fatal("helper never ran")
	}
	script.mu.Lock()
	defer script.mu.Unlock()
	if script.offered["legacy"] || !script.offered["lead"] || !script.offered["print"] || !script.offered["spawn"] {
		t.Fatalf("offers = %v", script.offered)
	}
	if offered, ran := script.offered["helper work"]; !ran || offered {
		t.Fatalf("helper offers = %v", script.offered)
	}
}
