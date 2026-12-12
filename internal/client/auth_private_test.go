package client

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type authRoundTripper func(*http.Request) (*http.Response, error)

func (f authRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPrivateAuthRequestHasNoReplayBodyAndClearsEncodedBuffer(t *testing.T) {
	c := NewManagementWithCapability(nil, func(context.Context) (string, error) { return "fixture", nil })
	var encoded io.Reader
	c.http.Transport = authRoundTripper(func(r *http.Request) (*http.Response, error) {
		body := `{"product":"biv-core","version":1,"features":["runtime.auth.v1"]}`
		if r.Method == http.MethodPost {
			if r.GetBody != nil {
				t.Error("private request exposes a replayable body")
			}
			encoded = r.Body
			if err := r.Body.Close(); err != nil {
				return nil, err
			}
			body = keyReceipt
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	_, err := c.SaveAPIKey(t.Context(), "openai", "key_1", 0, []byte("private-fixture-key"))
	if err != nil || encoded == nil {
		t.Fatalf("private write failed: %v", err)
	}
	data, err := io.ReadAll(encoded)
	if err != nil || len(data) == 0 || !bytes.Equal(data, make([]byte, len(data))) {
		t.Fatalf("encoded request retained private bytes: length=%d err=%v", len(data), err)
	}
}
