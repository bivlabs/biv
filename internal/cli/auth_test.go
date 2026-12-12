package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/client"
)

func authDelivery(t *testing.T, socket, token string) string {
	t.Helper()
	data, err := json.Marshal(struct {
		Version int    `json:"version"`
		Socket  string `json:"socket"`
		Token   string `json:"token"`
	}{1, socket, token})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "delivery.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

type impactWriter struct{ shown atomic.Bool }

func (w *impactWriter) Write(data []byte) (int, error) {
	if bytes.Contains(data, []byte("affected active work: 0")) {
		w.shown.Store(true)
	}
	return len(data), nil
}

func TestAuthKeyStdinUsesManagementOnlyAfterImpact(t *testing.T) {
	var impact impactWriter
	var writes atomic.Int32
	h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer manage-fixture" {
			t.Error("auth action did not use explicit management delivery")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/auth":
			sendJSON(t, w, `[{"provider":"openai","mode":"api-key","revision":0,"auth_state":"not_configured","affected_active_work_count":0}]`)
		case "POST /v1/auth":
			writes.Add(1)
			if !impact.shown.Load() {
				t.Error("key sent before impact was shown")
			}
			var input struct {
				RequestID  string  `json:"request_id"`
				Revision   *uint64 `json:"expected_auth_revision"`
				Credential struct {
					Token string `json:"access_token"`
				} `json:"credential"`
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil ||
				input.RequestID != "key_1" || input.Revision == nil || *input.Revision != 0 ||
				input.Credential.Token != "private-stdin-fixture" {
				t.Error("private stdin wire contract differs")
			}
			sendJSON(t, w, `{"request_id":"key_1","operation":"set","snapshot":{"provider":"openai","mode":"api-key","revision":1,"configured":true,"auth_state":"unverified"},"provider_revocation":"not_performed"}`)
		default:
			t.Errorf("auth command touched unexpected route: %s %s", r.Method, r.URL)
		}
	})
	var out bytes.Buffer
	err := cli.Run(bounded(t), []string{"--core-socket", h.socket, "--management-capability-file",
		authDelivery(t, h.socket, "manage-fixture"), "auth", "set-key", "--provider", "openai",
		"--request-id", "key_1", "--expected-revision", "0", "--stdin"}, cli.Streams{
		In: strings.NewReader("private-stdin-fixture\n"), Out: &out, Err: &impact,
	})
	if err != nil || writes.Load() != 1 || strings.Contains(out.String(), "private-stdin-fixture") ||
		!strings.Contains(out.String(), `"revision":1`) {
		t.Fatalf("private key command: writes=%d output=%s err=%v", writes.Load(), out.String(), err)
	}
}

func TestConfiguredManagementNeverElevatesOrdinaryTaskRequests(t *testing.T) {
	for _, delivery := range []string{"valid", "missing"} {
		t.Run(delivery, func(t *testing.T) {
			var calls atomic.Int32
			h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/v1/runs" || r.Header.Get("Authorization") != "Bearer task-fixture" {
					t.Errorf("ordinary task elevated or negotiated auth: %s %s", r.Method, r.URL)
				}
				sendJSON(t, w, `[]`)
			})
			path := filepath.Join(t.TempDir(), "missing")
			if delivery == "valid" {
				path = authDelivery(t, h.socket, "manage-fixture")
			}
			_, err := h.run(bounded(t), "--capability-file", authDelivery(t, h.socket, "task-fixture"),
				"--management-capability-file", path, "status")
			if err != nil || calls.Load() != 1 {
				t.Fatalf("unused management file affected task: %v", err)
			}
		})
	}
}

func TestAuthLogoutWithActiveWorkNeverCancelsOrDeletes(t *testing.T) {
	var writes atomic.Int32
	h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth":
			sendJSON(t, w, `[{"provider":"openai","mode":"oauth","revision":3,"affected_active_work_count":2}]`)
		default:
			writes.Add(1)
		}
	})
	var out, impact bytes.Buffer
	err := cli.Run(bounded(t), []string{"--core-socket", h.socket, "--management-capability-file",
		authDelivery(t, h.socket, "manage-fixture"), "auth", "logout", "--provider", "openai", "--mode", "oauth",
		"--request-id", "logout_1", "--expected-revision", "3"}, cli.Streams{In: strings.NewReader(""), Out: &out, Err: &impact})
	var failure *client.HTTPError
	if !errors.As(err, &failure) || failure.Code != "auth_in_use" || writes.Load() != 0 ||
		!strings.Contains(impact.String(), "affected active work: 2") {
		t.Fatalf("active work was not preserved: %v writes=%d impact=%s", err, writes.Load(), impact.String())
	}
}

func TestMalformedAuthFlagsDoNotReadPrivateStdinOrContactRuntime(t *testing.T) {
	for _, args := range [][]string{
		{"auth", "set-key", "--provider", "openai", "--request-id", "key_1", "--stdin"},
		{"auth", "set-key", "--provider", "openai", "--request-id", "key_1", "--expected-revision", "0"},
		{"auth", "set-key", "--key", "PRIVATE_ARG"},
		{"auth", "logout", "--provider", "openai", "--expected-revision", "0"},
		{"auth", "login", "--login-id", "login1", "--provider", "openai"},
		{"auth", "login", "--cancel"},
		{"auth", "login", "--login-id", "login1", "--after", "-1"},
		{"auth", "change", "--request-id", "../PRIVATE_ARG"},
		{"--management-capability-file", "", "auth", "status"},
		{"--management-capability-file", "relative", "auth", "status"},
		{"--core-socket", "", "--management-capability-file", "/unused", "auth", "status"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var calls atomic.Int32
			h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1) })
			var output bytes.Buffer
			err := cli.Run(bounded(t), append([]string{"--core-socket", h.socket}, args...),
				cli.Streams{In: forbiddenPrivateReader{t}, Out: &output, Err: &output})
			if err == nil || calls.Load() != 0 || strings.Contains(output.String()+err.Error(), "PRIVATE_ARG") {
				t.Fatalf("malformed auth reached runtime or echoed private input: calls=%d err=%v", calls.Load(), err)
			}
		})
	}
}

type forbiddenPrivateReader struct{ t *testing.T }

func (r forbiddenPrivateReader) Read([]byte) (int, error) {
	r.t.Error("malformed command read private stdin")
	return 0, io.EOF
}
