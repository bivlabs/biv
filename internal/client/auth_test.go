package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func authFixtureClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer management-fixture" {
			t.Error("management delivery absent")
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return NewManagementWithCapability(func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}, func(context.Context) (string, error) { return "management-fixture", nil })
}

func authJSON(t *testing.T, w io.Writer, text string) {
	t.Helper()
	if _, err := io.WriteString(w, text); err != nil {
		t.Error(err)
	}
}

const keyReceipt = `{"request_id":"key_1","operation":"set","snapshot":{"provider":"openai","mode":"api-key","configured":true,"binding_id":"binding-1","revision":1,"auth_state":"unverified","active_uses":0},"provider_revocation":"not_performed"}`

func TestSaveAPIKeyWireAndOwnedBufferWiping(t *testing.T) {
	key := []byte(`fixture-key"with\escaping`)
	c := authFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/auth" {
			t.Errorf("wrong auth wire route: %s %s", r.Method, r.URL.Path)
		}
		var input struct {
			RequestID  string  `json:"request_id"`
			Revision   *uint64 `json:"expected_auth_revision"`
			Provider   string  `json:"provider"`
			Credential struct {
				Mode  string `json:"mode"`
				Token string `json:"access_token"`
			} `json:"credential"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
		}
		if input.RequestID != "key_1" || input.Revision == nil || *input.Revision != 0 ||
			input.Provider != "openai" || input.Credential.Mode != "api-key" || input.Credential.Token != `fixture-key"with\escaping` {
			t.Error("private input wire contract differs")
		}
		authJSON(t, w, keyReceipt)
	})
	receipt, err := c.SaveAPIKey(t.Context(), "openai", "key_1", 0, key)
	if err != nil || receipt.Snapshot.BindingID != "binding-1" {
		t.Fatalf("save receipt: %+v %v", receipt, err)
	}
	if !bytes.Equal(key, make([]byte, len(key))) {
		t.Fatal("caller key was not consumed")
	}
}

func TestSaveAPIKeyLostResponseRecoversMetadataWithoutReplay(t *testing.T) {
	var writes atomic.Int32
	c := authFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/auth":
			writes.Add(1)
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				t.Error(err)
			}
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			if err := conn.Close(); err != nil {
				t.Error(err)
			}
		case "GET /v1/auth/changes/key_1":
			body, err := io.ReadAll(r.Body)
			if err != nil || len(body) != 0 {
				t.Error("receipt lookup carried private input")
			}
			authJSON(t, w, keyReceipt)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
	})
	key := []byte("fixture-lost-key")
	if _, err := c.SaveAPIKey(t.Context(), "openai", "key_1", 0, key); err == nil {
		t.Fatal("lost response was reported as committed")
	}
	receipt, err := c.AuthChange(t.Context(), "key_1")
	if err != nil || receipt.RequestID != "key_1" || writes.Load() != 1 || !bytes.Equal(key, make([]byte, len(key))) {
		t.Fatalf("metadata recovery replayed or lost identity: writes=%d receipt=%+v err=%v", writes.Load(), receipt, err)
	}
}

func TestAuthAuthorityIsLazyAndCannotSubmitTasks(t *testing.T) {
	var loads, dials atomic.Int32
	c := NewManagementWithCapability(func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("must not dial")
	}, func(context.Context) (string, error) {
		loads.Add(1)
		return "", errors.New("configured delivery invalid")
	})
	if loads.Load() != 0 {
		t.Fatal("constructor loaded management authority")
	}
	if _, err := c.call(t.Context(), http.MethodPost, "/v1/runs", []byte(`{}`)); !errors.Is(err, ErrManagement) {
		t.Fatalf("management client could submit a task: %v", err)
	}
	if loads.Load() != 0 || dials.Load() != 0 {
		t.Fatal("task attempt loaded management authority")
	}
	if _, err := c.AuthStatus(t.Context()); err == nil || loads.Load() != 1 || dials.Load() != 0 {
		t.Fatalf("invalid delivery fell back to an unprivileged request: %v", err)
	}
}

func TestAuthWritesRequireManagementAndClearInvalidKeys(t *testing.T) {
	c := New("/no-fixture-socket")
	for _, key := range [][]byte{[]byte("ordinary-key"), []byte("invalid\nkey")} {
		_, err := c.SaveAPIKey(t.Context(), "openai", "key_1", 0, key)
		if err == nil || !bytes.Equal(key, make([]byte, len(key))) {
			t.Fatalf("ordinary or invalid input was accepted or retained: %v", err)
		}
	}
}

func TestAuthErrorsRetainConflictMetadataWithoutPrivateInput(t *testing.T) {
	c := authFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		authJSON(t, w, `{"error":"private-fixture-key","code":"auth_in_use","affected_active_work_count":2}`)
	})
	_, err := c.SaveAPIKey(t.Context(), "openai", "key_1", 0, []byte("private-fixture-key"))
	var failure *HTTPError
	if !errors.As(err, &failure) || failure.Code != "auth_in_use" ||
		failure.AffectedActiveWork == nil || *failure.AffectedActiveWork != 2 ||
		strings.Contains(err.Error(), "private-fixture-key") {
		t.Fatalf("unsafe or untyped auth failure: %v", err)
	}
	if failure.Error() != "Biv Core HTTP 409: Conflict" {
		t.Fatalf("HTTPError wording changed: %v", failure)
	}
}

func TestDeleteAuthPinsRevisionAndReceiptRoute(t *testing.T) {
	c := authFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/auth/anthropic/oauth" {
			t.Error("logout route changed")
		}
		var input protocol.AuthDelete
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.RequestID != "logout_1" || input.ExpectedAuthRevision != 7 {
			t.Errorf("logout precondition changed: %+v %v", input, err)
		}
		authJSON(t, w, `{"request_id":"logout_1","operation":"delete","snapshot":{"provider":"anthropic","mode":"oauth","revision":8},"provider_revocation":"not_performed"}`)
	})
	receipt, err := c.DeleteAuth(t.Context(), "anthropic", "oauth", protocol.AuthDelete{RequestID: "logout_1", ExpectedAuthRevision: 7})
	if err != nil || receipt.Snapshot.Revision != 8 || receipt.ProviderRevocation != "not_performed" {
		t.Fatalf("logout receipt: %+v %v", receipt, err)
	}
}
