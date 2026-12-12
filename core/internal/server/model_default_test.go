package server_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestPinnedModelDefaultHTTPIsReadByClientsAndSetOnlyWithOwnerScope(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	owner := f.register(t, "/", "read", "control")
	folder := f.register(t, canonicalTestWorkspace(t), "read", "control")
	observer := f.register(t, canonicalTestWorkspace(t), "read")
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.ModelDefaultFeature) {
		t.Fatal("pinned default capability missing", err)
	}
	read := func(token string) *modelroster.Default {
		t.Helper()
		var got struct {
			Default *modelroster.Default `json:"default"`
		}
		if err := json.Unmarshal(f.call(t, token, "GET", "/v1/models/default", nil, 200), &got); err != nil {
			t.Fatal(err)
		}
		return got.Default
	}
	refusalCode := func(body any) string {
		t.Helper()
		var refusal struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(f.call(t, owner.Token, "PUT", "/v1/models/default", body, 400), &refusal); err != nil {
			t.Fatal(err)
		}
		return refusal.Code
	}
	want := modelroster.Default{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5", Effort: "medium"}
	f.call(t, "", "GET", "/v1/models/default", nil, 401)
	for _, token := range []string{folder.Token, observer.Token} {
		f.call(t, token, "PUT", "/v1/models/default", want, 403)
		f.call(t, token, "DELETE", "/v1/models/default", nil, 403)
	}
	if got := read(folder.Token); got != nil {
		t.Fatalf("a refused client pinned a default: %+v", got)
	}
	first := f.call(t, owner.Token, "PUT", "/v1/models/default", want, 200)
	if repeated := f.call(t, owner.Token, "PUT", "/v1/models/default", want, 200); string(first) != string(repeated) {
		t.Fatalf("PUT is not idempotent: %s / %s", first, repeated)
	}
	paid := want
	paid.Auth = "api-key"
	if code := refusalCode(paid); code != "subscription_route_required" {
		t.Fatalf("API-key route refusal carries code %q", code)
	}
	for _, body := range []any{
		map[string]any{"provider": "gemini", "auth": "oauth", "model": "x"},
		map[string]any{"provider": "openai", "auth": "oauth", "model": ""},
		map[string]any{"provider": "openai", "auth": "oauth", "model": "x", "effort": "Very High"},
		map[string]any{"provider": "openai", "auth": "oauth", "model": "x", "extra": true},
	} {
		if code := refusalCode(body); code != "" {
			t.Fatalf("%v: refusal carries code %q", body, code)
		}
	}
	for _, token := range []string{owner.Token, folder.Token, observer.Token, f.operator} {
		if got := read(token); got == nil || *got != want {
			t.Fatalf("pinned default after refused changes: %+v", got)
		}
	}
	f.call(t, owner.Token, "DELETE", "/v1/models/default", nil, 200)
	if got := read(observer.Token); got != nil {
		t.Fatalf("cleared default is still pinned: %+v", got)
	}
	f.call(t, f.operator, "PUT", "/v1/models/default", want, 200)
	if got := read(owner.Token); got == nil || *got != want {
		t.Fatalf("operator pin: %+v", got)
	}
}
