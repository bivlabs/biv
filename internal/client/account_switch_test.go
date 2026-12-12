package client

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestSubmitStartsANewSessionWhenTheSessionBelongsToAnotherAccount(t *testing.T) {
	for _, scenario := range []struct {
		name, session, code string
		posts               int
		memory              protocol.MemoryMode
	}{
		{"account changed", "old", "binding_mismatch", 2, ""},
		{"other conflict", "old", "request_conflict", 1, ""},
		{"new session refused", "", "binding_mismatch", 1, ""},
		{"memory off stays off", "old", "binding_mismatch", 2, protocol.MemoryModeOff},
		{"recall only stays read only", "old", "binding_mismatch", 2, protocol.MemoryModeRecallOnly},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var mu sync.Mutex
			var posts []protocol.Request
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/memory/controls" {
					if r.Method != http.MethodGet || r.URL.Query().Get("session_id") != "old" || r.URL.Query().Get("workspace") != "/work" {
						t.Errorf("wrong policy lookup: %s %s", r.Method, r.URL)
					}
					mode := scenario.memory
					if mode == "" {
						mode = protocol.MemoryModeOn
					}
					json.NewEncoder(w).Encode(map[string]any{"workspace": "/work", "session_id": "old", "mode": mode,
						"memory_scope": "", "revision": 3, "observed": "recorded", "time": "2026-11-24T06:00:00Z"})
					return
				}
				var got protocol.Request
				if r.Method != http.MethodPost || r.URL.Path != "/v1/runs" || json.NewDecoder(r.Body).Decode(&got) != nil {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				mu.Lock()
				posts = append(posts, got)
				mu.Unlock()
				if got.SessionID != "" || scenario.session == "" {
					w.WriteHeader(http.StatusConflict)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "refused", "code": scenario.code})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "new-run", "session_id": "new-run", "state": "running",
					"sequence": 1, "request": got})
			}))
			defer server.Close()
			transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
			}}
			defer transport.CloseIdleConnections()
			c := &Client{http: &http.Client{Transport: transport}}
			input := protocol.Request{RequestID: "switch", SessionID: scenario.session, Provider: "openai", Auth: "oauth",
				Model: "fixture", Workspace: "/work", Mode: "plan", Prompt: "continue", MaxTurns: 2, MaxTokens: 512,
				Timeout: 30, Compact: scenario.session != ""}
			run, err := c.Submit(t.Context(), input)
			mu.Lock()
			defer mu.Unlock()
			if len(posts) != scenario.posts {
				t.Fatalf("engine saw %d submissions, want %d (error: %v)", len(posts), scenario.posts, err)
			}
			if scenario.posts == 1 {
				var refused *HTTPError
				if !errors.As(err, &refused) || refused.Code != scenario.code {
					t.Fatalf("refusal was not returned as is: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			first, second := posts[0], posts[1]
			if first.SessionID != "old" || !first.Compact || second.SessionID != "" || second.Compact {
				t.Fatalf("resubmission kept the old session: first %+v second %+v", first, second)
			}
			if second.MemoryMode != scenario.memory {
				t.Fatalf("account change lost memory policy: got %q, want %q", second.MemoryMode, scenario.memory)
			}
			second.SessionID, second.Compact = first.SessionID, first.Compact
			second.MemoryMode = first.MemoryMode
			if !reflect.DeepEqual(first, second) || run.ID != "new-run" {
				t.Fatalf("resubmission changed the request or the run: %+v %+v %s", first, second, run.ID)
			}
		})
	}
}
