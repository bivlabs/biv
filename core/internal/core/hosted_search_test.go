package core_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type searchBackend struct{ backend }

func (searchBackend) HostsWebSearch(mode provider.AuthMode) bool { return mode == provider.OAuth }

type fixedSearch struct{ searchBackend }

func (fixedSearch) EndRun(string) {}

type seenCall struct {
	search *provider.WebSearch
	tools  []string
}

func recordCalls(turns ...provider.Turn) (backend, func() []seenCall) {
	var mu sync.Mutex
	var seen []seenCall
	return backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		mu.Lock()
		defer mu.Unlock()
		call := seenCall{search: in.WebSearch}
		for _, tool := range in.Tools {
			call.tools = append(call.tools, tool.Name)
		}
		seen = append(seen, call)
		if len(seen) > len(turns) {
			return provider.Turn{Text: "done"}, nil
		}
		return turns[len(seen)-1], nil
	}}, func() []seenCall {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

func searchRequest(t *testing.T, auth provider.AuthMode, modes ...string) core.Request {
	t.Helper()
	input := request(t)
	input.Auth, input.Mode = auth, "plan"
	input.Browser = &browser.Policy{Caller: "plan", Modes: modes, MaxReads: 2, Priority: "interactive"}
	return input
}

func runSearch(t *testing.T, adapter provider.Backend, input core.Request) (core.Run, []core.Event) {
	t.Helper()
	engine := budgetEngine(t, adapter)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	return final, events
}

func TestHostedSearchReplacesSearchWebOnlyOnASubscriptionThatHostsIt(t *testing.T) {
	for _, test := range []struct {
		name          string
		hosts         bool
		auth          provider.AuthMode
		modes         []string
		research      bool
		hosted, fetch bool
	}{
		{"subscription with search", true, provider.OAuth, []string{"search"}, false, true, false},
		{"page reads add fetch", true, provider.OAuth, []string{"search", "fresh"}, false, true, true},
		{"source reads add fetch", true, provider.OAuth, []string{"search"}, true, true, true},
		{"no search selected", true, provider.OAuth, []string{"fresh"}, false, false, false},
		{"api key keeps search_web", true, provider.APIKey, []string{"search"}, false, false, false},
		{"route without hosted search", false, provider.OAuth, []string{"search"}, false, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			plain, seen := recordCalls()
			var adapter provider.Backend = plain
			if test.hosts {
				adapter = searchBackend{plain}
			}
			input := searchRequest(t, test.auth, test.modes...)
			input.Research = test.research
			if final, _ := runSearch(t, adapter, input); final.State != core.Completed {
				t.Fatalf("run ended %s: %s", final.State, final.Error)
			}
			call := seen()[0]
			searchWeb := slices.Contains(call.tools, "search_web")
			if (call.search != nil) != test.hosted || test.hosted && (call.search.Fetch != test.fetch || call.search.Limit != 2) {
				t.Fatalf("hosted search offered as %+v", call.search)
			}
			if wantSearchWeb := slices.Contains(test.modes, "search") && !test.hosted; searchWeb != wantSearchWeb {
				t.Fatalf("search_web offered %t with tools %v", searchWeb, call.tools)
			}
		})
	}
}

func hostedCall(id string, failed bool) provider.HostedCall {
	return provider.HostedCall{Call: provider.ToolCall{ID: id, Name: "web_search", Arguments: json.RawMessage(`{"type":"search","query":"registry v1"}`)},
		Result: `{"status":"completed","citations":[{"url":"https://registry.example/changelog","text":"The registry retired the v1 endpoint in March 2026."}]}`,
		Failed: failed}
}

func TestHostedCallsAreJournaledAsToolsAheadOfTheirTurn(t *testing.T) {
	adapter, _ := recordCalls(provider.Turn{Text: "Answer.", Hosted: []provider.HostedCall{hostedCall("ws_1", false)}})
	final, events := runSearch(t, searchBackend{adapter}, searchRequest(t, provider.OAuth, "search"))
	if final.State != core.Completed {
		t.Fatalf("run ended %s: %s", final.State, final.Error)
	}
	var order []string
	for _, event := range events {
		switch {
		case event.ModelRequest != nil && !event.ModelRequest.WebSearch:
			t.Fatalf("a model request did not record its hosted search: %+v", event.ModelRequest)
		case event.Kind == "tool_started":
			order = append(order, "started "+event.ToolCall.ID+" "+event.ToolCall.Name)
		case event.Message != nil && event.Message.Role == provider.Assistant && len(event.Message.ToolCalls) > 0:
			call := event.Message.ToolCalls[0]
			if !call.Hosted || string(call.Arguments) != `{"type":"search","query":"registry v1"}` {
				t.Fatalf("hosted call journaled as %+v", call)
			}
			order = append(order, "asked "+call.ID)
		case event.Message != nil && event.Message.Role == provider.ToolRole:
			if !strings.Contains(event.Message.Content, "https://registry.example/changelog") || event.Message.IsError {
				t.Fatalf("hosted result journaled as %+v", event.Message)
			}
			order = append(order, "result "+event.Message.ToolCallID)
		case event.Message != nil && event.Message.Role == provider.Assistant:
			order = append(order, "answer "+event.Message.Content)
		}
	}
	if want := []string{"asked ws_1", "started ws_1 web_search", "result ws_1", "answer Answer."}; !slices.Equal(order, want) {
		t.Fatalf("journal order %v, want %v", order, want)
	}
}

