package provider_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/anthropic"
	"github.com/bivlabs/biv/core/internal/provider/openai"
)

type replayTransport func(*http.Request) (*http.Response, error)

func (f replayTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNextExplicitRequestReplaysOnlyThePublicWorkReply(t *testing.T) {
	for _, from := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		for _, to := range []provider.Name{provider.OpenAI, provider.Anthropic} {
			for _, reply := range []string{"", "the public reply"} {
				t.Run(fmt.Sprintf("%s-%s/%q", from, to, reply), func(t *testing.T) {
					calls := 0
					httpClient := &http.Client{Transport: replayTransport(func(r *http.Request) (*http.Response, error) {
						calls++
						data, err := io.ReadAll(r.Body)
						if err != nil {
							return nil, err
						}
						var records []string
						if calls == 1 {
							args := `{"public_answer":"` + reply + `","disposition":"private-metadata"}`
							if from == provider.OpenAI {
								quoted, _ := json.Marshal(args)
								records = []string{`{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","call_id":"private-id","name":"pp_work_disposition_v1","arguments":` + string(quoted) + `}]}}`}
							} else {
								records = []string{`{"type":"message_start","message":{}}`, `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"private-id","name":"pp_work_disposition_v1","input":` + args + `}}`, `{"type":"content_block_stop","index":0}`, `{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`, `{"type":"message_stop"}`}
							}
						} else {
							text := string(data)
							if strings.Contains(text, "private-") || strings.Contains(text, "pp_work_") || strings.Contains(text, "[engine result") ||
								reply != "" && strings.Count(text, reply) != 1 || reply == "" && strings.Contains(text, `"assistant"`) {
								t.Errorf("next explicit request changed the reply or replayed a private item: %s", text)
							}
							if to == provider.OpenAI {
								records = []string{`{"type":"response.completed","response":{"status":"completed"}}`}
							} else {
								records = []string{`{"type":"message_start","message":{}}`, `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`, `{"type":"message_stop"}`}
							}
						}
						h := http.Header{}
						h.Set("Content-Type", "text/event-stream")
						body := "data: " + strings.Join(records, "\n\ndata: ") + "\n\n"
						return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
					})}
					clients := map[provider.Name]provider.Backend{provider.OpenAI: openai.New(httpClient), provider.Anthropic: anthropic.New(httpClient)}
					in := provider.Input{Model: "fixture", MaxTokens: 99, Credential: provider.Credential{Mode: provider.APIKey, AccessToken: "fixture"}, WorkDisposition: true, Messages: []provider.Message{{Role: provider.User, Content: "First."}}}
					turn, err := clients[from].Complete(t.Context(), in, nil)
					if err != nil || calls != 1 || turn.Text != reply || turn.Native != nil || turn.WorkDisposition != nil || len(turn.ToolCalls)+len(turn.Hosted) != 0 {
						t.Fatalf("first reply %+v, calls=%d, err=%v", turn, calls, err)
					}
					in.WorkDisposition = false
					in.Messages = append(in.Messages, provider.Message{Role: provider.Assistant, Content: turn.Text, Native: turn.Native}, provider.Message{Role: provider.User, Content: "Next."})
					if _, err := clients[to].Complete(t.Context(), in, nil); err != nil || calls != 2 {
						t.Fatalf("next request: calls=%d err=%v", calls, err)
					}
				})
			}
		}
	}
}
