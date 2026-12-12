package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/skills"
)

type skillSelectionTransport func(*http.Request) (*http.Response, error)

func (f skillSelectionTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestAutoSkillSelectionCapabilityRequiresEngine(t *testing.T) {
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}})
	for _, enabled := range []bool{false, true} {
		service := &server.Server{}
		if enabled {
			service.Engine = engine
		}
		response := httptest.NewRecorder()
		service.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil))
		if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"runtime.skill-selection.v1"`) != enabled {
			t.Fatal("capability is not bound to working engine", response.Code, response.Body.String())
		}
	}
}

type skillSelectionCredentials struct{}

func (skillSelectionCredentials) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	token := "fixture-before"
	if mode == provider.OAuth {
		token = "fixture-oauth"
	}
	return provider.Credential{Mode: mode, AccessToken: token, AccountID: "fixture-account"}, nil
}

func TestAutoSkillSelectionOpenAINativeTransport(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
		t.Run(string(mode), func(t *testing.T) {
			input := request(t)
			input.Auth = mode
			chosen := autoSkillFixture(t, input.Workspace, "chosen", autoSkillBody("chosen"))
			hidden := autoSkillFixture(t, input.Workspace, "hidden", autoSkillBody("hidden"))
			input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{autoSkillRef(chosen), autoSkillRef(hidden)}, MaxCalls: 1, MaxBytes: len(chosen.Content)}
			var calls atomic.Int32
			var initialTools, initialSystem string
			transport := skillSelectionTransport(func(r *http.Request) (*http.Response, error) {
				if mode == provider.APIKey {
					if r.URL.String() != "https://api.openai.com/v1/responses" || r.Header.Get("Authorization") != "Bearer fixture-before" {
						return nil, fmt.Errorf("API-key selection changed auth route")
					}
				} else if r.URL.String() != "https://chatgpt.com/backend-api/codex/responses" || r.Header.Get("Authorization") != "Bearer fixture-oauth" ||
					r.Header.Get("ChatGPT-Account-Id") != "fixture-account" {
					return nil, fmt.Errorf("OAuth selection changed auth route")
				}
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				var body struct {
					Tools        json.RawMessage              `json:"tools"`
					Instructions string                       `json:"instructions"`
					Input        []map[string]json.RawMessage `json:"input"`
				}
				if err := json.Unmarshal(raw, &body); err != nil {
					return nil, err
				}
				var output []map[string]any
				if calls.Add(1) == 1 {
					initialTools, initialSystem = string(body.Tools), body.Instructions
					if strings.Contains(string(raw), "BODY-SECRET") || !strings.Contains(body.Instructions, hidden.Description) || !strings.Contains(string(body.Tools), "skill_select") {
						return nil, fmt.Errorf("native first input was not metadata-only")
					}
					output = []map[string]any{
						{"id": "reasoning", "type": "reasoning", "encrypted_content": "native-signature-fixture", "summary": []any{}},
						{"id": "function", "type": "function_call", "call_id": "selection", "name": "skill_select",
							"arguments": `{"skills":[{"scope":"workspace","id":"chosen"}],"reason":"task needs chosen"}`},
					}
				} else {
					if initialTools != string(body.Tools) || initialSystem != body.Instructions ||
						strings.Count(string(raw), "BODY-SECRET-chosen") != 1 || strings.Contains(string(raw), "BODY-SECRET-hidden") ||
						!strings.Contains(string(raw), "native-signature-fixture") {
						return nil, fmt.Errorf("native continuation lost signature, static prefix, or selected-only disclosure")
					}
					results := 0
					for _, item := range body.Input {
						if string(item["type"]) == `"function_call_output"` && string(item["call_id"]) == `"selection"` {
							results++
						}
					}
					if results != 1 {
						return nil, fmt.Errorf("native selection result appeared %d times", results)
					}
					output = []map[string]any{{"id": "message", "type": "message", "status": "completed", "role": "assistant",
						"content": []map[string]string{{"type": "output_text", "text": "done"}}}}
				}
				event, err := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed", "output": output}})
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}},
					Body: io.NopCloser(strings.NewReader("data: " + string(event) + "\n\n"))}, nil
			})
			engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: skillSelectionCredentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: openai.New(&http.Client{Transport: transport})}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			allowFolderSkills(t, engine, input.Workspace)
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if final.State != core.Completed || calls.Load() != 2 {
				t.Fatalf("native transport selection failed: %+v calls=%d", final, calls.Load())
			}
			_, events := selectionEvents(t, engine, run.ID)
			var toolsHash, systemHash string
			for _, event := range events {
				if event.ModelRequest == nil {
					continue
				}
				if toolsHash != "" && (toolsHash != event.ModelRequest.ToolsSHA256 || systemHash != event.ModelRequest.SystemSHA256) {
					t.Fatal("selection changed native cache hashes")
				}
				toolsHash, systemHash = event.ModelRequest.ToolsSHA256, event.ModelRequest.SystemSHA256
			}
		})
	}
}
