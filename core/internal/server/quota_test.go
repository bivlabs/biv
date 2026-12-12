package server_test

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestQuotaStatusHTTPServesWhatRoutesReportedToReadClients(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	reader := f.register(t, canonicalTestWorkspace(t), "read")
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.QuotaStatusFeature) {
		t.Fatal("quota status capability missing", err)
	}
	f.call(t, "", "GET", "/v1/quota", nil, 401)
	var empty map[string]json.RawMessage
	if err := json.Unmarshal(f.call(t, reader.Token, "GET", "/v1/quota", nil, 200), &empty); err != nil ||
		string(empty["statuses"]) != "[]" {
		t.Fatalf("an unused runtime did not answer with an empty list: %s, %v", empty["statuses"], err)
	}

	reset := time.Date(2026, 11, 12, 6, 0, 0, 0, time.UTC)
	reported := quota.Status{Provider: "openai", Auth: "oauth", BindingID: "binding", Source: "response",
		ObservedAt: time.Date(2026, 11, 12, 1, 0, 0, 0, time.UTC),
		Windows:    []quota.Window{{Name: "primary", UsedPercent: 81.5, Minutes: 300, ResetAt: &reset}}}
	if err := f.engine.Quota.Record(reported); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Statuses []quota.Status `json:"statuses"`
	}
	if err := json.Unmarshal(f.call(t, reader.Token, "GET", "/v1/quota", nil, 200), &got); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal([]quota.Status{reported})
	if err != nil {
		t.Fatal(err)
	}
	if served, err := json.Marshal(got.Statuses); err != nil || string(served) != string(want) {
		t.Fatalf("served %s, want %s (%v)", served, want, err)
	}

	f.call(t, "", "GET", "/v1/quota/query?provider=openai&auth=oauth", nil, 401)
	for _, query := range []string{"provider=openai&auth=oauth", "provider=openai&auth=api-key", "provider=unknown&auth=oauth"} {
		f.call(t, reader.Token, "GET", "/v1/quota/query?"+query, nil, 400)
	}
}
