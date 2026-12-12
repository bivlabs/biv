package cli_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestACommandLineRunIsGuardedAndUnattended(t *testing.T) {
	for _, tc := range []struct {
		name       string
		flags      []string
		policy     string
		unattended bool
	}{
		{"guarded by default", nil, "guarded", true},
		{"explicit ask", []string{"--approval-policy=ask"}, "ask", false},
		{"explicit granted", []string{"--approval-policy=granted"}, "granted", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received := make(chan protocol.Request, 1)
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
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
			args := append([]string{"run", "--model-slot", "work", "--prompt", "Add a settings page.", "--workspace", t.TempDir(),
				"--request-id", "direct", "--retries=0", "--research=false", "--detach"}, tc.flags...)
			if _, err := h.run(bounded(t), args...); err != nil {
				t.Fatal(err)
			}
			if req := <-received; req.ApprovalPolicy != tc.policy || req.Unattended != tc.unattended {
				t.Fatalf("policy %q, unattended %v", req.ApprovalPolicy, req.Unattended)
			}
		})
	}
}
