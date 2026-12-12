package openai

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
}

type tokenClaims struct {
	Expires int64  `json:"exp"`
	Email   string `json:"email"`
	Auth    struct {
		AccountID string `json:"chatgpt_account_id"`
		FedRAMP   bool   `json:"chatgpt_account_is_fedramp"`
	} `json:"https://api.openai.com/auth"`
}

func claims(token string) tokenClaims {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return tokenClaims{}
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return tokenClaims{}
	}
	var result tokenClaims
	if json.Unmarshal(payload, &result) != nil {
		return tokenClaims{}
	}
	return result
}

func (tokens tokenResponse) credential(previous provider.Credential) (provider.Credential, error) {
	if !headerValue(tokens.AccessToken) || tokens.TokenType != "" && !strings.EqualFold(tokens.TokenType, "Bearer") {
		return provider.Credential{}, provider.ErrAuthentication
	}
	access, identity := claims(tokens.AccessToken), claims(tokens.IDToken)
	if access.Auth.FedRAMP || identity.Auth.FedRAMP {
		return provider.Credential{}, provider.ErrAuthentication
	}
	account := identity.Auth.AccountID
	if account == "" {
		account = access.Auth.AccountID
	}
	if account == "" {
		account = previous.AccountID
	}
	if !headerValue(account) || previous.AccountID != "" && account != previous.AccountID {
		return provider.Credential{}, provider.ErrAuthentication
	}
	if identity.Auth.AccountID != "" && access.Auth.AccountID != "" && identity.Auth.AccountID != access.Auth.AccountID {
		return provider.Credential{}, provider.ErrAuthentication
	}
	refresh := tokens.RefreshToken
	if refresh == "" {
		refresh = previous.RefreshToken
	}
	if strings.TrimSpace(refresh) == "" {
		return provider.Credential{}, provider.ErrAuthentication
	}
	var expiry time.Time
	switch {
	case tokens.ExpiresIn > 0 && tokens.ExpiresIn <= int64((1<<63-1)/time.Second):
		expiry = time.Now().Add(time.Duration(tokens.ExpiresIn) * time.Second)
	case access.Expires > 0:
		expiry = time.Unix(access.Expires, 0)
	default:
		return provider.Credential{}, ErrProtocol
	}
	label := provider.MaskAccount(identity.Email)
	if label == "" {
		label = cmp.Or(previous.AccountLabel, provider.MaskAccount(account))
	}
	return provider.Credential{
		Mode: provider.OAuth, AccessToken: tokens.AccessToken,
		RefreshToken: refresh, AccountID: account, AccountLabel: label, ExpiresAt: expiry,
	}, nil
}
