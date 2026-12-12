package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
)

func TestCountTokensIncludesExactCurrentInputAndTools(t *testing.T) {
	in := input(provider.APIKey)
	in.WorkDisposition = true
	native := json.RawMessage(`{"type":"compaction","encrypted_content":"opaque","native_future":7}`)
	in.Messages = []provider.Message{
		{Role: provider.Assistant, Native: &provider.NativeState{Provider: provider.OpenAI, Blocks: []json.RawMessage{native}}},
		{Role: provider.User, Content: "new task"},
		{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "c", Name: "read", Arguments: json.RawMessage(`{"path":"a"}`)}}},
		{Role: provider.ToolRole, ToolCallID: "c", Content: "latest tool result"},
	}
	in.Tools = []provider.Tool{{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`)}}
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model        string            `json:"model"`
			Instructions string            `json:"instructions"`
			Input        []json.RawMessage `json:"input"`
			Tools        []struct {
				Name       string          `json:"name"`
				Parameters json.RawMessage `json:"parameters"`
			} `json:"tools"`
			Truncation string `json:"truncation"`
			Stream     *bool  `json:"stream"`
			MaxTokens  *int   `json:"max_output_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path != "/v1/responses/input_tokens" || r.Host != "api.openai.com" ||
			r.Header.Get("Authorization") != "Bearer synthetic-access" || r.Header.Get("ChatGPT-Account-Id") != "" ||
			body.Model != in.Model || body.Instructions != in.System || body.Truncation != "disabled" ||
			body.Stream != nil || body.MaxTokens != nil || len(body.Input) != 4 || len(body.Tools) != 2 || body.Tools[0].Name != "read" ||
			body.Tools[1].Name != provider.WorkDispositionName || !strings.Contains(string(body.Tools[1].Parameters), `"public_answer"`) {
			t.Error("incorrect counting route or model context")
			return
		}
		if string(body.Input[0]) != string(native) ||
			!strings.Contains(string(body.Input[3]), `"output":"latest tool result"`) {
			t.Error("counting omitted native state or the newest tool result")
		}
		if _, err := fmt.Fprint(w, `{"object":"response.input_tokens","input_tokens":0}`); err != nil {
			t.Error(err)
		}
	})
	count, err := client.CountTokens(t.Context(), in)
	if err != nil || count.InputTokens != 0 || count.Kind != provider.ProviderCount || count.Source != "openai.responses.input_tokens" {
		t.Fatalf("measured zero count lost: %+v %v", count, err)
	}
}

func TestCountTokensCancellationClosesTheResponse(t *testing.T) {
	started := make(chan struct{})
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
			return
		}
		close(started)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := client.CountTokens(ctx, input(provider.APIKey)); done <- err }()
	select {
	case <-started:
		cancel()
	case <-ctx.Done():
		t.Fatal("count request did not start")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("count cancellation lost: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("count did not stop")
	}
}

func TestCountTokensRejectsUnavailableOrMalformedCounts(t *testing.T) {
	t.Run("OAuth does not use API billing", func(t *testing.T) {
		client := wireClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unsupported OAuth count reached the network") })
		if _, err := client.CountTokens(t.Context(), input(provider.OAuth)); !errors.Is(err, provider.ErrTokenCounting) {
			t.Fatalf("OAuth silently changed counting route: %v", err)
		}
	})
	for _, value := range []string{`null`, `-1`, `1.5`, `"5"`, `9223372036854775808`} {
		t.Run(value, func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
				if _, err := fmt.Fprintf(w, `{"object":"response.input_tokens","input_tokens":%s}`, value); err != nil {
					t.Error(err)
				}
			})
			if _, err := client.CountTokens(t.Context(), input(provider.APIKey)); !errors.Is(err, openai.ErrProtocol) {
				t.Fatalf("invalid count accepted: %v", err)
			}
		})
	}
}
