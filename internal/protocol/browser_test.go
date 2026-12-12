package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestBivResearchExcludesLoggedInProfiles(t *testing.T) {
	for _, mode := range []string{"plan", "work"} {
		request := Request{RequestID: "profile-policy", Provider: "openai", Auth: "oauth", Model: "fixture",
			Prompt: "Read the selected source", Workspace: t.TempDir(), Mode: mode,
			MaxTurns: 1, MaxTokens: 128, Timeout: 5,
			Browser: &BrowserPolicy{Caller: "biv", Modes: []string{"profile"}, Profile: "research",
				MaxReads: 1, Priority: "interactive"}}
		if err := request.Validate(); !errors.Is(err, ErrBrowserProfileExcluded) {
			t.Fatalf("%s acquired profile access excluded by owner policy: %v", mode, err)
		}
		request.Browser.Modes, request.Browser.Profile = []string{"fresh", "search"}, ""
		if err := request.Validate(); err != nil {
			t.Fatalf("fresh research was blocked: %v", err)
		}
	}
}

func TestBrowserReceiptPreservesSourceAndUnknownNativeFields(t *testing.T) {
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("rendered")))
	raw := `{"sequence":9,"run_id":"run","kind":"browser_read","browser_read":{"tool_call_id":"page","caller":"plan","operation":"read","result":{"requested_url":"https://example.com","final_url":"https://example.com/","fetched_at":"2026-11-08T00:00:00Z","mode":"fresh","text":"rendered","sha256":"` + hash + `","complete":false,"settled":true,"blocked_requests":1}},"native":9007199254740993}`
	var event Event
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatal(err)
	}
	read, err := DecodeBrowserRead(event)
	if err != nil || read.Result.Complete || read.Result.Blocked != 1 || read.Caller != "plan" {
		t.Fatalf("partial browser read changed: %+v %v", read, err)
	}
	encoded, err := json.Marshal(event)
	if err != nil || !strings.Contains(string(encoded), "9007199254740993") {
		t.Fatalf("native fields lost: %s %v", encoded, err)
	}
	for _, invalid := range []string{
		strings.Replace(raw, `"complete":false`, `"complete":true`, 1),
		strings.Replace(raw, `"text":"rendered"`, `"text":"changed"`, 1),
		strings.Replace(raw, `"mode":"fresh"`, `"mode":"profile"`, 1),
		strings.Replace(raw, `"operation":"read"`, `"operation":"search"`, 1),
	} {
		if err := json.Unmarshal([]byte(invalid), &event); err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeBrowserRead(event); err == nil {
			t.Fatal("inconsistent browser receipt accepted")
		}
	}
}

func TestLocalBrowserReceiptBindsSourceAndLayoutWithoutExecutionGrants(t *testing.T) {
	request := Request{RequestID: "local-observation", Provider: "openai", Auth: "oauth", Model: "fixture",
		Prompt: "Inspect the existing report", Workspace: t.TempDir(), Mode: "plan",
		MaxTurns: 2, MaxTokens: 128, Timeout: 10,
		Browser: &BrowserPolicy{Caller: "biv", Modes: []string{"local"}, MaxReads: 2, Priority: "background"}}
	if err := request.Validate(); err != nil || request.AllowWrite || request.AllowExec {
		t.Fatalf("local observation changed read-only authority: %+v %v", request, err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("rendered")))
	base := BrowserRead{ToolCallID: "local", Caller: "biv", Operation: "observe",
		Path: "preview.html", InputSHA256: strings.Repeat("a", 64),
		Result: BrowserResult{RequestedURL: "workspace:preview.html", FinalURL: "about:blank",
			Mode: "local", FetchedAt: time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC),
			Text: "rendered", SHA256: hash, Complete: true, Settled: true,
			Layout: &BrowserLayout{Width: 400, Height: 900, DocumentWidth: 400, DocumentHeight: 900}}}
	for _, tc := range []struct {
		name   string
		change func(*BrowserRead)
		valid  bool
	}{
		{"complete", func(*BrowserRead) {}, true},
		{"missing-layout", func(r *BrowserRead) { r.Result.Layout = nil }, false},
		{"missing-source", func(r *BrowserRead) { r.InputSHA256 = "" }, false},
		{"blocked-success", func(r *BrowserRead) { r.Result.Blocked = 1 }, false},
		{"partial", func(r *BrowserRead) { r.Result.Blocked = 1; r.Result.Complete = false }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read := base
			tc.change(&read)
			raw, err := json.Marshal(map[string]any{"sequence": 9, "run_id": "run", "kind": "browser_read", "browser_read": read})
			if err != nil {
				t.Fatal(err)
			}
			var event Event
			if err := json.Unmarshal(raw, &event); err != nil {
				t.Fatal(err)
			}
			got, err := DecodeBrowserRead(event)
			if (err == nil) != tc.valid || err == nil && got.Result.Complete != read.Result.Complete {
				t.Fatalf("local observation validity changed: %+v %v", got, err)
			}
		})
	}
}
