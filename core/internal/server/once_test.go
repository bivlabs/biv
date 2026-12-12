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

func TestHTTPRunsRefuseAnInstructionForOneRequestLikeAnUnknownField(t *testing.T) {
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
	request := core.Request{RequestID: "once", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: "read", Workspace: t.TempDir(), Mode: "work", MaxTurns: 1, MaxTokens: 100, Timeout: 15,
		Once: &core.OnceInstruction{Text: "run the linter"}}
	asked, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	post := func(body string) int {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest("POST", "/v1/runs", bytes.NewReader([]byte(body))))
		return recorder.Code
	}
	unknown := strings.Replace(string(asked), `"once":`, `"once_unknown":`, 1)
	if code, want := post(string(asked)), post(unknown); code != want || code < 400 || code >= 500 {
		t.Fatalf("once answered %d, an unknown field %d", code, want)
	}
	if runs := engine.List(); len(runs) != 0 {
		t.Fatalf("a refused submission started %d runs", len(runs))
	}
	if code := post(strings.Replace(string(asked), `,"once":{"text":"run the linter"}`, "", 1)); code != http.StatusAccepted {
		t.Fatalf("the same request without it answered %d", code)
	}
}
