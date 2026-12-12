package client

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestFeaturesListsWhatABivCoreEngineAdvertises(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		status  int
		body    string
		want    []string
		broken  bool
		refused int
	}{
		{"advertised", http.StatusOK, `{"product":"biv-core","version":1,"features":["runtime.auth.v1","runtime.session-route-change.v1"]}`,
			[]string{"runtime.auth.v1", protocol.SessionRouteChangeFeature}, false, 0},
		{"no endpoint", http.StatusNotFound, `{"error":"not found","code":"not_found"}`, nil, false, http.StatusNotFound},
		{"not implemented", http.StatusNotImplemented, `{"error":"not implemented"}`, nil, false, http.StatusNotImplemented},
		{"another product", http.StatusOK, `{"product":"OTHER","version":1,"features":["runtime.auth.v1"]}`, nil, true, 0},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/capabilities" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(scenario.status)
				_, _ = io.WriteString(w, scenario.body)
			}))
			defer server.Close()
			transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
			}}
			defer transport.CloseIdleConnections()
			c := &Client{http: &http.Client{Transport: transport}}
			got, err := c.Features(t.Context())
			var refused *HTTPError
			if scenario.refused != 0 {
				if !errors.As(err, &refused) || refused.Status != scenario.refused || got != nil {
					t.Fatalf("a refused capabilities read gave features %v, error %v", got, err)
				}
				return
			}
			if errors.Is(err, protocol.ErrProtocol) != scenario.broken || !scenario.broken && err != nil ||
				!slices.Equal(got, scenario.want) {
				t.Fatalf("features = %v, error = %v", got, err)
			}
		})
	}
}
