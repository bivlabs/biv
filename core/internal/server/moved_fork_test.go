package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestHTTPRunsRefuseAForkFromLikeAnUnknownField(t *testing.T) {
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: approvalCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: &approvalBackend{}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	handler := operatorHandler(t, engine)
	request := core.Request{RequestID: "moved", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: "go on", Workspace: t.TempDir(), Mode: "work", MaxTurns: 1, MaxTokens: 100, Timeout: 15,
		Fork: &core.ForkReference{RunID: "source", Sequence: 1, From: "/old/app"}}
	moved, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	post := func(body string) int {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest("POST", "/v1/runs", bytes.NewReader([]byte(body))))
		return recorder.Code
	}
	unknown := strings.Replace(string(moved), `"from":`, `"from_unknown":`, 1)
	if code, want := post(string(moved)), post(unknown); code != want || code < 400 || code >= 500 {
		t.Fatalf("fork.from answered %d, an unknown field %d", code, want)
	}
	if runs := engine.List(); len(runs) != 0 {
		t.Fatalf("a refused submission started %d runs", len(runs))
	}
	if code := post(strings.Replace(string(moved), `,"from":"/old/app"`, "", 1)); code != http.StatusNotFound {
		t.Fatalf("the same fork without from answered %d, want the missing source's %d", code, http.StatusNotFound)
	}
}
