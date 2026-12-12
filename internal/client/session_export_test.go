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

func TestExportSessionStreamsTheChosenFormatAndKeepsRefusals(t *testing.T) {
	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		if r.URL.Path == "/v1/sessions/OTHER/export" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":"forbidden","code":"forbidden"}`)
			return
		}
		_, _ = io.WriteString(w, "# session S1\n")
	}))
	defer server.Close()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	defer transport.CloseIdleConnections()
	c := &Client{http: &http.Client{Transport: transport}}

	var body []byte
	err := c.ExportSession(t.Context(), "S1", "markdown", func(r io.Reader) (err error) {
		body, err = io.ReadAll(r)
		return err
	})
	if err != nil || string(body) != "# session S1\n" {
		t.Fatalf("export = %q, %v", body, err)
	}
	if err := c.ExportSession(t.Context(), "S1", "md", func(io.Reader) error { return nil }); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("an unknown format was sent: %v", err)
	}
	var refused *HTTPError
	if err := c.ExportSession(t.Context(), "OTHER", "jsonl", func(io.Reader) error {
		t.Fatal("a refused export was consumed")
		return nil
	}); !errors.As(err, &refused) || refused.Status != http.StatusForbidden {
		t.Fatalf("refusal = %v", err)
	}
	want := []string{"GET /v1/sessions/S1/export?format=markdown", "GET /v1/sessions/OTHER/export?format=jsonl"}
	if strings.Join(asked, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %v", asked)
	}
}