func TestHostedSearchStopsAtTheRunsLimit(t *testing.T) {
	more := provider.ToolCall{ID: "next", Name: "not_a_tool", Arguments: json.RawMessage(`{}`)}
	adapter, seen := recordCalls(provider.Turn{ToolCalls: []provider.ToolCall{more},
		Hosted: []provider.HostedCall{hostedCall("ws_1", false), hostedCall("ws_2", false)}})
	if final, _ := runSearch(t, searchBackend{adapter}, searchRequest(t, provider.OAuth, "search")); final.State != core.Completed {
		t.Fatalf("run ended %s: %s", final.State, final.Error)
	}
	calls := seen()
	if len(calls) != 2 || calls[0].search == nil || calls[1].search != nil || slices.Contains(calls[1].tools, "search_web") {
		t.Fatalf("after two searches of two the calls offered %+v", calls)
	}
}

func TestAFailedHostedSearchHandsTheRestOfTheRunToSearchWeb(t *testing.T) {
	more := provider.ToolCall{ID: "next", Name: "not_a_tool", Arguments: json.RawMessage(`{}`)}
	failed := provider.Turn{ToolCalls: []provider.ToolCall{more}, Hosted: []provider.HostedCall{hostedCall("ws_1", true)}}
	t.Run("a route that takes new tools", func(t *testing.T) {
		adapter, seen := recordCalls(failed)
		_, events := runSearch(t, searchBackend{adapter}, searchRequest(t, provider.OAuth, "search"))
		calls := seen()
		if len(calls) != 2 || calls[1].search != nil || !slices.Contains(calls[1].tools, "search_web") {
			t.Fatalf("after a failed search the calls offered %+v", calls)
		}
		prefixes := 0
		for _, event := range events {
			if event.Kind == "context_prefix" {
				prefixes++
			}
		}
		if prefixes != 2 {
			t.Fatalf("the changed tools were journaled in %d prefixes", prefixes)
		}
	})
	t.Run("a route that keeps its tools for the run", func(t *testing.T) {
		adapter, seen := recordCalls(failed)
		runSearch(t, fixedSearch{searchBackend{adapter}}, searchRequest(t, provider.OAuth, "search"))
		if calls := seen(); len(calls) != 2 || calls[1].search == nil || calls[1].search.Limit != 1 ||
			slices.Contains(calls[1].tools, "search_web") {
			t.Fatalf("a fixed route's later call offered %+v", calls)
		}
	})
}

func TestHostedFallbackAdmitsLocalSearchOnlyOnItsOfferedTurn(t *testing.T) {
	search := provider.ToolCall{Name: "search_web", ID: "before", Arguments: []byte(`{}`)}
	first := provider.Turn{ToolCalls: []provider.ToolCall{search}, Hosted: []provider.HostedCall{hostedCall("receipt", true)}}
	search.ID = "after"
	adapter, seen := recordCalls(first, provider.Turn{ToolCalls: []provider.ToolCall{search}})
	input := searchRequest(t, provider.OAuth, "search")
	input.MaxTurns = 3
	final, events := runSearch(t, searchBackend{adapter}, input)
	calls := seen()
	if final.State != core.Completed || len(calls) != 3 || slices.Contains(calls[0].tools, search.Name) || !slices.Contains(calls[1].tools, search.Name) {
		t.Fatalf("unexpected offers or final state: %+v, %s: %s", calls, final.State, final.Error)
	}
	var results []string
	for _, ev := range events {
		if m := ev.Message; m != nil && (m.ToolCallID == "before" || m.ToolCallID == "after") && m.IsError {
			results = append(results, m.Content)
		}
	}
	if !slices.Equal(results, []string{"\nTool error: invalid tool arguments: tool \"search_web\" is not available in this turn",
		"\nTool error: invalid run request: search query must be 1..2048 bytes"}) {
		t.Fatalf("expected turn refusal, then local query validation: %q", results)
	}
}

func TestMemoryHoldsAFactCopiedFromAHostedSearch(t *testing.T) {
	answer := "From the search: The registry retired the v1 endpoint in March 2026. We still call it."
	f := &recordFixture{workspace: request(t).Workspace, release: make(chan struct{})}
	f.engine = budgetEngine(t, searchBackend{backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "extract" {
			f.mu.Lock()
			defer f.mu.Unlock()
			return provider.Turn{Text: f.reply}, nil
		}
		return provider.Turn{Text: answer, Hosted: []provider.HostedCall{hostedCall("ws_1", false)}}, nil
	}}})
	run := f.submit(t, func(r *core.Request) {
		r.Prompt, r.Mode, r.Auth = "search it", "plan", provider.OAuth
		r.Browser = &browser.Policy{Caller: "plan", Modes: []string{"search"}, MaxReads: 2, Priority: "interactive"}
	})
	if final := completed(t, f.engine, run.ID); final.State != core.Completed {
		t.Fatalf("search run ended %s: %s", final.State, final.Error)
	}
	reply := runEvent(t, f.engine, run.ID, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.Assistant && e.Message.Content == answer
	})
	expectStatus(t, f.decide(t, proposed("add", "fact", "fact-registry-v1", "workspace", "observed",
		"The registry retired the v1 endpoint in March 2026.",
		pointAt(run.ID, reply, "The registry retired the v1 endpoint in March 2026"))), "held", "")
	result := runEvent(t, f.engine, run.ID, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.ToolRole
	})
	item := expectStatus(t, f.decide(t, proposed("add", "fact", "fact-registry-source", "workspace", "observed",
		"The registry changelog is at registry.example.", pointAt(run.ID, result, "https://registry.example/changelog"))), "held", "")
	if speaker := item.Entry.Metadata.Sources[0].Speaker; speaker != "external" {
		t.Fatalf("a hosted search result was read as speaker %s", speaker)
	}
}
