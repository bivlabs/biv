package mcpoauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
)

type Source struct {
	vault   *credentials.Vault
	client  *http.Client
	openURL func(context.Context, string) error
	mu      sync.Mutex
	active  map[string]chan struct{}
}

func New(vault *credentials.Vault, openURL func(context.Context, string) error) *Source {
	return &Source{vault: vault, openURL: openURL, active: make(map[string]chan struct{}),
		client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}}
}

func (s *Source) acquire(ctx context.Context, resource string) (func(), error) {
	for {
		s.mu.Lock()
		current := s.active[resource]
		if current == nil {
			current = make(chan struct{})
			s.active[resource] = current
			s.mu.Unlock()
			return func() {
				s.mu.Lock()
				delete(s.active, resource)
				close(current)
				s.mu.Unlock()
			}, nil
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-current:
		}
	}
}

func (s *Source) Token(ctx context.Context, cfg mcpclient.Config) (string, error) {
	release, err := s.acquire(ctx, cfg.URL)
	if err != nil {
		return "", err
	}
	defer release()
	r, err := s.vault.LoadMCP(ctx, cfg.URL)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	u, err := endpoint(cfg.URL, true)
	if err != nil {
		return "", err
	}
	if r.ExpiresAt.IsZero() || r.ExpiresAt.After(time.Now().Add(30*time.Second)) {
		return r.AccessToken, nil
	}
	if r.RefreshToken == "" {
		return "", nil
	}
	if _, err := endpoint(r.TokenURL, loopback(u)); err != nil {
		return "", err
	}
	token, err := s.grant(ctx, r, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r.RefreshToken}})
	if errors.Is(err, errInvalidGrant) {
		return "", nil
	}
	return token, err
}

func (s *Source) KeepKey(ctx context.Context, resource string, key []byte) error {
	if _, err := endpoint(resource, true); err != nil {
		return err
	}
	release, err := s.acquire(ctx, resource)
	if err != nil {
		return err
	}
	defer release()
	return s.vault.SaveMCP(ctx, credentials.MCPCredential{Resource: resource, AccessToken: string(key), Kind: credentials.MCPKey})
}

func (s *Source) Authorize(ctx context.Context, cfg mcpclient.Config, headers []string, rejected string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if _, err := endpoint(cfg.URL, true); err != nil {
		return "", err
	}
	release, err := s.acquire(ctx, cfg.URL)
	if err != nil {
		return "", err
	}
	defer release()
	r, err := s.vault.LoadMCP(ctx, cfg.URL)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err == nil && r.AccessToken != rejected && (r.ExpiresAt.IsZero() || r.ExpiresAt.After(time.Now().Add(30*time.Second))) {
		return r.AccessToken, nil
	}
	if err == nil && r.Kind == credentials.MCPKey {
		return "", errors.New("the service did not accept the key it was given")
	}
	if s.openURL == nil {
		return "", errors.New("this service needs an interactive sign-in")
	}
	d, err := s.discover(ctx, cfg.URL, headers)
	if err != nil {
		return "", err
	}
	var random [32]byte
	rand.Read(random[:])
	verifier := base64.RawURLEncoding.EncodeToString(random[:])
	digest := sha256.Sum256([]byte(verifier))
	state := rand.Text()
	r = credentials.MCPCredential{Resource: cfg.URL, TokenURL: d.meta.TokenEndpoint}
	var redirect string
	code, err := authflow.LoopbackCode(ctx, state, d.meta.Issuer, d.meta.AuthorizationResponseIssParameterSupported, func(bound string) error {
		redirect = bound
		id, err := s.register(ctx, d, bound)
		if err != nil {
			return err
		}
		r.ClientID = id
		u, _ := url.Parse(d.meta.AuthorizationEndpoint)
		q := u.Query()
		q.Set("client_id", id)
		q.Set("response_type", "code")
		q.Set("redirect_uri", bound)
		q.Set("state", state)
		q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(digest[:]))
		q.Set("code_challenge_method", "S256")
		q.Set("resource", cfg.URL)
		if len(d.scopes) > 0 {
			q.Set("scope", strings.Join(d.scopes, " "))
		}
		u.RawQuery = q.Encode()
		if err := s.openURL(ctx, u.String()); err != nil {
			return errors.New("could not open the browser for sign-in")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return s.grant(ctx, r, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect}, "code_verifier": {verifier}})
}
