package core_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestBrowserSelectionBoundsReadsWithoutGrantingProfileAccess(t *testing.T) {
	engine := budgetEngine(t, backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		if len(input.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "forbidden", Name: "read_page", Arguments: json.RawMessage(`{"url":"https://example.com","mode":"profile"}`)},
				{ID: "unconfigured", Name: "read_page", Arguments: json.RawMessage(`{"url":"https://example.com","mode":"fresh"}`)},
				{ID: "over-limit", Name: "search_web", Arguments: json.RawMessage(`{"query":"Go documentation"}`)},
			}}, nil
		}
		return provider.Turn{Text: "Browser setup is unavailable. No profile was read."}, nil
	}})
	input := request(t)
	input.Mode = "plan"
	input.Browser = &browser.Policy{Caller: "plan", Modes: []string{"fresh", "search"}, MaxReads: 2, Priority: "interactive"}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	input.Browser.Modes[0] = "profile"
	final := completed(t, engine, run.ID)
	if final.State != core.Completed || final.Request.Browser.Modes[0] != "fresh" ||
		final.Request.AllowWrite || final.Request.AllowExec {
		t.Fatalf("selected policy changed: %+v", final.Request)
	}
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	reads, denied, bounded := 0, false, false
	for _, event := range events {
		if event.BrowserRead != nil {
			reads++
			read := event.BrowserRead
			if read.Caller != "plan" || read.ToolCallID != "unconfigured" ||
				read.Result.Mode != "fresh" || read.Result.Complete || read.Error == "" ||
				len(read.Result.SHA256) != 64 {
				t.Fatalf("unavailable browser claimed a successful visit: %+v", read)
			}
		}
		if event.Message != nil && event.Message.Role == provider.ToolRole {
			denied = denied || strings.Contains(event.Message.Content, "browser mode profile was not selected")
			bounded = bounded || strings.Contains(event.Message.Content, "browser read limit reached")
		}
	}
	if reads != 1 || !denied || !bounded {
		t.Fatalf("policy or budget lost: reads=%d denied=%t bounded=%t", reads, denied, bounded)
	}
}

func TestBrowserPolicyRejectsImplicitProfileAndInvalidBudget(t *testing.T) {
	base := request(t)
	for _, policy := range []browser.Policy{
		{Caller: "plan", Modes: []string{"profile"}, MaxReads: 8, Priority: "interactive"},
		{Caller: "plan", Modes: []string{"fresh"}, Profile: "personal", MaxReads: 8, Priority: "interactive"},
		{Caller: "plan", Modes: []string{"fresh"}, MaxReads: 0, Priority: "interactive"},
		{Caller: "plan", Modes: []string{"fresh"}, MaxReads: 25, Priority: "interactive"},
		{Caller: "plan", Modes: []string{"fresh", "fresh"}, MaxReads: 8, Priority: "interactive"},
	} {
		base.Browser = &policy
		if _, err := core.ParseRequest(base); err == nil {
			t.Fatalf("invalid browser selection accepted: %+v", policy)
		}
	}
}
