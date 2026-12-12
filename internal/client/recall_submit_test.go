package client

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestSubmitSelectsBoundedRelevantRecallAndPreservesExplicitQuery(t *testing.T) {
	for _, scenario := range []string{"derived", "explicit", "disabled"} {
		t.Run(scenario, func(t *testing.T) {
			var admitted protocol.Request
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/runs" {
					t.Errorf("unexpected recall side request: %s %s", r.Method, r.URL.Path)
				}
				if err := json.NewDecoder(r.Body).Decode(&admitted); err != nil {
					t.Error(err)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "run", "session_id": "session", "state": "running", "sequence": 1, "request": admitted})
			}))
			defer server.Close()
			transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
			}}
			defer transport.CloseIdleConnections()
			c := &Client{http: &http.Client{Transport: transport}}
			input := protocol.Request{RequestID: "recall", Provider: "openai", Auth: "oauth", Model: "fixture",
				Workspace: "/work", Mode: "plan", Prompt: strings.Repeat("\uacb0\uc815 ", 1000),
				MaxTurns: 2, MaxTokens: 512, Timeout: 30, MemoryScope: "workspace"}
			if scenario == "explicit" {
				input.MemoryQuery = "Cedar output decision"
			}
			if scenario == "disabled" {
				input.MemoryScope = ""
			}
			if _, err := c.Submit(t.Context(), input); err != nil {
				t.Fatal(err)
			}
			if admitted.MemoryScope != input.MemoryScope || !utf8.ValidString(admitted.MemoryQuery) || len(admitted.MemoryQuery) > 4096 {
				t.Fatalf("recall changed scope or exceeded byte bounds: %+v", admitted)
			}
			switch scenario {
			case "derived":
				if admitted.MemoryQuery == "" || !strings.HasPrefix(input.Prompt, admitted.MemoryQuery) {
					t.Fatal("recall did not use this task")
				}
			case "explicit", "disabled":
				if admitted.MemoryQuery != input.MemoryQuery {
					t.Fatal("explicit or disabled recall was replaced")
				}
			}
		})
	}
}
