package openai_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func wireClient(t *testing.T, handler http.HandlerFunc) *openai.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := server.Client().Transport
	return openai.New(&http.Client{
		Timeout: 5 * time.Second,
		Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Scheme != "https" {
				t.Error("production endpoint must use HTTPS")
			}
			copy := r.Clone(r.Context())
			copy.URL.Scheme, copy.URL.Host = target.Scheme, target.Host
			copy.Host = r.URL.Host
			return transport.RoundTrip(copy)
		}),
	})
}

func input(mode provider.AuthMode) provider.Input {
	return provider.Input{
		Model: "fixture-model", System: "fixture instructions", MaxTokens: 91,
		Messages: []provider.Message{{Role: provider.User, Content: "hello"}},
		Credential: provider.Credential{
			Mode: mode, AccessToken: "synthetic-access", AccountID: "fixture-account",
		},
	}
}

func sendEvents(t *testing.T, w http.ResponseWriter, events ...string) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range events {
		if _, err := io.WriteString(w, "data: "+event+"\n\n"); err != nil {
			t.Error(err)
			return
		}
	}
	if err := http.NewResponseController(w).Flush(); err != nil {
		t.Error(err)
	}
}

const emptyComplete = `{"type":"response.completed","response":{"status":"completed","output":[]}}`

func TestCompleteSeparatesBillingModesAndSerializesHistory(t *testing.T) {
	for _, test := range []struct {
		name  string
		mode  provider.AuthMode
		limit int
	}{{"api-key", provider.APIKey, 91}, {"api-key/model-maximum", provider.APIKey, 0},
		{"oauth", provider.OAuth, 91}, {"oauth/model-maximum", provider.OAuth, 0}} {
		mode := test.mode
		t.Run(test.name, func(t *testing.T) {
			in := input(mode)
			in.MaxTokens = test.limit
			in.Messages = append(in.Messages,
				provider.Message{Role: provider.Assistant, Content: "checking", ToolCalls: []provider.ToolCall{
					{ID: "call-prev", Name: "read", Arguments: json.RawMessage(`{"path":"a"}`)},
				}},
				provider.Message{Role: provider.ToolRole, ToolCallID: "call-prev", Content: ""},
			)
			in.Tools = []provider.Tool{{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`)}}
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer synthetic-access" {
					t.Error("missing POST or bearer credential")
				}
				var body struct {
					Model        string                       `json:"model"`
					Instructions string                       `json:"instructions"`
					Stream       bool                         `json:"stream"`
					Store        *bool                        `json:"store"`
					Limit        *int                         `json:"max_output_tokens"`
					Input        []map[string]json.RawMessage `json:"input"`
					Tools        []struct {
						Type   string `json:"type"`
						Strict *bool  `json:"strict"`
					} `json:"tools"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if body.Model != in.Model || body.Instructions != in.System || !body.Stream || body.Store == nil || *body.Store {
					t.Error("incorrect common request fields")
				}
				switch mode {
				case provider.APIKey:
					limitChanged := body.Limit != nil
					if test.limit != 0 {
						limitChanged = body.Limit == nil || *body.Limit != test.limit
					}
					if r.Host != "api.openai.com" || r.URL.Path != "/v1/responses" || limitChanged ||
						r.Header.Get("ChatGPT-Account-Id") != "" {
						t.Error("API-key billing route changed")
					}
				case provider.OAuth:
					if r.Host != "chatgpt.com" || r.URL.Path != "/backend-api/codex/responses" || body.Limit != nil ||
						r.Header.Get("ChatGPT-Account-Id") != "fixture-account" {
						t.Error("OAuth subscription route changed")
					}
				}
				if len(body.Input) != 4 || string(body.Input[2]["type"]) != `"function_call"` ||
					string(body.Input[2]["call_id"]) != `"call-prev"` ||
					string(body.Input[3]["type"]) != `"function_call_output"` || string(body.Input[3]["output"]) != `""` {
					t.Error("tool history was not preserved")
				}
				if len(body.Tools) != 1 || body.Tools[0].Type != "function" || body.Tools[0].Strict == nil || *body.Tools[0].Strict {
					t.Error("tool schema must opt out of implicit strict mode")
				}
				sendEvents(t, w, emptyComplete)
			})
			turn, err := client.Complete(t.Context(), in, nil)
			if err != nil || turn.Usage.Known {
				t.Fatalf("turn=%+v error=%v", turn, err)
			}
		})
	}
}

