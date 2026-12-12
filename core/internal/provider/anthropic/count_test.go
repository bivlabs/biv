package anthropic_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCountTokensPreservesNativeContextAndAuthRoute(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey} {
		t.Run(string(mode), func(t *testing.T) {
			in := input(mode)
			in.WorkDisposition = true
			in.System = "current-system"
			in.Reasoning.Thinking = "adaptive"
			in.Tools = []provider.Tool{{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`)}}
			native := json.RawMessage(`{"type":"compaction","content":"summary","signature":"opaque","native_future":7}`)
			in.Messages = []provider.Message{
				{Role: provider.Assistant, Native: &provider.NativeState{Provider: provider.Anthropic, Blocks: []json.RawMessage{native}}},
				{Role: provider.User, Content: "new task"},
				{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "c", Name: "read", Arguments: json.RawMessage(`{"path":"a"}`)}}},
				{Role: provider.ToolRole, ToolCallID: "c", Content: "latest tool result"},
			}
			client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model  string `json:"model"`
					System []struct {
						Text string `json:"text"`
					} `json:"system"`
					Tools []struct {
						Name   string          `json:"name"`
						Schema json.RawMessage `json:"input_schema"`
					} `json:"tools"`
					Messages []struct {
						Content []json.RawMessage `json:"content"`
					} `json:"messages"`
					MaxTokens  *int            `json:"max_tokens"`
					Stream     *bool           `json:"stream"`
					Cache      json.RawMessage `json:"cache_control"`
					Compaction json.RawMessage `json:"compaction"`
					Thinking   struct {
						Type string `json:"type"`
					} `json:"thinking"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if r.URL.Path != "/v1/messages/count_tokens" || r.Header.Get("Accept") != "application/json" ||
					!strings.Contains(r.Header.Get("Anthropic-Beta"), "compact-2026-09-04") ||
					body.Model != in.Model || len(body.Tools) != 2 || body.Tools[1].Name != provider.WorkDispositionName || !strings.Contains(string(body.Tools[1].Schema), `"public_answer"`) ||
					len(body.System) == 0 || body.System[len(body.System)-1].Text != in.System ||
					body.MaxTokens != nil || body.Stream != nil || body.Cache != nil || body.Compaction != nil ||
					body.Thinking.Type != "adaptive" ||
					len(body.Messages) != 4 || len(body.Messages[0].Content) != 1 || string(body.Messages[0].Content[0]) != string(native) ||
					!strings.Contains(string(body.Messages[3].Content[0]), `"content":"latest tool result"`) {
					t.Error("counting changed the current context or sent generation-only options")
				}
				if r.Header.Get("X-Api-Key") != "fixture-access" || r.Header.Get("Authorization") != "" || body.Tools[0].Name != "read" {
					t.Error("API-key count changed billing mode")
				}
				if _, err := fmt.Fprint(w, `{"input_tokens":0}`); err != nil {
					t.Error(err)
				}
			})
			count, err := client.CountTokens(t.Context(), in)
			if err != nil || count.InputTokens != 0 || count.Kind != provider.ProviderEstimate ||
				count.Source != "anthropic.messages.count_tokens" {
				t.Fatalf("provider estimate or measured zero lost: %+v %v", count, err)
			}
		})
	}
}

func TestCountTokensRejectsMalformedOrFailedMeasurements(t *testing.T) {
	for _, body := range []string{`{}`, `{"input_tokens":null}`, `{"input_tokens":-1}`, `{"input_tokens":"1"}`} {
		t.Run(body, func(t *testing.T) {
			client := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
				if _, err := fmt.Fprint(w, body); err != nil {
					t.Error(err)
				}
			})
			if _, err := client.CountTokens(t.Context(), input(provider.APIKey)); err == nil {
				t.Fatal("malformed measurement accepted")
			}
		})
	}
	t.Run("HTTP failure", func(t *testing.T) {
		client := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			if _, err := fmt.Fprint(w, `{"error":{"message":"fixture-secret"}}`); err != nil {
				t.Error(err)
			}
		})
		if _, err := client.CountTokens(t.Context(), input(provider.APIKey)); err == nil || strings.Contains(err.Error(), "fixture-secret") {
			t.Fatalf("failed measurement accepted or body leaked: %v", err)
		}
	})
}
