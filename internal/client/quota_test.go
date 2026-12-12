package client

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func quotaClient(t *testing.T, status int, body string, seen *string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s", r.Method)
		}
		*seen = r.URL.RequestURI()
		w.WriteHeader(status)
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	t.Cleanup(transport.CloseIdleConnections)
	return &Client{http: &http.Client{Transport: transport}}
}

const quotaReport = `{"provider":"openai","auth":"oauth","auth_binding_id":"binding","windows":[` +
	`{"name":"primary","used_percent":81.5,"window_minutes":300,"reset_at":"2026-11-12T06:00:00Z"},` +
	`{"name":"secondary","used_percent":12}],"observed_at":"2026-11-12T01:00:00Z","source":"query"}`

func TestQuotaStatusesAndQueriesAreReadFromTheEngine(t *testing.T) {
	var seen string
	statuses, err := quotaClient(t, 200, `{"statuses":[`+quotaReport+`]}`, &seen).QuotaStatuses(t.Context())
	if err != nil || seen != "/v1/quota" || len(statuses) != 1 {
		t.Fatalf("statuses %+v from %s: %v", statuses, seen, err)
	}
	got := statuses[0]
	if got.Provider != "openai" || got.Source != "query" || got.BindingID != "binding" || len(got.Windows) != 2 ||
		got.Windows[0].UsedPercent != 81.5 || got.Windows[0].Minutes != 300 || got.Windows[0].ResetAt == nil ||
		got.Windows[0].ResetAt.Hour() != 6 || got.Windows[1].ResetAt != nil || got.ObservedAt.IsZero() {
		t.Fatalf("status read as %+v", got)
	}
	one, err := quotaClient(t, 200, quotaReport, &seen).QueryQuota(t.Context(), "openai")
	if err != nil || seen != "/v1/quota/query?auth=oauth&provider=openai" || one.Windows[0].Name != "primary" {
		t.Fatalf("query answered %+v from %s: %v", one, seen, err)
	}
}

func TestQuotaReadsPassRefusalsAndRefuseBrokenAnswers(t *testing.T) {
	var seen string
	var refused *HTTPError
	if _, err := quotaClient(t, 400, `{"error":"refused","code":"invalid_request"}`, &seen).QueryQuota(t.Context(), "anthropic"); !errors.As(err, &refused) || refused.Status != 400 {
		t.Fatalf("a refusal was not passed on: %v", err)
	}
	for _, broken := range []string{
		`{"statuses":[{"provider":"openai","auth":"oauth","windows":[],"observed_at":"2026-11-12T01:00:00Z","source":"query"}]}`,
		`{"statuses":[{"provider":"openai","auth":"oauth","windows":[{"name":"primary","used_percent":140}],"observed_at":"2026-11-12T01:00:00Z","source":"query"}]}`,
		`{"statuses":"none"}`,
	} {
		if _, err := quotaClient(t, 200, broken, &seen).QuotaStatuses(t.Context()); !errors.Is(err, protocol.ErrProtocol) {
			t.Fatalf("a broken answer was accepted: %s: %v", broken, err)
		}
	}
}
