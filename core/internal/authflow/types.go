package authflow

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
)

type State string

const (
	Queued                State = "queued"
	AwaitingAuthorization State = "awaiting_authorization"
	Exchanging            State = "exchanging"
	Completed             State = "completed"
	Failed                State = "failed"
	Cancelled             State = "cancelled"
	Expired               State = "expired"
	Interrupted           State = "interrupted"
)

func (s State) Terminal() bool {
	return s == Completed || s == Failed || s == Cancelled || s == Expired || s == Interrupted
}

var (
	ErrInvalid             = errors.New("invalid login request")
	ErrConflict            = errors.New("login request conflict")
	ErrActive              = errors.New("provider login already active")
	ErrUnsupported         = errors.New("unsupported_provider_flow")
	ErrCallbackUnavailable = errors.New("callback_unavailable")
	ErrNotFound            = errors.New("login not found")
	ErrClosed              = errors.New("login manager is closed")
	ErrRecovery            = errors.New("login recovery required")
	ErrUnsafeStore         = errors.New("login store requires private owned files")
	ErrStoreInUse          = errors.New("login store is already open")
	ErrFull                = errors.New("login receipt store is full")
)

type Config struct {
	Directory string
	Access    *access.Manager
	Backends  map[provider.Name]provider.Backend
	Redirects map[provider.Name]string
	OpenURL   func(context.Context, string) error
}

type StartRequest struct {
	RequestID            string        `json:"request_id"`
	Provider             provider.Name `json:"provider"`
	ExpectedAuthRevision uint64        `json:"expected_auth_revision"`
	ClientID             string        `json:"client_id,omitempty"`
	OpenBrowser          bool          `json:"-"`
}

type Info struct {
	LoginID          string          `json:"login_id"`
	Provider         provider.Name   `json:"provider"`
	State            State           `json:"state"`
	ExpiresAt        time.Time       `json:"expires_at"`
	Sequence         uint64          `json:"sequence"`
	AuthorizationURL string          `json:"authorization_url,omitempty"`
	SanitizedError   string          `json:"sanitized_error,omitempty"`
	Result           *access.Receipt `json:"result,omitempty"`
	Browser          string          `json:"browser,omitempty"`
}

type Event struct {
	Sequence uint64 `json:"sequence"`
	Info     Info   `json:"info"`
}

type record struct {
	ClientID string       `json:"client_id"`
	Request  StartRequest `json:"request"`
	Info     Info         `json:"info"`
	Events   []Event      `json:"events"`
}

type transaction struct {
	record       record
	gate         sync.Mutex
	login        provider.Login
	ctx          context.Context
	cancel       context.CancelFunc
	server       *http.Server
	changed      chan struct{}
	browserTried bool
}
