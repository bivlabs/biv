package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

func TestAuthLoginStartPrintsInertURLAndDetaches(t *testing.T) {
	var starts atomic.Int32
	h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/auth":
			sendJSON(t, w, `[{"provider":"openai","mode":"oauth","revision":0,"affected_active_work_count":0}]`)
		case "POST /v1/auth/logins":
			starts.Add(1)
			sendJSON(t, w, `{"login_id":"login1","provider":"openai","sequence":2,"state":"awaiting_authorization","authorization_url":"https://fixture.invalid/\u001b]52;hidden\u0007"}`)
		default:
			t.Errorf("detached login performed extra action: %s %s", r.Method, r.URL)
		}
	})
	output, err := h.run(bounded(t), "--management-capability-file", authDelivery(t, h.socket, "manage-fixture"),
		"auth", "login", "--provider", "openai", "--request-id", "login_1", "--expected-revision", "0", "--detach")
	if err != nil || starts.Load() != 1 || bytes.ContainsAny(output, "\x1b\x07") ||
		!bytes.Contains(output, []byte(`\u001b`)) || !bytes.Contains(output, []byte(`"state":"awaiting_authorization"`)) {
		t.Fatalf("login URL was executed or not safely serialized: %q %v", output, err)
	}
}

func TestAuthLoginReconnectUsesCursorWithoutStartingOrCancelling(t *testing.T) {
	h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/auth/logins/login1":
			sendJSON(t, w, `{"login_id":"login1","provider":"openai","sequence":2,"state":"awaiting_authorization"}`)
		case "GET /v1/auth/logins/login1/events":
			if r.URL.Query().Get("after") != "1" {
				t.Error("explicit reconnect cursor was replaced")
			}
			sendJSON(t, w, `{"sequence":3,"info":{"login_id":"login1","provider":"openai","sequence":3,"state":"completed"}}`+"\n")
		default:
			t.Errorf("reconnection changed transaction: %s %s", r.Method, r.URL)
		}
	})
	output, err := h.run(bounded(t), "--management-capability-file", authDelivery(t, h.socket, "manage-fixture"),
		"auth", "login", "--login-id", "login1", "--after", "1")
	if err != nil || !bytes.Contains(output, []byte(`"state":"completed"`)) {
		t.Fatalf("reconnected login did not observe completion: %s %v", output, err)
	}
}

func TestAuthChangeLookupReadsNoPrivateInputAndPrintsMetadataOnly(t *testing.T) {
	h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/auth/changes/key_1":
			sendJSON(t, w, `{"request_id":"key_1","operation":"set","snapshot":{"provider":"openai","mode":"api-key","revision":1},"provider_revocation":"not_performed","credential":{"access_token":"never-print-fixture"}}`)
		default:
			t.Errorf("receipt recovery mutated auth: %s %s", r.Method, r.URL)
		}
	})
	var out bytes.Buffer
	err := cli.Run(bounded(t), []string{"--core-socket", h.socket, "--management-capability-file",
		authDelivery(t, h.socket, "manage-fixture"), "auth", "change", "--request-id", "key_1"},
		cli.Streams{In: forbiddenPrivateReader{t}, Out: &out, Err: io.Discard})
	if err != nil || strings.Contains(out.String(), "never-print-fixture") || strings.Contains(out.String(), "credential") {
		t.Fatalf("lookup exposed credentials or read private input: %s %v", out.String(), err)
	}
}

func TestExplicitInvalidManagementDoesNotFallbackForAuthStatus(t *testing.T) {
	var calls atomic.Int32
	h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1) })
	_, err := h.run(bounded(t), "--capability-file", authDelivery(t, h.socket, "task-fixture"),
		"--management-capability-file", authDelivery(t, h.socket+".other", "manage-fixture"), "auth", "status")
	if err == nil || calls.Load() != 0 {
		t.Fatalf("invalid management status fell back: %v calls=%d", err, calls.Load())
	}
}

func TestAuthLoginRecoversOriginalReceiptAfterRevisionAdvances(t *testing.T) {
	for _, state := range []string{"revision", "active"} {
		t.Run(state, func(t *testing.T) {
			var starts atomic.Int32
			h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/auth":
					if state == "revision" {
						sendJSON(t, w, `[{"provider":"openai","mode":"oauth","revision":1,"affected_active_work_count":0}]`)
					} else {
						sendJSON(t, w, `[{"provider":"openai","mode":"oauth","revision":0,"affected_active_work_count":2}]`)
					}
				case "POST /v1/auth/logins":
					starts.Add(1)
					var input struct {
						RequestID string `json:"request_id"`
						Revision  uint64 `json:"expected_auth_revision"`
					}
					if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.RequestID != "original-request" || input.Revision != 0 {
						t.Error("recovery did not preserve the original request")
					}
					sendJSON(t, w, `{"login_id":"original-login","provider":"openai","sequence":4,"state":"completed"}`)
				default:
					t.Errorf("recovery touched %s %s", r.Method, r.URL)
				}
			})
			output, err := h.run(bounded(t), "--management-capability-file", authDelivery(t, h.socket, "manage-fixture"),
				"auth", "login", "--provider", "openai", "--request-id", "original-request", "--expected-revision", "0", "--detach")
			if err != nil || starts.Load() != 1 || !bytes.Contains(output, []byte(`"login_id":"original-login"`)) {
				t.Fatalf("original login receipt was hidden: calls=%d output=%s err=%v", starts.Load(), output, err)
			}
		})
	}
}
