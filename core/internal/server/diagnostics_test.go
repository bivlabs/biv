package server_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestDiagnosticsLeavesUnusedToolsUncheckedAndDoesNotSubmit(t *testing.T) {
	backend := &capabilityBackend{}
	f := newCapabilityFixture(t, backend)
	workspace := canonicalTestWorkspace(t)
	reader := f.register(t, workspace, "read")
	raw := f.call(t, reader.Token, http.MethodGet,
		"/v1/diagnostics?workspace="+url.QueryEscape(workspace)+"&features=", nil, http.StatusOK)
	var report struct {
		Workspace string `json:"workspace"`
		Checks    []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	status := map[string]string{}
	for _, check := range report.Checks {
		status[check.ID] = check.Status
	}
	if report.Workspace != workspace || status["runtime.connection"] != "ok" || status["runtime.protocol"] != "ok" ||
		status["runtime.configuration"] != "ok" || status["workspace"] != "ok" {
		t.Fatalf("runtime observations: %s", raw)
	}
	for _, id := range []string{"auth", "skills", "lsp", "browser"} {
		if status[id] != "not_checked" {
			t.Fatalf("unused %s was treated as a failure or a verified tool: %s", id, raw)
		}
	}
	if backend.calls.Load() != 0 || len(f.engine.List()) != 0 || len(f.engine.LSP.List()) != 0 || f.stopped.Load() {
		t.Fatal("diagnostics changed runtime execution")
	}
}

func TestDiagnosticsRequiresWorkspaceReadAndKeepsInputErrorsSanitized(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	workspace, other := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	reader := f.register(t, workspace, "read")
	query := "/v1/diagnostics?workspace=" + url.QueryEscape(workspace)
	for _, tc := range []struct {
		token, path string
		status      int
		code        string
	}{
		{"", query, http.StatusUnauthorized, ""},
		{reader.Token, "/v1/diagnostics?workspace=" + url.QueryEscape(other), http.StatusForbidden, ""},
		{f.operator, "/v1/diagnostics", http.StatusBadRequest, "invalid_scope"},
		{f.operator, "/v1/diagnostics?workspace=relative-private-value", http.StatusBadRequest, "invalid_scope"},
		{reader.Token, query + "&features=unknown-private-value", http.StatusBadRequest, "feature_unavailable"},
		{reader.Token, query + "&features=auth&features=browser", http.StatusBadRequest, "feature_unavailable"},
		{reader.Token, query + "&features=%zz", http.StatusBadRequest, "invalid_scope"},
	} {
		raw := f.call(t, tc.token, http.MethodGet, tc.path, nil, tc.status)
		if strings.Contains(string(raw), "private-value") {
			t.Fatalf("diagnostic input was reflected: %s", raw)
		}
		if tc.code != "" {
			var reply struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(raw, &reply); err != nil || reply.Code != tc.code {
				t.Fatalf("diagnostic error code: %s %v", raw, err)
			}
		}
	}
}
