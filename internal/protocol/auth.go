package protocol

import (
	"errors"
	"time"
)

const ClaudeCodeRouteFeature = "runtime.claude-code-route.v1"

var ErrAuthInput = errors.New("invalid auth request")

type AuthEntry struct {
	Provider           string     `json:"provider"`
	Mode               string     `json:"mode"`
	Configured         bool       `json:"configured"`
	BindingID          string     `json:"binding_id,omitempty"`
	Revision           uint64     `json:"revision"`
	AuthState          string     `json:"auth_state"`
	ExpiresAt          *time.Time `json:"expires_at,omitempty"`
	LastVerifiedAt     *time.Time `json:"last_verified_at,omitempty"`
	AffectedActiveWork *int       `json:"affected_active_work_count,omitempty"`
	SignInCommand      string     `json:"sign_in_command,omitempty"`
	Code               string     `json:"code,omitempty"`
}

type AuthSnapshot struct {
	Provider       string     `json:"provider"`
	Mode           string     `json:"mode"`
	Configured     bool       `json:"configured"`
	BindingID      string     `json:"binding_id,omitempty"`
	Revision       uint64     `json:"revision"`
	AuthState      string     `json:"auth_state"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	LastVerifiedAt *time.Time `json:"last_verified_at,omitempty"`
	ActiveUses     int        `json:"active_uses"`
}

type AuthReceipt struct {
	RequestID          string       `json:"request_id"`
	Operation          string       `json:"operation"`
	Snapshot           AuthSnapshot `json:"snapshot"`
	ProviderRevocation string       `json:"provider_revocation"`
}

type AuthDelete struct {
	RequestID            string `json:"request_id"`
	ExpectedAuthRevision uint64 `json:"expected_auth_revision"`
}

type LoginStart struct {
	RequestID            string `json:"request_id"`
	Provider             string `json:"provider"`
	ExpectedAuthRevision uint64 `json:"expected_auth_revision"`
	ClientID             string `json:"client_id,omitempty"`
	OpenBrowser          bool   `json:"open_browser,omitempty"`
}

type LoginInfo struct {
	LoginID          string       `json:"login_id"`
	Provider         string       `json:"provider"`
	State            string       `json:"state"`
	ExpiresAt        time.Time    `json:"expires_at"`
	Sequence         uint64       `json:"sequence"`
	AuthorizationURL string       `json:"authorization_url,omitempty"`
	SanitizedError   string       `json:"sanitized_error,omitempty"`
	Result           *AuthReceipt `json:"result,omitempty"`
	Browser          string       `json:"browser,omitempty"`
}

func (i LoginInfo) Terminal() bool {
	switch i.State {
	case "completed", "failed", "cancelled", "expired", "interrupted":
		return true
	default:
		return false
	}
}

type LoginEvent struct {
	Sequence uint64    `json:"sequence"`
	Info     LoginInfo `json:"info"`
}

func ValidateAuthID(id string) error {
	if len(id) == 0 || len(id) > 128 {
		return ErrAuthInput
	}
	for _, ch := range id {
		if ch != '-' && ch != '_' && (ch < 'a' || ch > 'z') &&
			(ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') {
			return ErrAuthInput
		}
	}
	return nil
}

func ValidateAuthRoute(provider, mode string) error {
	if (provider != "openai" && provider != "anthropic") || (mode != "api-key" && mode != "oauth") {
		return ErrAuthInput
	}
	return nil
}
