package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type fixedOwnLogin string

func (o fixedOwnLogin) Login(context.Context) (string, error) {
	if o == "" {
		return "", provider.ErrCredentials
	}
	return string(o), nil
}

func (fixedOwnLogin) SignInCommand() string { return "sign in here" }

type switchRoute struct {
	mu     sync.Mutex
	login  fixedOwnLogin
	status claudecode.Status
}

func (r *switchRoute) Status(context.Context) claudecode.Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

func (r *switchRoute) Enable(_ context.Context, executable string, acceptTerms bool) (claudecode.Status, error) {
	settings, err := claudecode.EnableSettings(claudecode.Settings{}, executable, acceptTerms)
	if err != nil {
		return claudecode.Status{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.Enabled, r.status.Executable = true, settings.Executable
	return r.status, nil
}

func (r *switchRoute) Disable(context.Context) (claudecode.Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.Enabled = false
	return r.status, nil
}

func (r *switchRoute) Login() provider.OwnLogin {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.status.Enabled {
		return nil
	}
	return r.login
}

func routeOn(login fixedOwnLogin) *switchRoute {
	return &switchRoute{login: login, status: claudecode.Status{Enabled: true, TermsNotice: claudecode.TermsNotice}}
}

func TestTheClaudeSubscriptionIsReportedFromClaudeCodeAndNeverSignedInOrStoredHere(t *testing.T) {
	backend := &capabilityBackend{}
	f := newCapabilityFixture(t, backend)
	manager := access.New(&diagnosticVault{}, nil)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	logins, err := authflow.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()), authflow.Config{Directory: filepath.Join(t.TempDir(), "auth-logins"), Access: manager,
		Backends:  map[provider.Name]provider.Backend{provider.OpenAI: backend},
		Redirects: map[provider.Name]string{provider.OpenAI: "http://localhost:0/auth/callback"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := logins.Close(); err != nil {
			t.Error(err)
		}
	})
	f.host.Close()
	for _, route := range []*switchRoute{routeOn("account-digest"), routeOn(""), {}} {
		f.host = httptest.NewServer((&server.Server{Engine: f.engine, Access: manager, Control: f.store, Logins: logins,
			ClaudeCode: route}).Handler())
		t.Cleanup(f.host.Close)
		var entries []server.AuthEntry
		if err := json.Unmarshal(f.call(t, f.operator, http.MethodGet, "/v1/auth", nil, http.StatusOK), &entries); err != nil {
			t.Fatal(err)
		}
		var claude server.AuthEntry
		for _, entry := range entries {
			if entry.Provider == provider.Anthropic && entry.Mode == provider.OAuth {
				claude = entry
			}
		}
		want := server.AuthEntry{Provider: provider.Anthropic, Mode: provider.OAuth, Configured: route.login != "",
			BindingID: string(route.login), SignInCommand: "sign in here", AuthState: "unverified", AffectedActiveWork: claude.AffectedActiveWork}
		switch {
		case !route.status.Enabled:
			want = server.AuthEntry{Provider: provider.Anthropic, Mode: provider.OAuth, AuthState: "not_configured",
				Code: "claude_code_route_off", AffectedActiveWork: claude.AffectedActiveWork}
		case route.login == "":
			want.AuthState = "reauth_required"
		}
		if claude != want || claude.AffectedActiveWork == nil {
			t.Fatalf("the Claude subscription with route %+v was reported as %+v", route.status, claude)
		}
		for _, attempt := range []struct {
			method, path string
			body         any
		}{
			{http.MethodPost, "/v1/auth/logins", map[string]any{"request_id": "browser-login", "provider": "anthropic", "expected_auth_revision": 0}},
			{http.MethodPost, "/v1/auth", map[string]any{"request_id": "save", "expected_auth_revision": 0, "provider": "anthropic",
				"credential": map[string]any{"mode": "oauth", "access_token": "fixture-token"}}},
			{http.MethodPost, "/v1/auth/anthropic/refresh", map[string]any{"binding_id": "account-digest", "expected_auth_revision": 0}},
			{http.MethodDelete, "/v1/auth/anthropic/oauth", map[string]any{"request_id": "logout", "expected_auth_revision": 0}},
		} {
			refused := f.call(t, f.operator, attempt.method, attempt.path, attempt.body, http.StatusConflict)
			if !strings.Contains(string(refused), `"own_login_route"`) {
				t.Fatalf("%s %s for the Claude subscription was not refused by its code: %s", attempt.method, attempt.path, refused)
			}
		}
	}
}

func TestTheClaudeCodeSwitchNeedsTheTermsAndChangesWhatIsAdvertised(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	f.host.Close()
	route := &switchRoute{login: "account-digest", status: claudecode.Status{TermsNotice: claudecode.TermsNotice,
		TermsURL: claudecode.TermsURL, InstallURL: claudecode.InstallURL,
		SignIn: claudecode.SignIn{Argv: []string{"claude", "auth", "login"}, Env: map[string]string{"CLAUDE_CONFIG_DIR": "/data"}}}}
	f.host = httptest.NewServer((&server.Server{Engine: f.engine, Control: f.store, ClaudeCode: route}).Handler())
	t.Cleanup(f.host.Close)
	features := func() []string {
		t.Helper()
		var runtime server.RuntimeInfo
		if err := json.Unmarshal(f.call(t, "", http.MethodGet, "/v1/capabilities", nil, http.StatusOK), &runtime); err != nil {
			t.Fatal(err)
		}
		return runtime.Features
	}
	if got := features(); !slices.Contains(got, server.ClaudeCodeSwitchFeature) || slices.Contains(got, server.ClaudeCodeRouteFeature) {
		t.Fatalf("with the route off the runtime advertised %v", got)
	}
	var status claudecode.Status
	if err := json.Unmarshal(f.call(t, f.operator, http.MethodGet, "/v1/auth/claude-code", nil, http.StatusOK), &status); err != nil ||
		status.TermsNotice != claudecode.TermsNotice || status.InstallURL != claudecode.InstallURL ||
		!slices.Equal(status.SignIn.Argv, []string{"claude", "auth", "login"}) || status.SignIn.Env["CLAUDE_CONFIG_DIR"] != "/data" {
		t.Fatalf("the route was reported as %+v: %v", status, err)
	}
	reader := f.register(t, "/", "read", "auth.read")
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		f.call(t, reader.Token, method, "/v1/auth/claude-code", map[string]any{"enabled": false}, http.StatusForbidden)
	}
	for _, body := range []map[string]any{{}, {"enabled": false, "accept_terms": true}, {"enabled": true, "unknown": 1}} {
		f.call(t, f.operator, http.MethodPost, "/v1/auth/claude-code", body, http.StatusBadRequest)
	}
	var refusal struct {
		Code        string `json:"code"`
		TermsNotice string `json:"terms_notice"`
		TermsURL    string `json:"terms_url"`
		InstallURL  string `json:"install_url"`
	}
	if err := json.Unmarshal(f.call(t, f.operator, http.MethodPost, "/v1/auth/claude-code",
		map[string]any{"enabled": true, "executable": os.Args[0]}, http.StatusBadRequest), &refusal); err != nil ||
		refusal.Code != "claude_code_terms_required" || refusal.TermsNotice != claudecode.TermsNotice || refusal.TermsURL != claudecode.TermsURL {
		t.Fatalf("turning the route on without the terms was refused as %+v: %v", refusal, err)
	}
	refusal = struct {
		Code        string `json:"code"`
		TermsNotice string `json:"terms_notice"`
		TermsURL    string `json:"terms_url"`
		InstallURL  string `json:"install_url"`
	}{}
	if err := json.Unmarshal(f.call(t, f.operator, http.MethodPost, "/v1/auth/claude-code",
		map[string]any{"enabled": true, "executable": filepath.Join(t.TempDir(), "claude"), "accept_terms": true}, http.StatusConflict), &refusal); err != nil ||
		refusal.Code != "claude_code_not_installed" || refusal.InstallURL != claudecode.InstallURL {
		t.Fatalf("turning the route on without Claude Code was refused as %+v: %v", refusal, err)
	}
	if route.Login() != nil || slices.Contains(features(), server.ClaudeCodeRouteFeature) {
		t.Fatal("a refused change turned the route on")
	}
	if err := json.Unmarshal(f.call(t, f.operator, http.MethodPost, "/v1/auth/claude-code",
		map[string]any{"enabled": true, "executable": os.Args[0], "accept_terms": true}, http.StatusOK), &status); err != nil || !status.Enabled {
		t.Fatalf("the route was not turned on: %+v %v", status, err)
	}
	if got := features(); !slices.Contains(got, server.ClaudeCodeRouteFeature) || !slices.Contains(got, server.ClaudeCodeSwitchFeature) {
		t.Fatalf("with the route on the runtime advertised %v", got)
	}
	if err := json.Unmarshal(f.call(t, f.operator, http.MethodPost, "/v1/auth/claude-code",
		map[string]any{"enabled": false}, http.StatusOK), &status); err != nil || status.Enabled {
		t.Fatalf("the route was not turned off: %+v %v", status, err)
	}
	if got := features(); slices.Contains(got, server.ClaudeCodeRouteFeature) {
		t.Fatalf("with the route off again the runtime advertised %v", got)
	}
}

func TestCodeMapQueriesFeatureIsAdvertisedWithTheCodeMap(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	f.host.Close()
	f.host = httptest.NewServer((&server.Server{Engine: f.engine, Control: f.store,
		ClaudeCode: routeOn("account-digest")}).Handler())
	t.Cleanup(f.host.Close)
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", http.MethodGet, "/v1/capabilities", nil, http.StatusOK), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.CodeMapFeature) ||
		!slices.Contains(runtime.Features, server.CodeMapQueriesFeature) ||
		server.CodeMapQueriesFeature != "runtime.code-map-queries.v1" {
		t.Fatalf("code map query capability missing: %v %v", runtime.Features, err)
	}
}
