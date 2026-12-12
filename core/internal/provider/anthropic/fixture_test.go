package anthropic_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/anthropic"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fixture(t *testing.T, handler http.HandlerFunc) *anthropic.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := server.Client().Transport
	return anthropic.New(&http.Client{
		Timeout: 5 * time.Second,
		Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			valid := r.URL.Scheme == "https" && r.URL.Host == "api.anthropic.com" &&
				(r.URL.Path == "/v1/messages" || r.URL.Path == "/v1/messages/count_tokens" || strings.HasPrefix(r.URL.Path, "/v1/models/"))
			if !valid {
				return nil, fmt.Errorf("unexpected destination")
			}
			var body []byte
			if r.Body != nil {
				var err error
				if body, err = io.ReadAll(r.Body); err != nil {
					return nil, err
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
			}
			beta := r.Header.Get("Anthropic-Beta")
			if strings.HasPrefix(r.Header.Get("User-Agent"), "claude-cli") || r.Header.Get("X-App") != "" ||
				r.Header.Get("Anthropic-Dangerous-Direct-Browser-Access") != "" || r.Header.Get("Authorization") != "" ||
				strings.Contains(beta, "claude-code") || strings.Contains(beta, "oauth") || r.URL.Query().Has("beta") ||
				bytes.Contains(body, []byte("You are Claude Code")) {
				t.Errorf("an Anthropic request carried the Claude Code identity: %v %s", r.Header, r.URL)
				return nil, fmt.Errorf("claude code identity on the wire")
			}
			copy := r.Clone(r.Context())
			copy.URL.Scheme, copy.URL.Host = target.Scheme, target.Host
			return transport.RoundTrip(copy)
		}),
	})
}

func events(t *testing.T, w http.ResponseWriter, records ...string) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	for _, data := range records {
		var event struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			t.Error(err)
			return
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, data); err != nil {
			t.Error(err)
			return
		}
	}
}

func input(mode provider.AuthMode) provider.Input {
	return provider.Input{
		Model: "claude-sonnet-4-6", MaxTokens: 100,
		Credential: provider.Credential{Mode: mode, AccessToken: "fixture-access"},
		Messages:   []provider.Message{{Role: provider.User, Content: "Hello"}},
	}
}

const (
	start     = `{"type":"message_start","message":{"usage":{"input_tokens":11,"output_tokens":1,"cache_read_input_tokens":7,"cache_creation_input_tokens":3}}}`
	textStart = `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`
	textDelta = `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`
	blockStop = `{"type":"content_block_stop","index":0}`
	end       = `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`
	stop      = `{"type":"message_stop"}`
)
