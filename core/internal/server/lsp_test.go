package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestLSPHTTPFailedStartRemainsDiscoverableAndCannotRestart(t *testing.T) {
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
	request := lsp.StartRequest{RequestID: "missing-server", Workspace: t.TempDir(), LanguageID: "go",
		Argv: []string{"/nonexistent-biv-core-lsp-fixture"}}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var previous string
	for range 2 {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/lsp", bytes.NewReader(body)))
		var record lsp.Server
		if recorder.Code != http.StatusAccepted || json.Unmarshal(recorder.Body.Bytes(), &record) != nil ||
			record.ID == "" || record.State != "failed" || record.Error == "" {
			t.Fatalf("failed start receipt lost: %d %s", recorder.Code, recorder.Body)
		}
		if previous != "" && previous != record.ID {
			t.Fatal("idempotent retry restarted a failed server")
		}
		previous = record.ID
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/lsp/"+previous, nil))
	var record lsp.Server
	if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &record) != nil || record.ID != previous {
		t.Fatalf("lost failure cannot be recovered: %d %s", recorder.Code, recorder.Body)
	}
	request.Argv = []string{"/bin/cat"}
	body, err = json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/lsp", bytes.NewReader(body)))
	if recorder.Code != http.StatusConflict {
		t.Fatalf("different retry was accepted: %d", recorder.Code)
	}
}
