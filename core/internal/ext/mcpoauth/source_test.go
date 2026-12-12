package mcpoauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func fixtureServer(t *testing.T) (*http.ServeMux, string) {
	t.Helper()
	mux := http.NewServeMux()
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return mux, s.URL
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func TestSignInAndRefresh(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	res, origin := fixtureServer(t)
	as, authority := fixtureServer(t)
	resource, issuer := origin+"/calendar", authority+"/tenant"
	var register, refresh, exchange atomic.Int32
	var redirect, challenge atomic.Value
	res.HandleFunc("GET /metadata", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"resource": resource, "authorization_servers": []string{issuer}, "scopes_supported": []string{"calendar"}})
	})
	server := mcp.NewServer(&mcp.Implementation{Name: "calendar", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: "today", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	res.HandleFunc("/calendar", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer access-one" {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+origin+`/metadata"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	})
	as.HandleFunc("GET /.well-known/oauth-authorization-server/tenant", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"issuer": issuer, "authorization_endpoint": authority + "/authorize", "registration_endpoint": authority + "/register", "token_endpoint": authority + "/token", "code_challenge_methods_supported": []string{"S256"}, "scopes_supported": []string{"offline_access"}, "authorization_response_iss_parameter_supported": true})
	})
	as.HandleFunc("POST /register", func(w http.ResponseWriter, r *http.Request) {
		register.Add(1)
		var reg struct {
			Redirects []string `json:"redirect_uris"`
			Method    string   `json:"token_endpoint_auth_method"`
		}
		if json.NewDecoder(r.Body).Decode(&reg) != nil || len(reg.Redirects) != 1 || reg.Method != "none" {
			t.Error("invalid public client registration")
			w.WriteHeader(400)
			return
		}
		u, err := url.Parse(reg.Redirects[0])
		if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Port() == "0" {
			t.Error("not a bound loopback callback")
			w.WriteHeader(400)
			return
		}
		redirect.Store(reg.Redirects[0])
		reply(w, map[string]string{"client_id": "calendar-client", "token_endpoint_auth_method": "none"})
	})
	as.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("resource") != resource || q.Get("client_id") != "calendar-client" || q.Get("redirect_uri") != redirect.Load() || q.Get("scope") != "calendar offline_access" {
			t.Error("wrong authorization request")
			w.WriteHeader(400)
			return
		}
		challenge.Store(q.Get("code_challenge"))
		cb := q.Get("redirect_uri")
		for _, bad := range []url.Values{{"state": {"other"}, "code": {"unused"}, "iss": {issuer}}, {"state": {q.Get("state")}, "code": {"unused"}, "iss": {authority + "/other"}}} {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, cb+"?"+bad.Encode(), nil)
			if err != nil {
				t.Error(err)
				return
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			resp.Body.Close()
			if resp.StatusCode != 400 {
				t.Error("invalid callback was accepted")
			}
		}
		http.Redirect(w, r, cb+"?"+url.Values{"state": {q.Get("state")}, "iss": {issuer}, "code": {"fixture-code"}}.Encode(), http.StatusFound)
	})
	as.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if r.ParseForm() != nil || r.PostForm.Get("client_id") != "calendar-client" || r.PostForm.Get("resource") != resource {
			t.Error("unbound token request")
			w.WriteHeader(400)
			return
		}
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			v := r.PostForm.Get("code_verifier")
			h := sha256.Sum256([]byte(v))
			if len(v) < 43 || base64.RawURLEncoding.EncodeToString(h[:]) != challenge.Load() || r.PostForm.Get("code") != "fixture-code" || r.PostForm.Get("redirect_uri") != redirect.Load() {
				t.Error("code, redirect or PKCE did not match")
				w.WriteHeader(400)
				return
			}
			exchange.Add(1)
			reply(w, map[string]any{"access_token": "access-one", "token_type": "Bearer", "refresh_token": "refresh-one", "expires_in": 3600})
		case "refresh_token":
			n := refresh.Add(1)
			expected := "refresh-one"
			if n > 1 {
				expected = "refresh-two"
			}
			if r.PostForm.Get("refresh_token") != expected {
				t.Error("lost refresh token rotation")
				w.WriteHeader(400)
				return
			}
			token := map[string]any{"access_token": fmt.Sprintf("renewed-%d", n), "token_type": "bearer", "expires_in": 3600}
			if n == 1 {
				token["refresh_token"] = "refresh-two"
			}
			reply(w, token)
		default:
			t.Error("unexpected token grant")
			w.WriteHeader(400)
		}
	})
	v := credentials.New(filepath.Join(t.TempDir(), "vault"))
	open := func(ctx context.Context, raw string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("callback: %d", resp.StatusCode)
		}
		return nil
	}
	cfg := mcpclient.Config{Transport: "http", Origin: "user", Name: "calendar", URL: resource}
	s, err := mcpclient.Connect(ctx, cfg, mcpclient.Ports{Tokens: New(v, open)})
	if err != nil {
		t.Fatal(err)
	}
	tools, err := s.Tools(ctx)
	closeErr := s.Close()
	if err != nil || closeErr != nil || len(tools) != 1 || tools[0].RemoteName != "today" || exchange.Load() != 1 || register.Load() != 1 {
		t.Fatalf("authenticated listing: %v, %v, %d tools; %d exchanges, %d registrations", err, closeErr, len(tools), exchange.Load(), register.Load())
	}
	restarted := New(v, nil)
	for i, drift := range []time.Duration{-time.Minute, 10 * time.Second, -time.Second} {
		r, err := v.LoadMCP(ctx, resource)
		if err != nil {
			t.Fatal(err)
		}
		r.ExpiresAt = time.Now().Add(drift)
		if err := v.SaveMCP(ctx, r); err != nil {
			t.Fatal(err)
		}
		results := make(chan error, 2)
		for range 2 {
			go func() {
				token, err := restarted.Token(ctx, cfg)
				if err == nil && token != fmt.Sprintf("renewed-%d", i+1) {
					err = fmt.Errorf("unexpected renewed token at round %d", i)
				}
				results <- err
			}()
		}
		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
	}
	if refresh.Load() != 3 {
		t.Fatalf("expected one rotation per round, got %d", refresh.Load())
	}
	cfg.URL = origin + "/different"
	if token, err := restarted.Token(ctx, cfg); err != nil || token != "" {
		t.Fatal("a different resource inherited the grant", err)
	}
}

func TestUnverifiedDiscoveryDoesNotOpenBrowser(t *testing.T) {
	for _, tc := range []struct{ name, want string }{{"missing registration", "client ID"}, {"wrong resource", "metadata"}, {"wrong issuer", "authorization server"}, {"plain PKCE", "PKCE"}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			rs, resourceOrigin := fixtureServer(t)
			as, issuer := fixtureServer(t)
			resource := resourceOrigin + "/mcp"
			rs.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
				id := resource
				if tc.name == "wrong resource" {
					id += "/other"
				}
				reply(w, map[string]any{"resource": id, "authorization_servers": []string{issuer}})
			})
			as.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
				id, method := issuer, "S256"
				if tc.name == "wrong issuer" {
					id += "/other"
				}
				if tc.name == "plain PKCE" {
					method = "plain"
				}
				reply(w, map[string]any{"issuer": id, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token", "code_challenge_methods_supported": []string{method}})
			})
			s := New(credentials.New(filepath.Join(t.TempDir(), "vault")), func(context.Context, string) error { t.Error("browser opened"); return nil })
			_, err := s.Authorize(ctx, mcpclient.Config{URL: resource}, nil, "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}
