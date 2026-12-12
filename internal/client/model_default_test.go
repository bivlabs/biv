package client

import (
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

func modelDefaultClient(t *testing.T, handler http.Handler) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return NewWithDialer(func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	})
}

func TestPinnedModelDefaultIsReadSetAndClearedAndAPIKeyRoutesNeverLeaveTheClient(t *testing.T) {
	var stored atomic.Pointer[string]
	var writes atomic.Int32
	c := modelDefaultClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models/default" {
			t.Errorf("unexpected route: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodPut:
			writes.Add(1)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			text := string(body)
			stored.Store(&text)
		case http.MethodDelete:
			writes.Add(1)
			stored.Store(nil)
		}
		value := "null"
		if text := stored.Load(); text != nil {
			value = *text
		}
		if _, err := io.WriteString(w, `{"default":`+value+`}`); err != nil {
			t.Error(err)
		}
	}))
	if pinned, err := c.ModelDefault(t.Context()); err != nil || pinned != nil {
		t.Fatalf("nothing is pinned yet: %+v %v", pinned, err)
	}
	want := protocol.ModelDefault{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5", Effort: "medium"}
	paid := want
	paid.Auth = "api-key"
	if _, err := c.SetModelDefault(t.Context(), paid); !errors.Is(err, protocol.ErrSubscriptionRoute) || writes.Load() != 0 {
		t.Fatalf("an API-key route reached the execution service: %v writes=%d", err, writes.Load())
	}
	if got, err := c.SetModelDefault(t.Context(), want); err != nil || got != want {
		t.Fatalf("set: %+v %v", got, err)
	}
	var sent map[string]string
	if err := json.Unmarshal([]byte(*stored.Load()), &sent); err != nil || len(sent) != 4 || sent["auth"] != "oauth" {
		t.Fatalf("submitted default: %v %v", sent, err)
	}
	if pinned, err := c.ModelDefault(t.Context()); err != nil || pinned == nil || *pinned != want {
		t.Fatalf("read back: %+v %v", pinned, err)
	}
	if err := c.ClearModelDefault(t.Context()); err != nil {
		t.Fatal(err)
	}
	if pinned, err := c.ModelDefault(t.Context()); err != nil || pinned != nil {
		t.Fatalf("cleared default is still pinned: %+v %v", pinned, err)
	}
}
