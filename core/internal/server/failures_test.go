package server_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/diagnostics"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestFailureSummaryNeedsOwnerScopeAndBodiesNeedTheOperator(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	owner := f.register(t, "/", "read")
	scoped := f.register(t, canonicalTestWorkspace(t), "read", "submit", "control")
	unread := f.register(t, canonicalTestWorkspace(t), "submit")

	summary := "/v1/diagnostics/failures/summary?day=2026-11-18"
	data := f.call(t, owner.Token, http.MethodGet, summary, nil, http.StatusOK)
	var report core.FailureSummary
	if err := json.Unmarshal(data, &report); err != nil || report.Day != "2026-11-18" || report.ByAction == nil {
		t.Fatalf("summary for the owner scope: %s %v", data, err)
	}
	f.call(t, f.operator, http.MethodGet, summary, nil, http.StatusOK)
	f.call(t, scoped.Token, http.MethodGet, summary, nil, http.StatusForbidden)
	f.call(t, unread.Token, http.MethodGet, summary, nil, http.StatusForbidden)
	f.call(t, "", http.MethodGet, summary, nil, http.StatusUnauthorized)
	f.call(t, f.operator, http.MethodGet, "/v1/diagnostics/failures/summary?day=yesterday", nil, http.StatusBadRequest)
	f.call(t, f.operator, http.MethodGet, summary+"&day=2026-11-17", nil, http.StatusBadRequest)

	secret := "sk-" + "ant-api03-OperatorOnlySecret99"
	record, err := f.engine.Diagnostics.Put(diagnostics.Record{RunID: "run", Reason: "unknown"},
		[]byte(`{"error":"x","authorization":"Bearer `+secret+`"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	body := "/v1/diagnostics/bodies/" + record.ID
	data = f.call(t, f.operator, http.MethodGet, body, nil, http.StatusOK)
	var got diagnostics.Record
	if err := json.Unmarshal(data, &got); err != nil || got.ID != record.ID || strings.Contains(string(data), secret) {
		t.Fatalf("operator body read: %s %v", data, err)
	}
	f.call(t, owner.Token, http.MethodGet, body, nil, http.StatusForbidden)
	f.call(t, scoped.Token, http.MethodGet, body, nil, http.StatusForbidden)
	f.call(t, "", http.MethodGet, body, nil, http.StatusUnauthorized)
	f.call(t, f.operator, http.MethodGet, "/v1/diagnostics/bodies/AAAAAAAAAAAAAAAAAAAAAAAAAA", nil, http.StatusNotFound)

	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", http.MethodGet, "/v1/capabilities", nil, http.StatusOK), &info); err != nil {
		t.Fatal(err)
	}
	for _, feature := range []string{server.FailureReasonsFeature, server.DiagnosticBodiesFeature, server.FailureSummaryFeature} {
		if !slices.Contains(info.Features, feature) {
			t.Fatalf("%s is not advertised: %v", feature, info.Features)
		}
	}
}
