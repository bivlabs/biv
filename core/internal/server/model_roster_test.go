package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestModelRosterHTTPReadsWithReadAndWritesOnlyAsOperator(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	reader := f.register(t, canonicalTestWorkspace(t), "read")
	submitter := f.register(t, canonicalTestWorkspace(t), "submit", "control")
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.ModelRosterFeature) {
		t.Fatal("roster capability missing", err)
	}
	want := modelroster.Document{Version: 1, Providers: map[string][]string{
		"openai": {"gpt-6.1-sol", "gpt-6-luna"}, "anthropic": {"claude-opus-5-5"}}}
	f.call(t, "", "GET", "/v1/models/roster", nil, 401)
	f.call(t, submitter.Token, "GET", "/v1/models/roster", nil, 403)
	f.call(t, reader.Token, "PUT", "/v1/models/roster", want, 403)
	f.call(t, submitter.Token, "PUT", "/v1/models/roster", want, 403)
	var empty modelroster.Document
	if err := json.Unmarshal(f.call(t, reader.Token, "GET", "/v1/models/roster", nil, 200), &empty); err != nil ||
		!reflect.DeepEqual(empty, modelroster.Empty()) {
		t.Fatalf("denied writes changed the roster: %+v %v", empty, err)
	}
	first := f.call(t, f.operator, "PUT", "/v1/models/roster", want, 200)
	if repeated := f.call(t, f.operator, "PUT", "/v1/models/roster", want, 200); string(first) != string(repeated) {
		t.Fatalf("PUT is not idempotent: %s / %s", first, repeated)
	}
	for _, token := range []string{reader.Token, f.operator} {
		var got modelroster.Document
		if err := json.Unmarshal(f.call(t, token, "GET", "/v1/models/roster", nil, 200), &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("roster read: %+v %v", got, err)
		}
	}
	for _, body := range []any{
		map[string]any{"version": 1, "providers": map[string]any{"gemini": []string{"x"}}},
		map[string]any{"version": 1, "providers": map[string]any{"openai": []string{"a", "a"}}},
		map[string]any{"version": 1, "providers": map[string]any{}, "extra": true},
		map[string]any{"version": 2, "providers": map[string]any{}},
	} {
		f.call(t, f.operator, "PUT", "/v1/models/roster", body, http.StatusBadRequest)
	}
	var kept modelroster.Document
	if err := json.Unmarshal(f.call(t, reader.Token, "GET", "/v1/models/roster", nil, 200), &kept); err != nil || !reflect.DeepEqual(kept, want) {
		t.Fatalf("rejected PUT changed the roster: %+v %v", kept, err)
	}
}

func TestModelCatalogHTTPCarriesTheQueriedProviderRoster(t *testing.T) {
	f := newCatalogHTTPFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if _, err := fmt.Fprint(w, `{"models":[{"slug":"listed"}]}`); err != nil {
			t.Error(err)
		}
	})
	reader := f.register(t, canonicalTestWorkspace(t), "read")
	path := "/v1/models/catalog?provider=openai&auth=oauth"
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(f.call(t, reader.Token, "GET", path, nil, 200), &raw); err != nil ||
		string(raw["roster"]) != "[]" || raw["models"] == nil || raw["native"] == nil || string(raw["source"]) != `"openai.codex.models"` {
		t.Fatalf("empty roster or existing catalog fields missing: %v %v", raw, err)
	}
	f.call(t, f.operator, "PUT", "/v1/models/roster", modelroster.Document{Version: 1, Providers: map[string][]string{
		"openai": {"unlisted", "listed"}, "anthropic": {"claude-only"}}}, 200)
	var catalog struct {
		Models []struct {
			Model string `json:"model"`
		} `json:"models"`
		Roster []string `json:"roster"`
	}
	if err := json.Unmarshal(f.call(t, reader.Token, "GET", path, nil, 200), &catalog); err != nil ||
		!slices.Equal(catalog.Roster, []string{"unlisted", "listed"}) || len(catalog.Models) != 1 || catalog.Models[0].Model != "listed" {
		t.Fatalf("catalog roster: %+v %v", catalog, err)
	}
}
