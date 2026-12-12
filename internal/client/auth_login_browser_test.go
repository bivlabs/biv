package client

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestStartLoginAsksTheEngineToOpenTheBrowser(t *testing.T) {
	asked := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/auth/logins":
			var input map[string]any
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			asked <- input
			browser := ""
			if input["open_browser"] == true {
				browser = `,"browser":"opened"`
			}
			w.WriteHeader(http.StatusAccepted)
			authJSON(t, w, `{"login_id":"login1","provider":"openai","state":"awaiting_authorization","sequence":2,`+
				`"authorization_url":"https://fixture.invalid/authorize"`+browser+`}`)
		default:
			t.Errorf("unexpected login request: %s %s", r.Method, r.URL)
		}
	}))
	defer server.Close()
	c := NewManagementWithCapability(func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}, func(context.Context) (string, error) { return "management-fixture", nil })
	info, err := c.StartLogin(t.Context(), protocol.LoginStart{
		RequestID: "login_request", Provider: "openai", ExpectedAuthRevision: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	input := <-asked
	if got := input["open_browser"]; got != true {
		t.Fatalf("open_browser sent as %v", got)
	}
	if info.Browser != "opened" {
		t.Fatalf("browser result %q", info.Browser)
	}
}
