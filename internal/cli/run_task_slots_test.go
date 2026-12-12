package cli_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

const runTaskSlotsDoc = `{"slots":[` +
	`{"name":"plan","primary":{"provider":"anthropic","auth":"oauth","model":"claude-opus-5-5"},"switch_at_percent":0,"stop_at_percent":0},` +
	`{"name":"work","primary":{"provider":"openai","auth":"oauth","model":"gpt-6.2-sol"},"switch_at_percent":0,"stop_at_percent":0},` +
	`{"name":"frontend","primary":{"provider":"anthropic","auth":"oauth","model":"claude-sonnet-5-5"},"switch_at_percent":0,"stop_at_percent":0},` +
	`{"name":"consult","primary":{"provider":"anthropic","auth":"oauth","model":"claude-fable-5-2"},"switch_at_percent":0,"stop_at_percent":0}]}`

func TestUnifiedWorkListsTheModelSlotsItsChildrenMayName(t *testing.T) {
	for _, tc := range []struct {
		name   string
		flags  []string
		status int
		want   map[string]int
		reads  int32
	}{
		{"delegating", nil, http.StatusOK, map[string]int{"work": 0, "frontend": 0}, 1},
		{"no children", []string{"--max-tasks=0"}, http.StatusOK, nil, 0},
		{"slots unread", nil, http.StatusInternalServerError, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received := make(chan protocol.Request, 1)
			var reads atomic.Int32
			h := newHarnessAnswering(t, []string{"/v1/models/slots"}, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/models/slots":
					reads.Add(1)
					if tc.status != http.StatusOK {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(tc.status)
						_, _ = w.Write([]byte(`{"error":{"code":"internal","message":"roster unreadable"}}`))
						return
					}
					sendJSON(t, w, runTaskSlotsDoc)
				case "POST /v1/runs":
					var req protocol.Request
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
					}
					received <- req
					if err := json.NewEncoder(w).Encode(map[string]any{"id": "direct", "session_id": "direct", "state": "running", "sequence": 1, "request": req}); err != nil {
						t.Error(err)
					}
				default:
					t.Errorf("unexpected operation: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			})
			var errOut bytes.Buffer
			args := append([]string{"--core-socket", h.socket, "run", "--model-slot", "work", "--prompt", "Add a settings page.",
				"--workspace", t.TempDir(), "--request-id", "direct", "--retries=0", "--research=false", "--detach"}, tc.flags...)
			if err := cli.Run(bounded(t), args, cli.Streams{In: bytes.NewBufferString(""), Out: &bytes.Buffer{}, Err: &errOut}); err != nil {
				t.Fatal(err)
			}
			req := <-received
			guided := strings.Contains(req.Instructions, protocol.RunTaskSlotInstructions([]string{"work", "frontend"}))
			if !maps.Equal(req.TaskModelSlots, tc.want) || guided != (tc.want != nil) || reads.Load() != tc.reads {
				t.Fatalf("slots %v guidance %v reads %d", req.TaskModelSlots, guided, reads.Load())
			}
			if unread := tc.status != http.StatusOK; strings.Contains(errOut.String(), "HTTP 500") != unread {
				t.Fatalf("stderr %q", errOut.String())
			}
		})
	}
}
