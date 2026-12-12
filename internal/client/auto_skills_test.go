package client

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func autoSkillRequest() protocol.Request {
	return protocol.Request{RequestID: "auto_1", Provider: "openai", Auth: "api-key", Model: "fixture",
		Prompt: "inspect", Workspace: "/core/work", Mode: "plan", MaxTurns: 3, MaxTokens: 128, Timeout: 60,
		AutoSkills: &protocol.AutoSkillPolicy{Candidates: []protocol.SkillRef{
			{Scope: "workspace", ID: "example", SHA256: strings.Repeat("a", 64)},
		}, MaxCalls: 2, MaxBytes: 128 << 10}}
}

func TestAutoSkillReceiptTakesTheSlotsRoute(t *testing.T) {
	for _, tc := range []struct {
		name     string
		route    bool
		change   func(*protocol.Request)
		admitted bool
	}{
		{"route and effort resolved", false, func(*protocol.Request) {}, true},
		{"slot changed", false, func(r *protocol.Request) { r.ModelSlot = "work" }, false},
		{"candidates changed", false, func(r *protocol.Request) { r.AutoSkills.Candidates[0].SHA256 = strings.Repeat("b", 64) }, false},
		{"a resolved slot's route changed", true, func(*protocol.Request) {}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := skillCatalogClient(t, false, func(w http.ResponseWriter, r *http.Request) {
				var recorded protocol.Request
				if err := json.NewDecoder(r.Body).Decode(&recorded); err != nil {
					t.Error(err)
				}
				recorded.Provider, recorded.Auth, recorded.Model = "anthropic", "oauth", "claude-opus-5-5"
				if !tc.route {
					recorded.Reasoning = protocol.Reasoning{Effort: "high"}
				}
				tc.change(&recorded)
				body, err := json.Marshal(recorded)
				if err != nil {
					t.Error(err)
				}
				authJSON(t, w, `{"id":"R","state":"running","sequence":1,"request":`+string(body)+`}`)
			})
			request := autoSkillRequest()
			request.Provider, request.Auth, request.Model, request.ModelSlot = "", "", "", "plan"
			if tc.route {
				request.Provider, request.Auth, request.Model = "openai", "oauth", "gpt-6.2-sol"
				request.ModelChoice = &protocol.ModelChoice{Slot: "plan", Candidate: "primary", Reason: "available"}
				if err := request.Validate(); err != nil {
					t.Fatalf("a resolved slot request is not valid: %v", err)
				}
			}
			if _, err := c.Submit(t.Context(), request); (err == nil) != tc.admitted {
				t.Fatalf("a slotted turn's receipt was judged %v", err)
			}
		})
	}
}

func TestThePackIsListedAndReadLikeAnyScope(t *testing.T) {
	content := "abc"
	doc := fmt.Sprintf(`{"scope":"pack","id":"code-craft","name":"code-craft","description":"d","path":"/biv/skills/code-craft/SKILL.md","sha256":"%x","bytes":3,"available":true`, sha256.Sum256([]byte(content)))
	c := skillCatalogClient(t, false, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/skills":
			authJSON(t, w, "["+doc+"}]")
		case "/v1/skills/pack/code-craft":
			authJSON(t, w, doc+`,"content":"`+content+`"}`)
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	if list, err := c.Skills(t.Context(), "/core/work", "pack"); err != nil || len(list) != 1 {
		t.Fatalf("the pack was not listed: %v %v", list, err)
	}
	if s, err := c.Skill(t.Context(), "/core/work", "pack", "code-craft"); err != nil || s.Scope != "pack" {
		t.Fatalf("a pack skill was not read: %+v %v", s, err)
	}
}

func TestAutoSkillsRefuseInvalidRequestsBeforeSubmission(t *testing.T) {
	for _, tc := range []struct {
		name       string
		invalid    bool
		management bool
	}{
		{"invalid local budget", true, false},
		{"wrong authority", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := skillCatalogClient(t, tc.management, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				t.Errorf("a refused automatic selection reached the engine: %s %s", r.Method, r.URL)
			})
			request := autoSkillRequest()
			want := ErrManagement
			if tc.invalid {
				request.AutoSkills.MaxCalls = 0
				want = protocol.ErrInvalid
			}
			if _, err := c.Submit(t.Context(), request); !errors.Is(err, want) || calls.Load() != 0 {
				t.Fatalf("guard returned %v after %d calls; want %v before any", err, calls.Load(), want)
			}
		})
	}
}

