package access

import (
	"errors"
	"fmt"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	Set              = "set"
	Delete           = "delete"
	NotConfigured    = "not_configured"
	Unverified       = "unverified"
	RefreshVerified  = "refresh_verified"
	ReauthRequired   = "reauth_required"
	RecoveryRequired = "recovery_required"
)

var (
	ErrInUse            = errors.New("authentication binding is in use")
	ErrRevisionConflict = errors.New("authentication revision conflict")
	ErrRequestConflict  = errors.New("authentication request ID conflict")
	ErrBindingMismatch  = errors.New("authentication binding mismatch")
	ErrRecoveryRequired = errors.New("authentication recovery required")
	ErrClosed           = errors.New("authentication manager is closed")
	ErrUnsafeStore      = errors.New("authentication store requires private owned files")
	ErrStoreInUse       = errors.New("authentication store is already open")
	ErrStateFull        = errors.New("authentication control store is full")
)

type InUseError struct{ Count int }

func (e *InUseError) Error() string {
	return fmt.Sprintf("authentication binding is in use by %d active operations", e.Count)
}
func (e *InUseError) Unwrap() error { return ErrInUse }

type Config struct {
	Directory string
	Vault     Vault
	Backends  map[provider.Name]provider.Backend
}

type Snapshot struct {
	Provider       provider.Name     `json:"provider"`
	Mode           provider.AuthMode `json:"mode"`
	Configured     bool              `json:"configured"`
	BindingID      string            `json:"binding_id,omitempty"`
	Revision       uint64            `json:"revision"`
	AuthState      string            `json:"auth_state"`
	ExpiresAt      *time.Time        `json:"expires_at,omitempty"`
	LastVerifiedAt *time.Time        `json:"last_verified_at,omitempty"`
	ActiveUses     int               `json:"active_uses"`
}

type ChangeInput struct {
	RequestID        string
	Provider         provider.Name
	Mode             provider.AuthMode
	ExpectedRevision uint64
	Operation        string
	Credential       provider.Credential
}

type Receipt struct {
	RequestID          string   `json:"request_id"`
	Operation          string   `json:"operation"`
	Snapshot           Snapshot `json:"snapshot"`
	ProviderRevocation string   `json:"provider_revocation"`
}

func validRoute(name provider.Name, mode provider.AuthMode) bool {
	return (name == provider.OpenAI || name == provider.Anthropic) && (mode == provider.OAuth || mode == provider.APIKey)
}
func routeKey(name provider.Name, mode provider.AuthMode) string {
	return string(name) + "/" + string(mode)
}

func validRequestID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func copySnapshot(s Snapshot) Snapshot {
	if s.ExpiresAt != nil {
		value := *s.ExpiresAt
		s.ExpiresAt = &value
	}
	if s.LastVerifiedAt != nil {
		value := *s.LastVerifiedAt
		s.LastVerifiedAt = &value
	}
	return s
}
func copyReceipt(r Receipt) Receipt { r.Snapshot = copySnapshot(r.Snapshot); return r }

func newSnapshot(name provider.Name, mode provider.AuthMode, configured bool) Snapshot {
	s := Snapshot{Provider: name, Mode: mode, Configured: configured, AuthState: NotConfigured}
	if configured {
		s.BindingID, s.Revision, s.AuthState = randomID(), 1, Unverified
	}
	return s
}
