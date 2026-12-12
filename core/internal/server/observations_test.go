package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/observation"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestObservationsHTTPBindsScopeAndUsesActualCoreMachine(t *testing.T) {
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
	workspace := t.TempDir()
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, httptest.NewRequest("GET", "/v1/usage?workspace="+url.QueryEscape(workspace), nil))
	var usage core.UsageReport
	if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &usage) != nil ||
		usage.Workspace != workspace || usage.Scope != "retained-core-journals" ||
		len(usage.Groups) != 0 || usage.Billing != "unmeasured" || usage.Quota != "unmeasured" ||
		usage.Zone == "" || len(usage.Days) != 14 || usage.Plan != nil {
		t.Fatalf("usage: %d %s", out.Code, out.Body)
	}
	first, err := time.Parse(time.DateOnly, usage.Days[0].Day)
	if err != nil || usage.Days[13].Day != first.AddDate(0, 0, 13).Format(time.DateOnly) {
		t.Fatalf("days are not 14 consecutive local days: %s", out.Body)
	}
	for days, code := range map[string]int{"3": http.StatusOK, "0": http.StatusBadRequest, "36": http.StatusBadRequest, "x": http.StatusBadRequest} {
		out = httptest.NewRecorder()
		handler.ServeHTTP(out, httptest.NewRequest("GET", "/v1/usage?days="+days, nil))
		var span core.UsageReport
		if out.Code != code || code == http.StatusOK && (json.Unmarshal(out.Body.Bytes(), &span) != nil || len(span.Days) != 3) {
			t.Fatalf("days=%s: %d %s", days, out.Code, out.Body)
		}
	}
	out = httptest.NewRecorder()
	handler.ServeHTTP(out, httptest.NewRequest("GET", "/v1/resources?workspace="+url.QueryEscape(workspace), nil))
	var resources observation.Resources
	if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &resources) != nil ||
		resources.Workspace != workspace || resources.CorePID < 1 || resources.LogicalCPUs < 1 {
		t.Fatalf("resources: %d %s", out.Code, out.Body)
	}
	for _, endpoint := range []string{"/v1/usage?workspace=relative", "/v1/resources", "/v1/resources?workspace=relative"} {
		out = httptest.NewRecorder()
		handler.ServeHTTP(out, httptest.NewRequest("GET", endpoint, nil))
		if out.Code != http.StatusBadRequest {
			t.Fatalf("bad scope: %d %s", out.Code, out.Body)
		}
	}
}
