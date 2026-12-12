package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
)

func TestCompleteRejectsFailedOrIncompleteStreams(t *testing.T) {
	cases := []struct {
		name   string
		events []string
		want   error
	}{
		{"EOF", nil, provider.ErrIncompleteStream},
		{"DONE is not completion", []string{"[DONE]"}, provider.ErrIncompleteStream},
		{"malformed", []string{`{"type":`}, openai.ErrProtocol},
		{"error", []string{`{"type":"error","message":"synthetic-secret-echo"}`}, openai.ErrResponseFailed},
		{"failed", []string{`{"type":"response.failed","response":{"error":{"message":"synthetic-secret-echo"}}}`}, openai.ErrResponseFailed},
		{"failed over the window", []string{`{"type":"response.failed","response":{"error":{"code":"context_length_exceeded","message":"synthetic-secret-echo"}}}`}, provider.ErrContextOverflow},
		{"error over the window", []string{`{"type":"error","code":"context_length_exceeded","message":"synthetic-secret-echo"}`}, provider.ErrContextOverflow},
		{"incomplete", []string{`{"type":"response.incomplete","response":{"status":"incomplete"}}`}, provider.ErrIncompleteStream},
		{"cancelled status", []string{`{"type":"response.completed","response":{"status":"cancelled"}}`}, provider.ErrIncompleteStream},
		{"missing response", []string{`{"type":"response.completed"}`}, openai.ErrProtocol},
		{"non-object arguments", []string{`{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","call_id":"c","name":"f","arguments":"[]"}]}}`}, openai.ErrProtocol},
		{"missing arguments", []string{`{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","call_id":"c","name":"f"}]}}`}, openai.ErrProtocol},
		{"missing call ID", []string{`{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","name":"f","arguments":"{}"}]}}`}, openai.ErrProtocol},
		{"duplicate calls", []string{`{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","call_id":"c","name":"f","arguments":"{}"},{"type":"function_call","call_id":"c","name":"g","arguments":"{}"}]}}`}, openai.ErrProtocol},
		{"incomplete tool", []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"fc","type":"function_call","call_id":"c","name":"f","arguments":""}}`,
			`{"type":"response.completed","response":{"status":"completed"}}`,
		}, provider.ErrIncompleteStream},
		{"discarded tool", []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"fc","type":"function_call","call_id":"c","name":"f","arguments":""}}`,
			emptyComplete,
		}, provider.ErrIncompleteStream},
		{"conflicting text", []string{
			`{"type":"response.output_text.delta","output_index":0,"content_index":0,"item_id":"msg","delta":"first"}`,
			`{"type":"response.completed","response":{"status":"completed","output":[{"id":"msg","type":"message","content":[{"type":"output_text","text":"other"}]}]}}`,
		}, openai.ErrProtocol},
		{"partial usage", []string{`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":1}}}`}, openai.ErrProtocol},
		{"negative usage", []string{`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":1,"output_tokens":-1}}}`}, openai.ErrProtocol},
		{"overlapping cache usage", []string{`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":10,"output_tokens":1,"input_tokens_details":{"cached_tokens":6,"cache_write_tokens":5}}}}`}, openai.ErrProtocol},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) { sendEvents(t, w, tc.events...) })
			turn, err := client.Complete(t.Context(), input(provider.APIKey), nil)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if turn.Text != "" || len(turn.ToolCalls) != 0 || strings.Contains(err.Error(), "synthetic-secret-echo") {
				t.Fatalf("failed turn leaked output or error body: %+v %v", turn, err)
			}
		})
	}
}

