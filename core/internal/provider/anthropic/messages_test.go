package anthropic_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

type requestBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   *string         `json:"content"`
	IsError   bool            `json:"is_error"`
}

type capturedRequest struct {
	Model     string `json:"model"`
	Stream    bool   `json:"stream"`
	MaxTokens int    `json:"max_tokens"`
	System    []requestBlock
	Messages  []struct {
		Role    string
		Content []requestBlock
	}
	Tools []struct {
		Name        string
		InputSchema json.RawMessage `json:"input_schema"`
	}
}

func TestCompleteSeparatesBillingAndPreservesToolHistory(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey} {
		t.Run(string(mode), func(t *testing.T) {
			in := input(mode)
			in.System = "Workspace instructions"
			in.Tools = []provider.Tool{
				{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`)},
				{Name: "custom", Parameters: json.RawMessage(`{"type":"object"}`)},
			}
			in.Messages = append(in.Messages,
				provider.Message{Role: provider.Assistant, Content: "Checking", ToolCalls: []provider.ToolCall{
					{ID: "old1", Name: "read", Arguments: json.RawMessage(`{"path":"a"}`)},
					{ID: "old2", Name: "custom", Arguments: json.RawMessage(`{}`)},
				}},
				provider.Message{Role: provider.ToolRole, ToolCallID: "old1", Content: "missing", IsError: true},
				provider.Message{Role: provider.ToolRole, ToolCallID: "old2", Content: ""},
				provider.Message{Role: provider.User, Content: "Try again"},
			)
			requests := make(chan capturedRequest, 1)
			client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				var captured capturedRequest
				if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" ||
					r.Header.Get("Anthropic-Version") != "2026-10-21" {
					t.Error("incorrect Messages request envelope")
				}
				if r.Header.Get("X-Api-Key") != "fixture-access" ||
					r.Header.Get("Authorization") != "" || r.Header.Get("Anthropic-Beta") != "" ||
					r.Header.Get("X-App") != "" || r.URL.RawQuery != "" {
					t.Error("API-key request carried another authentication route")
				}
				if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				requests <- captured
				events(t, w, start,
					`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"H"}}`,
					`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ello"}}`,
					blockStop,
					`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"new1","name":"read","input":{}}}`,
					`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":""}}`,
					`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a\\"}}`,
					`{"type":"ping"}`,
					`{"type":"future_metadata","detail":42}`,
					`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"nb\"}"}}`,
					`{"type":"content_block_stop","index":1}`,
					`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"new2","name":"custom","input":{}}}`,
					`{"type":"content_block_stop","index":2}`,
					`{"type":"message_delta","delta":{},"usage":{"output_tokens":8}}`,
					`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"input_tokens":null,"output_tokens":12,"cache_creation_input_tokens":0}}`,
					stop,
				)
			})
			var chunks []string
			turn, err := client.Complete(context.Background(), in, func(text string) error {
				chunks = append(chunks, text)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			captured := <-requests
			if turn.Text != "Hello" || !reflect.DeepEqual(chunks, []string{"H", "ello"}) ||
				!reflect.DeepEqual(turn.ToolCalls, []provider.ToolCall{
					{ID: "new1", Name: "read", Arguments: json.RawMessage(`{"path":"a\nb"}`)},
					{ID: "new2", Name: "custom", Arguments: json.RawMessage(`{}`)},
				}) {
				t.Fatalf("incorrect assembled turn: %+v, chunks: %v", turn, chunks)
			}
			total, ordinary, output, cached, written := int64(18), int64(11), int64(12), int64(7), int64(0)
			if !reflect.DeepEqual(turn.Usage, provider.Usage{Known: true, InputTokens: 11, OutputTokens: 12, CacheReadTokens: 7,
				Normalized: &provider.TokenUsage{TotalInputTokens: &total, OrdinaryInputTokens: &ordinary,
					OutputTokens: &output, CacheReadTokens: &cached, CacheWriteTokens: &written}}) {
				t.Fatalf("incorrect cumulative usage: %+v", turn.Usage)
			}
			if captured.Model != in.Model || captured.MaxTokens != 100 || !captured.Stream ||
				len(captured.Messages) != 3 || len(captured.Tools) != 2 {
				t.Fatalf("incorrect request shape: %+v", captured)
			}
			name := "read"
			if len(captured.System) != 1 {
				t.Fatal("API-key request has a system block it was not given")
			}
			if captured.System[len(captured.System)-1].Text != in.System ||
				captured.Tools[0].Name != name || string(captured.Tools[0].InputSchema) != `{"type":"object"}` ||
				captured.Messages[1].Role != "assistant" || len(captured.Messages[1].Content) != 3 ||
				captured.Messages[1].Content[1].Name != name {
				t.Fatal("system, schema, or assistant tool history was changed")
			}
			results := captured.Messages[2]
			if results.Role != "user" || len(results.Content) != 3 ||
				results.Content[0].Type != "tool_result" || results.Content[0].ToolUseID != "old1" ||
				!results.Content[0].IsError || results.Content[0].Content == nil || *results.Content[0].Content != "missing" ||
				results.Content[1].ToolUseID != "old2" || results.Content[1].Content == nil || *results.Content[1].Content != "" ||
				results.Content[2].Text != "Try again" {
				t.Fatalf("tool results must lead their user message: %+v", results)
			}
		})
	}
}