func TestAutoSkillReceiptPinsCandidatesBudgetRouteAndGrants(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(*protocol.Request)
		prepare func(*protocol.Request)
	}{
		{"unchanged", nil, nil},
		{"policy omitted", func(r *protocol.Request) { r.AutoSkills = nil }, nil},
		{"hash changed", func(r *protocol.Request) { r.AutoSkills.Candidates[0].SHA256 = strings.Repeat("b", 64) }, nil},
		{"calls changed", func(r *protocol.Request) { r.AutoSkills.MaxCalls++ }, nil},
		{"bytes changed", func(r *protocol.Request) { r.AutoSkills.MaxBytes++ }, nil},
		{"tasks changed", func(r *protocol.Request) { r.AutoSkills.Tasks = true }, nil},
		{"auth changed", func(r *protocol.Request) { r.Auth = "oauth" }, nil},
		{"mode changed", func(r *protocol.Request) { r.Mode = "work" }, nil},
		{"session changed", func(r *protocol.Request) { r.SessionID = "another" }, nil},
		{"write granted", func(r *protocol.Request) { r.AllowWrite = true }, nil},
		{"memory read added", func(r *protocol.Request) { r.MemoryScope = "all" }, nil},
		{"memory write widened", func(r *protocol.Request) { r.MemoryScope = "all" }, func(r *protocol.Request) {
			r.Mode, r.MemoryScope, r.AllowMemoryWrite = "work", "workspace", true
		}},
		{"research added", func(r *protocol.Request) { r.Research = true }, nil},
		{"LSP added", func(r *protocol.Request) { r.LSPServers = []string{"other_server"} }, nil},
		{"delegation added", func(r *protocol.Request) { r.MaxTasks, r.TaskTurns = 1, 10 }, nil},
		{"browser added", func(r *protocol.Request) {
			r.Browser = &protocol.BrowserPolicy{Caller: "fixture", Modes: []string{"fresh"}, MaxReads: 8, Priority: "interactive"}
		}, nil},
		{"browser mode", func(r *protocol.Request) { r.Browser.Modes = []string{"fresh"} }, autoBrowserRequest},
		{"browser caller", func(r *protocol.Request) { r.Browser.Caller = "other" }, autoBrowserRequest},
		{"browser profile", func(r *protocol.Request) { r.Browser.Profile = "unexpected" }, autoBrowserRequest},
		{"browser reads", func(r *protocol.Request) { r.Browser.MaxReads++ }, autoBrowserRequest},
		{"browser priority", func(r *protocol.Request) { r.Browser.Priority = "interactive" }, autoBrowserRequest},
		{"browser removed", func(r *protocol.Request) { r.Browser = nil }, autoBrowserRequest},
		{"unchanged browser", nil, autoBrowserRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := skillCatalogClient(t, false, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/v1/runs" {
					t.Errorf("unexpected path: %s %s", r.Method, r.URL)
				}
				var recorded protocol.Request
				if err := json.NewDecoder(r.Body).Decode(&recorded); err != nil {
					t.Error(err)
				}
				if tc.change != nil {
					tc.change(&recorded)
				}
				body, err := json.Marshal(recorded)
				if err != nil {
					t.Error(err)
				}
				authJSON(t, w, `{"id":"R","state":"running","sequence":1,"request":`+string(body)+`,"future":9007199254740993}`)
			})
			request := autoSkillRequest()
			if tc.prepare != nil {
				tc.prepare(&request)
			}
			run, err := c.Submit(t.Context(), request)
			if tc.change != nil {
				if !errors.Is(err, protocol.ErrProtocol) {
					t.Fatalf("changed admission was accepted: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(run)
				if err != nil || !strings.Contains(string(raw), `"future":9007199254740993`) {
					t.Fatalf("native receipt changed: %s %v", raw, err)
				}
			}
			if calls.Load() != 1 {
				t.Fatalf("receipt handling retried or changed route: %d calls", calls.Load())
			}
		})
	}
}

func autoBrowserRequest(request *protocol.Request) {
	request.Browser = &protocol.BrowserPolicy{Caller: "fixture", Modes: []string{"search"}, MaxReads: 1, Priority: "background"}
}
