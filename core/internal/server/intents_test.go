package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestIntentHTTPReturnsOriginalReceiptsAndScopedErrors(t *testing.T) {
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	handler := operatorHandler(t, engine)
	input := intents.Change{ID: "intent", Workspace: t.TempDir(), RequestID: "original",
		Document: json.RawMessage(`{"version":1,"original":{"text":"Keep the source"},"caller":{"kind":"human"},"native":9007199254740993}`)}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/v1/intents", bytes.NewReader(body)))
	if post.Code != http.StatusCreated || !bytes.Contains(post.Body.Bytes(), []byte("9007199254740993")) {
		t.Fatalf("creation response: %d %s", post.Code, post.Body.String())
	}
	var created intents.Record
	if err := json.Unmarshal(post.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		target string
		status int
	}{
		{"pinned", "/v1/intents/intent?workspace=" + url.QueryEscape(input.Workspace) + "&revision=1", http.StatusOK},
		{"missing revision", "/v1/intents/intent?workspace=" + url.QueryEscape(input.Workspace) + "&revision=2", http.StatusNotFound},
		{"wrong workspace", "/v1/intents/intent?workspace=" + url.QueryEscape(t.TempDir()), http.StatusNotFound},
		{"invalid revision", "/v1/intents/intent?workspace=" + url.QueryEscape(input.Workspace) + "&revision=bad", http.StatusBadRequest},
		{"invalid workspace", "/v1/intents?workspace=relative", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, tc.target, nil))
			if response.Code != tc.status {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if tc.status == http.StatusOK && response.Body.String() != post.Body.String() {
				t.Fatal("pinned GET changed the original receipt")
			}
		})
	}
	input.RequestID = "stale"
	body, err = json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	conflict := httptest.NewRecorder()
	handler.ServeHTTP(conflict, httptest.NewRequest(http.MethodPost, "/v1/intents", bytes.NewReader(body)))
	if conflict.Code != http.StatusConflict || created.Revision != 1 {
		t.Fatalf("stale mutation response: %d %s", conflict.Code, conflict.Body.String())
	}
}