func TestCompleteAcceptsZeroUsage(t *testing.T) {
	in := input(provider.APIKey)
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		var request capturedRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if request.MaxTokens != in.MaxTokens {
			t.Errorf("max_tokens = %d", request.MaxTokens)
		}
		events(t, w, start, end,
			`{"type":"message_delta","delta":{},"usage":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}`, stop)
	})
	turn, err := client.Complete(context.Background(), in, nil)
	zero := int64(0)
	if err != nil || !reflect.DeepEqual(turn.Usage, provider.Usage{Known: true, Normalized: &provider.TokenUsage{
		TotalInputTokens: &zero, OrdinaryInputTokens: &zero, OutputTokens: &zero, CacheReadTokens: &zero, CacheWriteTokens: &zero,
	}}) {
		t.Fatalf("explicit zero usage was lost: %+v, %v", turn.Usage, err)
	}
}

func TestCachePolicyAndUnreportedCounters(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey} {
		for _, policy := range []provider.CachePolicy{"", provider.CacheReuse, provider.CacheProviderDefault} {
			t.Run(string(mode)+"/"+string(policy), func(t *testing.T) {
				in := input(mode)
				in.Cache = policy
				client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
					var body struct {
						Cache *struct {
							Type string `json:"type"`
							TTL  string `json:"ttl"`
						} `json:"cache_control"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
						return
					}
					if policy == provider.CacheProviderDefault {
						if body.Cache != nil {
							t.Error("provider-default sent a cache directive")
						}
					} else if body.Cache == nil || body.Cache.Type != "ephemeral" || body.Cache.TTL != "5m" {
						t.Errorf("short automatic cache directive lost: %+v", body.Cache)
					}
					events(t, w, `{"type":"message_start","message":{"usage":{"input_tokens":11,"cache_creation_input_tokens":0}}}`,
						`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":null,"output_tokens":2,"cache_read_input_tokens":null}}`, stop)
				})
				turn, err := client.Complete(t.Context(), in, nil)
				if err != nil {
					t.Fatal(err)
				}
				u := turn.Usage.Normalized
				if u == nil || u.TotalInputTokens != nil || u.CacheReadTokens != nil ||
					u.CacheWriteTokens == nil || *u.CacheWriteTokens != 0 ||
					u.OrdinaryInputTokens == nil || *u.OrdinaryInputTokens != 11 ||
					u.OutputTokens == nil || *u.OutputTokens != 2 {
					t.Fatalf("missing/null counters became measured zero: %+v", u)
				}
			})
		}
	}
}
