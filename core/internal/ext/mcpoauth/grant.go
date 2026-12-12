package mcpoauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/credentials"
)

var errInvalidGrant = errors.New("the sign-in grant is no longer valid")

func (s *Source) grant(ctx context.Context, r credentials.MCPCredential, form url.Values) (string, error) {
	form.Set("resource", r.Resource)
	form.Set("client_id", r.ClientID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", errors.New("invalid sign-in token endpoint")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("could not reach the sign-in token endpoint")
	}
	defer resp.Body.Close()
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	defer clear(b)
	var token struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Type    string `json:"token_type"`
		Seconds *int64 `json:"expires_in"`
		Error   string `json:"error"`
	}
	if err != nil || len(b) > limit || json.Unmarshal(b, &token) != nil {
		return "", errors.New("invalid sign-in token response")
	}
	if resp.StatusCode == http.StatusBadRequest && token.Error == "invalid_grant" {
		return "", errInvalidGrant
	}
	if resp.StatusCode != http.StatusOK || token.Error != "" || !strings.EqualFold(token.Type, "Bearer") ||
		token.Access == "" || strings.IndexFunc(token.Access, func(r rune) bool { return r < 0x21 || r > 0x7e }) >= 0 {
		return "", errors.New("the service did not issue a bearer token")
	}
	r.AccessToken = token.Access
	if token.Refresh != "" {
		r.RefreshToken = token.Refresh
	}
	r.ExpiresAt = time.Time{}
	if token.Seconds != nil {
		if *token.Seconds < 0 || *token.Seconds > int64((1<<63-1)/time.Second) {
			return "", errors.New("invalid sign-in token lifetime")
		}
		r.ExpiresAt = time.Now().UTC().Add(time.Duration(*token.Seconds) * time.Second)
	}
	if err := s.vault.SaveMCP(ctx, r); err != nil {
		return "", err
	}
	return r.AccessToken, nil
}