func TestCompleteStreamsBeforeCompletionAndReturnsCompleteParallelCalls(t *testing.T) {
	emitted := make(chan struct{})
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		sendEvents(t, w,
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg","type":"message","status":"in_progress","content":[]}}`,
			`{"type":"response.output_text.delta","output_index":0,"content_index":0,"item_id":"msg","delta":"Hello"}`,
		)
		select {
		case <-emitted:
		case <-r.Context().Done():
			return
		}
		sendEvents(t, w,
			`{"type":"response.output_item.added","output_index":1,"item":{"id":"fc1","type":"function_call","call_id":"c1","name":"read","arguments":""}}`,
			`{"type":"response.output_item.added","output_index":2,"item":{"id":"fc2","type":"function_call","call_id":"c2","name":"list","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","output_index":2,"item_id":"fc2","delta":"{\"dir\":"}`,
			`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc1","delta":"{\"path\":"}`,
			`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc1","delta":"\"a\"}"}`,
			`{"type":"response.function_call_arguments.done","output_index":1,"item_id":"fc1","arguments":"{\"path\":\"a\"}"}`,
			`{"type":"response.output_text.delta","output_index":0,"content_index":0,"item_id":"msg","delta":"!"}`,
			`{"type":"response.completed","response":{"status":"completed","output":[{"id":"msg","type":"message","status":"completed","content":[{"type":"output_text","text":"Hello!"}]},{"id":"fc1","type":"function_call","status":"completed","call_id":"c1","name":"read","arguments":"{\"path\":\"a\"}"},{"id":"fc2","type":"function_call","status":"completed","call_id":"c2","name":"list","arguments":"{\"dir\":\".\"}"}],"usage":{"input_tokens":30,"output_tokens":7,"input_tokens_details":{"cached_tokens":12}}}}`,
		)
		<-r.Context().Done()
	})
	var chunks []string
	turn, err := client.Complete(t.Context(), input(provider.OAuth), func(text string) error {
		chunks = append(chunks, text)
		if len(chunks) == 1 {
			close(emitted)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(chunks, "") != "Hello!" || len(chunks) != 2 || turn.Text != "Hello!" {
		t.Fatalf("incremental chunks=%q text=%q", chunks, turn.Text)
	}
	if len(turn.ToolCalls) != 2 || turn.ToolCalls[0].ID != "c1" || turn.ToolCalls[1].ID != "c2" ||
		turn.ToolCalls[0].Name != "read" || string(turn.ToolCalls[0].Arguments) != `{"path":"a"}` ||
		string(turn.ToolCalls[1].Arguments) != `{"dir":"."}` {
		t.Fatalf("tool calls=%+v", turn.ToolCalls)
	}
	total, output, cached := int64(30), int64(7), int64(12)
	if !reflect.DeepEqual(turn.Usage, provider.Usage{Known: true, InputTokens: 30, OutputTokens: 7, CacheReadTokens: 12,
		Normalized: &provider.TokenUsage{TotalInputTokens: &total, OutputTokens: &output, CacheReadTokens: &cached}}) {
		t.Fatalf("usage=%+v", turn.Usage)
	}
}

func TestCompleteRejectsInvalidInputBeforeTransport(t *testing.T) {
	cases := []struct {
		name string
		edit func(*provider.Input)
	}{
		{"mode", func(in *provider.Input) { in.Credential.Mode = "unknown" }},
		{"cache policy", func(in *provider.Input) { in.Cache = "unknown" }},
		{"cache key length", func(in *provider.Input) { in.CacheKey = strings.Repeat("x", 65) }},
		{"cache header injection", func(in *provider.Input) { in.CacheKey = "cache\r\nX: y" }},
		{"missing account", func(in *provider.Input) { in.Credential.AccountID = "" }},
		{"header injection", func(in *provider.Input) { in.Credential.AccessToken = "synthetic\r\nX: y" }},
		{"invalid arguments", func(in *provider.Input) {
			in.Messages = []provider.Message{{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "c", Name: "f", Arguments: json.RawMessage(`[]`)}}}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := openai.New(&http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
				t.Error("invalid input reached transport")
				return nil, context.Canceled
			})})
			in := input(provider.OAuth)
			tc.edit(&in)
			if _, err := client.Complete(t.Context(), in, nil); err == nil {
				t.Fatal("invalid input accepted")
			}
		})
	}
}

func TestCompleteValidatesStreamBodyWhenContentTypeIsOmitted(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		ok   bool
	}{
		{"SSE", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\"}]}]}}\n\n", true},
		{"JSON", `{"error":"fixture-secret-echo"}`, false},
		{"HTML", `<html>fixture-secret-echo</html>`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header()["Content-Type"] = nil
				if _, err := io.WriteString(w, test.body); err != nil {
					t.Error(err)
				}
			})
			turn, err := client.Complete(t.Context(), input(provider.OAuth), nil)
			if test.ok {
				if err != nil || turn.Text != "done" {
					t.Fatalf("valid headerless SSE rejected: text=%q error=%v", turn.Text, err)
				}
			} else if err == nil || turn.Text != "" || strings.Contains(err.Error(), "fixture-secret-echo") {
				t.Fatalf("non-stream body became success or leaked: %+v %v", turn, err)
			}
		})
	}
}