func TestMalformedArgumentsInCompletedCallCanBeReplayed(t *testing.T) {
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Input []map[string]json.RawMessage }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if len(body.Input) == 1 {
			sendEvents(t, w,
				`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc","call_id":"c","name":"f"}}`,
				`{"type":"response.function_call_arguments.done","output_index":0,"arguments":"{}{}"}`,
				`{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","id":"fc","call_id":"c","name":"f","arguments":"{}{}"}]}}`)
			return
		}
		if len(body.Input) != 3 || string(body.Input[1]["arguments"]) != `"{}"` || string(body.Input[1]["id"]) != `"fc"` ||
			string(body.Input[1]["call_id"]) != `"c"` || string(body.Input[2]["call_id"]) != `"c"` || string(body.Input[2]["output"]) != `"bad JSON"` {
			t.Errorf("retry history: %s", body.Input)
		}
		sendEvents(t, w, emptyComplete)
	})
	in := input(provider.APIKey)
	turn, err := client.Complete(t.Context(), in, nil)
	if err != nil || len(turn.ToolCalls) != 1 || turn.ToolCalls[0].MalformedArguments == nil || *turn.ToolCalls[0].MalformedArguments != "{}{}" {
		t.Fatalf("malformed call: %+v, %v", turn, err)
	}
	in.Messages = append(in.Messages, provider.Message{Role: provider.Assistant, ToolCalls: turn.ToolCalls, Native: turn.Native},
		provider.Message{Role: provider.ToolRole, ToolCallID: "c", Content: "bad JSON", IsError: true})
	if _, err := client.Complete(t.Context(), in, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteAcceptsFinalItemsWithoutDuplicatingTextOrCalls(t *testing.T) {
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		sendEvents(t, w,
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"msg","type":"message","content":[{"type":"refusal","refusal":"No."}]}}`,
			`{"type":"response.output_item.done","output_index":1,"item":{"id":"fc","type":"function_call","call_id":"c","name":"f","arguments":"{}"}}`,
			`{"type":"response.completed","response":{"status":"completed","output":[{"id":"msg","type":"message","content":[{"type":"refusal","refusal":"No."}]},{"id":"fc","type":"function_call","call_id":"c","name":"f","arguments":"{}"}],"usage":{"input_tokens":0,"output_tokens":0}}}`,
		)
	})
	var chunks []string
	turn, err := client.Complete(t.Context(), input(provider.APIKey), func(s string) error {
		chunks = append(chunks, s)
		return nil
	})
	if err != nil || turn.Text != "No." || len(chunks) != 1 || len(turn.ToolCalls) != 1 || !turn.Usage.Known {
		t.Fatalf("turn=%+v chunks=%q error=%v", turn, chunks, err)
	}
}

func TestCompleteCancellationStopsBlockedStream(t *testing.T) {
	started := make(chan struct{})
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
		}
		close(started)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.Complete(ctx, input(provider.APIKey), nil)
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("request never started")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}

func TestCompletePreservesConsumerError(t *testing.T) {
	rejected := errors.New("consumer stopped")
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		sendEvents(t, w, `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"text"}`, emptyComplete)
	})
	_, err := client.Complete(t.Context(), input(provider.APIKey), func(string) error { return rejected })
	if !errors.Is(err, rejected) {
		t.Fatalf("consumer error lost: %v", err)
	}
}

func TestCompleteHTTPFailuresDoNotFallbackOrExposeBodies(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusTemporaryRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var requests int
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.Host != "chatgpt.com" || requests > 1 {
					t.Error("request was retried or changed billing mode")
				}
				w.Header().Set("Location", "https://api.openai.com/v1/responses?echo=synthetic-secret-echo")
				w.WriteHeader(status)
				if _, err := io.WriteString(w, "synthetic-secret-echo"); err != nil {
					t.Error(err)
				}
			})
			_, err := client.Complete(t.Context(), input(provider.OAuth), nil)
			var httpErr *provider.HTTPError
			if !errors.As(err, &httpErr) || httpErr.Status != status || strings.Contains(err.Error(), "synthetic-secret-echo") {
				t.Fatalf("unsafe or missing HTTP error: %v", err)
			}
			if status == http.StatusUnauthorized && !errors.Is(err, provider.ErrAuthentication) {
				t.Fatal("401 must classify as authentication failure")
			}
		})
	}
}
