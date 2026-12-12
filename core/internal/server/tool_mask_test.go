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

func TestHTTPRunsRefuseLeftOutToolGroupsLikeAnUnknownField(t *testing.T) {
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
	request := core.Request{RequestID: "limited", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: "read", Workspace: t.TempDir(), Mode: "work", MaxTurns: 1, MaxTokens: 100, Timeout: 15,
		ToolsOff: &core.ToolsOff{Groups: []string{"browser"}}}
	limited, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	unknown := strings.Replace(string(limited), `"tools_off":`, `"tools_off_unknown":`, 1)
	post := func(body string) int {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest("POST", "/v1/runs", bytes.NewReader([]byte(body))))
		return recorder.Code
	}
	if code, want := post(string(limited)), post(unknown); code != want || code < 400 || code >= 500 {
		t.Fatalf("tools_off answered %d, an unknown field %d", code, want)
	}
	if runs := engine.List(); len(runs) != 0 {
		t.Fatalf("a refused submission started %d runs", len(runs))
	}
}

func TestHTTPRunsRefuseAToolMaskLikeAnUnknownField(t *testing.T) {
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
	request := core.Request{RequestID: "masked", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: "read", Workspace: t.TempDir(), Mode: "work", MaxTurns: 1, MaxTokens: 100, Timeout: 15,
		ToolMask: &core.ToolMask{Tools: []string{"read_file"}}}
	masked, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	unknown := strings.Replace(string(masked), `"tool_mask":`, `"tool_mask_unknown":`, 1)
	post := func(body string) int {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest("POST", "/v1/runs", bytes.NewReader([]byte(body))))
		return recorder.Code
	}
	if code, want := post(string(masked)), post(unknown); code != want || code < 400 || code >= 500 {
		t.Fatalf("tool_mask answered %d, an unknown field %d", code, want)
	}
	if runs := engine.List(); len(runs) != 0 {
		t.Fatalf("a refused submission started %d runs", len(runs))
	}
	if code := post(strings.Replace(string(masked), `,"tool_mask":{"tools":["read_file"]}`, "", 1)); code != http.StatusAccepted {
		t.Fatalf("the same request without a mask answered %d", code)
	}
}
