package anthropic_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCompleteRejectsIncompleteOrInvalidStreams(t *testing.T) {
	tool := `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"read","input":{}}}`
	for _, test := range []struct {
		name    string
		records []string
		want    error
	}{
		{"empty EOF", nil, provider.ErrIncompleteStream},
		{"EOF after text", []string{start, textStart, textDelta}, provider.ErrIncompleteStream},
		{"EOF after stop reason", []string{start, end}, provider.ErrIncompleteStream},
		{"stop without start", []string{stop}, provider.ErrIncompleteStream},
		{"stop without reason", []string{start, stop}, provider.ErrIncompleteStream},
		{"open block at stop", []string{start, tool, stop}, provider.ErrIncompleteStream},
		{"truncated output", []string{start, `{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`, stop}, provider.ErrOutputLimit},
		{"paused turn", []string{start, `{"type":"message_delta","delta":{"stop_reason":"pause_turn"}}`, stop}, provider.ErrIncompleteStream},
		{"stream auth error", []string{start, `{"type":"error","error":{"type":"authentication_error","message":"fixture-secret"}}`}, provider.ErrAuthentication},
		{"stream overload", []string{start, `{"type":"error","error":{"type":"overloaded_error","message":"fixture-secret"}}`}, nil},
		{"broken JSON", []string{`{"type":`}, nil},
		{"duplicate start", []string{start, start, end, stop}, nil},
		{"negative start usage", []string{`{"type":"message_start","message":{"usage":{"input_tokens":-1}}}`, end, stop}, nil},
		{"negative delta usage", []string{start, `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"cache_creation_input_tokens":-1}}`, stop}, nil},
		{"missing block index", []string{start, `{"type":"content_block_start","content_block":{"type":"text","text":""}}`}, nil},
		{"delta without block", []string{start, textDelta, end, stop}, nil},
		{"delta after closed block", []string{start, textStart, blockStop, textDelta, end, stop}, nil},
		{"duplicate block index", []string{start, textStart, blockStop, textStart}, nil},
		{"negative block index", []string{start, `{"type":"content_block_delta","index":-1,"delta":{"type":"text_delta","text":"x"}}`}, nil},
		{"wrong delta kind", []string{start, tool, textDelta}, nil},
		{"truncated tool JSON", []string{start, tool, `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"x\":"}}`, blockStop}, nil},
		{"tool call cut at the output limit", []string{start, tool, `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"x\":"}}`, blockStop, `{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`, stop}, provider.ErrOutputLimit},
		{"thinking cut at the output limit", []string{start, `{"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`, blockStop, `{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`, stop}, provider.ErrOutputLimit},
		{"cut tool call with inconsistent stop reason", []string{start, tool, `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"x\":"}}`, blockStop, end, stop}, nil},
		{"array tool JSON", []string{start, tool, `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"[]"}}`, blockStop}, nil},
		{"missing tool identity", []string{start, `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","input":{}}}`}, nil},
		{"tool stop without tool", []string{start, `{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`, stop}, nil},
		{"unsupported history block", []string{start, `{"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for _, record := range test.records {
					if _, err := fmt.Fprintf(w, "data: %s\n\n", record); err != nil {
						t.Error(err)
						return
					}
				}
			})
			turn, err := client.Complete(context.Background(), input(provider.APIKey), nil)
			if err == nil || (test.want != nil && !errors.Is(err, test.want)) {
				t.Fatalf("expected stream failure %v; got %v", test.want, err)
			}
			if turn.Text != "" || len(turn.ToolCalls) != 0 || turn.Usage.Known ||
				strings.Contains(err.Error(), "fixture-secret") {
				t.Fatal("failure exposed a partial successful turn or raw provider error")
			}
		})
	}
}

func TestMalformedArgumentsInCompletedCallCanBeReplayed(t *testing.T) {
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		var body capturedRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if len(body.Messages) == 1 {
			events(t, w, start,
				`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"c","name":"f","input":{}}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"x\":"}}`,
				blockStop, `{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`, stop)
			return
		}
		if len(body.Messages) != 3 || len(body.Messages[1].Content) != 1 || len(body.Messages[2].Content) != 1 {
			t.Errorf("retry history: %+v", body.Messages)
		} else {
			call, result := body.Messages[1].Content[0], body.Messages[2].Content[0]
			if call.ID != "c" || call.Name != "f" || string(call.Input) != "{}" || result.ToolUseID != "c" ||
				!result.IsError || result.Content == nil || *result.Content != "bad JSON" {
				t.Errorf("replayed call/result: %+v / %+v", call, result)
			}
		}
		events(t, w, start, textStart, textDelta, blockStop, end, stop)
	})
	in := input(provider.APIKey)
	turn, err := client.Complete(t.Context(), in, nil)
	if err != nil || len(turn.ToolCalls) != 1 || turn.ToolCalls[0].MalformedArguments == nil || *turn.ToolCalls[0].MalformedArguments != `{"x":` {
		t.Fatalf("malformed call: %+v, %v", turn, err)
	}
	in.Messages = append(in.Messages, provider.Message{Role: provider.Assistant, ToolCalls: turn.ToolCalls, Native: turn.Native},
		provider.Message{Role: provider.ToolRole, ToolCallID: "c", Content: "bad JSON", IsError: true})
	if _, err := client.Complete(t.Context(), in, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteReturnsAtMessageStopWithoutWaitingForEOF(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		events(t, w, start, textStart, textDelta, blockStop, end, stop)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	turn, err := client.Complete(ctx, input(provider.APIKey), nil)
	if err != nil || turn.Text != "Hello" {
		t.Fatalf("message_stop did not terminate the stream: %+v, %v", turn, err)
	}
}

func TestCompleteCancellationInterruptsBlockedStream(t *testing.T) {
	ready := make(chan struct{})
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		events(t, w, start)
		w.(http.Flusher).Flush()
		close(ready)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := client.Complete(ctx, input(provider.APIKey), nil)
		result <- err
	}()
	select {
	case <-ready:
		cancel()
	case <-ctx.Done():
		t.Fatal("request never reached the stream")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not interrupt the body read")
	}
}

func TestCompletePropagatesCallbackFailure(t *testing.T) {
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		events(t, w, start, textStart, textDelta)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	want := errors.New("event storage failed")
	turn, err := client.Complete(context.Background(), input(provider.APIKey), func(string) error { return want })
	if !errors.Is(err, want) || turn.Text != "" {
		t.Fatalf("callback failure became success: %+v, %v", turn, err)
	}
}

func TestCompleteRejectsBadInputBeforeHTTP(t *testing.T) {
	client := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("invalid input reached the network")
		w.WriteHeader(500)
	})
	for _, test := range []struct {
		name string
		edit func(*provider.Input)
		want error
	}{
		{"missing credential", func(in *provider.Input) { in.Credential.AccessToken = "" }, provider.ErrCredentials},
		{"unknown billing mode", func(in *provider.Input) { in.Credential.Mode = "automatic" }, provider.ErrInvalidInput},
		{"missing model", func(in *provider.Input) { in.Model = "" }, provider.ErrInvalidInput},
		{"missing messages", func(in *provider.Input) { in.Messages = nil }, provider.ErrInvalidInput},
		{"negative limit", func(in *provider.Input) { in.MaxTokens = -1 }, provider.ErrInvalidInput},
		{"unresolved model maximum", func(in *provider.Input) { in.MaxTokens = 0 }, provider.ErrInvalidInput},
		{"unknown cache policy", func(in *provider.Input) { in.Cache = "unknown" }, provider.ErrInvalidInput},
		{"unknown role", func(in *provider.Input) { in.Messages[0].Role = "system" }, provider.ErrInvalidInput},
		{"missing tool result ID", func(in *provider.Input) { in.Messages[0].Role = provider.ToolRole }, provider.ErrInvalidInput},
	} {
		t.Run(test.name, func(t *testing.T) {
			in := input(provider.APIKey)
			test.edit(&in)
			_, err := client.Complete(context.Background(), in, nil)
			if !errors.Is(err, test.want) {
				t.Fatalf("expected %v, got %v", test.want, err)
			}
		})
	}
}
