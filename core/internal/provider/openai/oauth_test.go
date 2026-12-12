package openai_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
)

func jwt(payload string) string {
	return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".fixture"
}

func tokenBody(t *testing.T, w http.ResponseWriter, body map[string]any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Error(err)
	}
}

func TestOAuthPKCEExchangeUsesRegisteredPublicClient(t *testing.T) {
	var login provider.Login
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "auth.openai.com" || r.URL.Path != "/oauth/token" || r.Method != http.MethodPost ||
			r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.Header.Get("Authorization") != "" {
			t.Error("incorrect token exchange endpoint or encoding")
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
			return
		}
		if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("client_id") != "app_EMoamEEZ73f0CkXaXp7hrann" ||
			r.Form.Get("code") != "fixture-code+with&escaping" || r.Form.Get("code_verifier") != login.Verifier ||
			r.Form.Get("redirect_uri") != login.RedirectURI || r.Form.Has("client_secret") {
			t.Error("incorrect public-client authorization grant")
		}
		tokenBody(t, w, map[string]any{
			"access_token": jwt(`{"exp":4102444800}`), "refresh_token": "fixture-refresh",
			"id_token":   jwt(`{"https://api.openai.com/auth":{"chatgpt_account_id":"account-from-id"}}`),
			"token_type": "Bearer",
		})
	})
	var err error
	login, err = client.BeginOAuth("")
	if err != nil {
		t.Fatal(err)
	}
	authURL, err := url.Parse(login.URL)
	if err != nil {
		t.Fatal(err)
	}
	query := authURL.Query()
	digest := sha256.Sum256([]byte(login.Verifier))
	if authURL.Scheme != "https" || authURL.Host != "auth.openai.com" || authURL.Path != "/oauth/authorize" ||
		query.Get("response_type") != "code" || query.Get("client_id") != "app_EMoamEEZ73f0CkXaXp7hrann" ||
		query.Get("code_challenge_method") != "S256" ||
		query.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(digest[:]) ||
		query.Get("state") != login.State || login.State == "" || len(login.Verifier) < 43 ||
		query.Get("redirect_uri") != "http://localhost:1455/auth/callback" ||
		!strings.Contains(query.Get("scope"), "offline_access") {
		t.Fatal("invalid PKCE authorization transaction")
	}
	second, err := client.BeginOAuth("")
	if err != nil || second.State == login.State || second.Verifier == login.Verifier {
		t.Fatal("transactions must have independent state and PKCE secrets")
	}
	credential, err := client.ExchangeOAuth(t.Context(), login, "fixture-code+with&escaping")
	if err != nil {
		t.Fatal(err)
	}
	if credential.Mode != provider.OAuth || credential.AccountID != "account-from-id" ||
		credential.RefreshToken != "fixture-refresh" || !credential.ExpiresAt.Equal(time.Unix(4102444800, 0)) {
		t.Fatal("token response was not normalized")
	}
}

func TestOAuthRefreshPreservesOrRotatesRefreshToken(t *testing.T) {
	for _, rotation := range []string{"", "fixture-rotated"} {
		t.Run("rotation="+rotation, func(t *testing.T) {
			previous := provider.Credential{
				Mode: provider.OAuth, AccessToken: "fixture-old", RefreshToken: "fixture-refresh", AccountID: "fixture-account",
			}
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if r.Host != "auth.openai.com" || r.URL.Path != "/oauth/token" ||
					r.Header.Get("Content-Type") != "application/json" || body["grant_type"] != "refresh_token" ||
					body["refresh_token"] != previous.RefreshToken || body["client_id"] != "app_EMoamEEZ73f0CkXaXp7hrann" {
					t.Error("incorrect refresh grant")
				}
				tokenBody(t, w, map[string]any{
					"access_token": "fixture-new", "refresh_token": rotation, "expires_in": 3600,
				})
			})
			before := time.Now()
			got, err := client.RefreshOAuth(t.Context(), previous)
			after := time.Now()
			if err != nil {
				t.Fatal(err)
			}
			expected := previous.RefreshToken
			if rotation != "" {
				expected = rotation
			}
			if got.RefreshToken != expected || got.AccountID != previous.AccountID || got.AccessToken != "fixture-new" ||
				got.Mode != provider.OAuth || got.ExpiresAt.Before(before.Add(time.Hour)) || got.ExpiresAt.After(after.Add(time.Hour)) {
				t.Fatal("refresh lost identity, rotation or expiry")
			}
		})
	}
}

func TestOAuthRejectsTamperedTransactionsBeforeTransport(t *testing.T) {
	client := openai.New(&http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("invalid transaction reached token endpoint")
		return nil, errors.New("unexpected request")
	})})
	for _, redirect := range []string{"https://attacker.invalid/callback", "http://localhost:9999/auth/callback", "http://localhost:1455/other"} {
		if _, err := client.BeginOAuth(redirect); !errors.Is(err, provider.ErrInvalidInput) {
			t.Fatal("unregistered redirect accepted")
		}
	}
	for _, field := range []string{"state", "verifier", "URL", "redirect", "code"} {
		t.Run(field, func(t *testing.T) {
			login, err := client.BeginOAuth("")
			if err != nil {
				t.Fatal(err)
			}
			code := "fixture-code"
			switch field {
			case "state":
				login.State = strings.Repeat("a", 43)
			case "verifier":
				login.Verifier = strings.Repeat("b", 43)
			case "URL":
				login.URL = ""
			case "redirect":
				login.RedirectURI = "http://127.0.0.1:1455/auth/callback"
			case "code":
				code = ""
			}
			if _, err := client.ExchangeOAuth(t.Context(), login, code); !errors.Is(err, provider.ErrInvalidInput) {
				t.Fatalf("tampered transaction accepted: %v", err)
			}
		})
	}
}

func TestOAuthRejectsUnsafeTokenResponses(t *testing.T) {
	cases := []struct {
		name string
		body map[string]any
	}{
		{"missing access", map[string]any{"expires_in": 3600}},
		{"wrong type", map[string]any{"access_token": "fixture-access", "token_type": "MAC", "expires_in": 3600}},
		{"account switch", map[string]any{"access_token": jwt(`{"https://api.openai.com/auth":{"chatgpt_account_id":"other"}}`), "expires_in": 3600}},
		{"missing expiry", map[string]any{"access_token": "fixture-access"}},
		{"malformed expiry", map[string]any{"access_token": "fixture-access", "expires_in": "synthetic-secret-echo"}},
		{"FedRAMP", map[string]any{"access_token": jwt(`{"https://api.openai.com/auth":{"chatgpt_account_is_fedramp":true}}`), "expires_in": 3600}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) { tokenBody(t, w, tc.body) })
			got, err := client.RefreshOAuth(t.Context(), provider.Credential{
				Mode: provider.OAuth, RefreshToken: "fixture-refresh", AccountID: "fixture-account",
			})
			if err == nil || got.AccessToken != "" || strings.Contains(err.Error(), "synthetic-secret-echo") {
				t.Fatalf("unsafe token response accepted: %v", err)
			}
		})
	}
}

func TestOAuthHTTPErrorNeverExposesTokenEcho(t *testing.T) {
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		if _, err := io.WriteString(w, `{"error_description":"synthetic-secret-echo"}`); err != nil {
			t.Error(err)
		}
	})
	_, err := client.RefreshOAuth(t.Context(), provider.Credential{Mode: provider.OAuth, RefreshToken: "fixture-refresh"})
	if !errors.Is(err, provider.ErrAuthentication) || strings.Contains(err.Error(), "synthetic-secret-echo") {
		t.Fatalf("unsafe authentication error: %v", err)
	}
}
