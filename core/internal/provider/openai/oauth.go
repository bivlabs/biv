package openai

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (c *Client) BeginOAuth(redirect string) (provider.Login, error) {
	if redirect == "" {
		redirect = BrowserRedirectURI
	}
	if !validRedirect(redirect) {
		return provider.Login{}, provider.ErrInvalidInput
	}
	verifier, challenge, state := provider.PKCE()
	login := provider.Login{State: state, Verifier: verifier, RedirectURI: redirect}
	login.URL = authorizationURL(login, challenge)
	return login, nil
}

func authorizationURL(login provider.Login, challenge string) string {
	values := url.Values{
		"response_type": {"code"}, "client_id": {clientID},
		"redirect_uri": {login.RedirectURI}, "scope": {"openid profile email offline_access"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
		"state": {login.State}, "id_token_add_organizations": {"true"},
		"codex_cli_simplified_flow": {"true"}, "originator": {originator},
	}
	return provider.OpenAIAuthOrigin + "/oauth/authorize?" + values.Encode()
}

func validRedirect(redirect string) bool {
	return redirect == BrowserRedirectURI || redirect == "http://127.0.0.1:1455/auth/callback"
}

func (c *Client) ExchangeOAuth(ctx context.Context, login provider.Login, code string) (provider.Credential, error) {
	if !validRedirect(login.RedirectURI) || !pkceValue(login.Verifier) || login.State == "" || strings.TrimSpace(code) == "" {
		return provider.Credential{}, provider.ErrInvalidInput
	}
	digest := sha256.Sum256([]byte(login.Verifier))
	if login.URL != authorizationURL(login, base64.RawURLEncoding.EncodeToString(digest[:])) {
		return provider.Credential{}, provider.ErrInvalidInput
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "client_id": {clientID},
		"redirect_uri": {login.RedirectURI}, "code": {code}, "code_verifier": {login.Verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return provider.Credential{}, provider.ErrInvalidInput
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokens, err := c.tokens(req)
	if err != nil {
		return provider.Credential{}, err
	}
	return tokens.credential(provider.Credential{Mode: provider.OAuth})
}

func (c *Client) RefreshOAuth(ctx context.Context, previous provider.Credential) (provider.Credential, error) {
	if previous.Mode != provider.OAuth || strings.TrimSpace(previous.RefreshToken) == "" {
		return provider.Credential{}, provider.ErrCredentials
	}
	body, err := json.Marshal(struct {
		GrantType    string `json:"grant_type"`
		ClientID     string `json:"client_id"`
		RefreshToken string `json:"refresh_token"`
	}{"refresh_token", clientID, previous.RefreshToken})
	if err != nil {
		return provider.Credential{}, provider.ErrInvalidInput
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, bytes.NewReader(body))
	if err != nil {
		return provider.Credential{}, provider.ErrInvalidInput
	}
	req.Header.Set("Content-Type", "application/json")
	tokens, err := c.tokens(req)
	if err != nil {
		return provider.Credential{}, err
	}
	return tokens.credential(previous)
}

func pkceValue(value string) bool {
	if len(value) < 43 || len(value) > 128 {
		return false
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", c)) {
			return false
		}
	}
	return true
}
