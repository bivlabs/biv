package authflow

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
)

func bindRedirect(raw string) (net.Listener, string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || (u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1") ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path == "" ||
		u.RawPath != "" || u.Opaque != "" {
		return nil, "", ErrUnsupported
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		return nil, "", ErrUnsupported
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.FormatUint(port, 10)))
	if err != nil {
		return nil, "", ErrCallbackUnavailable
	}
	u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
	return listener, u.String(), nil
}

func (m *Manager) beginLocked(t *transaction, backend provider.Backend, redirect string) error {
	listener, bound, err := bindRedirect(redirect)
	if err != nil {
		return err
	}
	login, err := backend.BeginOAuth(bound)
	if err != nil || login.RedirectURI != bound || login.State == "" ||
		len(login.State) > 256 || login.Verifier == "" || len(login.Verifier) > 256 ||
		login.URL == "" || len(login.URL) > 16<<10 {
		_ = listener.Close()
		return ErrUnsupported
	}
	t.login = login
	if err := m.transitionLocked(t, AwaitingAuthorization, ""); err != nil {
		_ = listener.Close()
		t.cancel()
		return err
	}
	codes := make(chan string, 1)
	callbackURL, _ := url.Parse(bound)
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 16 << 10,
		ErrorLog: log.New(io.Discard, "", 0),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			var language string
			if m.PageLanguage != nil {
				if active, err := m.PageLanguage(r.Context()); err == nil {
					language = active
				}
			}
			q, valid := callbackQuery(r, callbackURL, login.State)
			if !valid {
				writePage(w, http.StatusBadRequest, pageInvalid, language)
				return
			}
			code, refused := q.Get("code"), q.Has("error")
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.closed || m.failed || t.ctx.Err() != nil || t.record.Info.State != AwaitingAuthorization {
				writePage(w, http.StatusConflict, pageInvalid, language)
				return
			}
			state := pageAccepted
			if refused {
				reason := authorizationReason(q.Get("error"))
				state = pageFailed
				if reason == "authorization_denied" {
					state = pageCancelled
				}
				if m.transitionLocked(t, Failed, reason) != nil {
					writePage(w, http.StatusServiceUnavailable, pageUnsaved, language)
					return
				}
			} else {
				if m.transitionLocked(t, Exchanging, "") != nil {
					writePage(w, http.StatusServiceUnavailable, pageUnsaved, language)
					return
				}
			}
			writePage(w, http.StatusOK, state, language)
			_ = http.NewResponseController(w).Flush()
			if refused {
				m.stopLocked(t)
			} else {
				codes <- code
			}
		})}
	t.server = server
	m.workers.Add(3)
	go func() {
		defer m.workers.Done()
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.cancel()
		}
	}()
	go func() {
		defer m.workers.Done()
		<-t.ctx.Done()
		_ = server.Close()
		t.gate.Lock()
		defer t.gate.Unlock()
		m.mu.Lock()
		defer m.mu.Unlock()
		if !t.record.Info.State.Terminal() {
			state, reason := Interrupted, "unconfirmed"
			if errors.Is(t.ctx.Err(), context.DeadlineExceeded) {
				state, reason = Expired, "expired"
			}
			_ = m.transitionLocked(t, state, reason)
		}
		m.stopLocked(t)
	}()
	go func() {
		defer m.workers.Done()
		select {
		case code := <-codes:
			if t.ctx.Err() != nil {
				return
			}
			credential, err := backend.ExchangeOAuth(t.ctx, login, code)
			code = ""
			m.finish(t, credential, err)
		case <-t.ctx.Done():
		}
	}()
	return nil
}

func callbackQuery(r *http.Request, callback *url.URL, state string) (url.Values, bool) {
	if r.Method != http.MethodGet || r.URL.Path != callback.Path || r.URL.RawPath != "" ||
		r.Host != callback.Host || len(r.URL.RawQuery) > 16<<10 {
		return nil, false
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["state"]) != 1 ||
		subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 ||
		len(q["code"]) > 1 || len(q["error"]) > 1 {
		return nil, false
	}
	code := q.Get("code")
	return q, (q.Has("error") && q.Get("error") != "" && !q.Has("code")) ||
		(!q.Has("error") && strings.TrimSpace(code) != "" && !strings.ContainsAny(code, "#\r\n") && len(code) <= 8192)
}

func (m *Manager) finish(t *transaction, credential provider.Credential, exchangeErr error) {
	t.gate.Lock()
	defer t.gate.Unlock()
	m.mu.Lock()
	if t.record.Info.State != Exchanging || t.ctx.Err() != nil || m.failed || m.closed {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	reason := ""
	var result *access.Receipt
	if exchangeErr != nil {
		reason = "exchange_failed"
	} else {
		receipt, err := m.access.Change(t.ctx, access.ChangeInput{
			RequestID: changeID(t.record.Info.LoginID), Provider: t.record.Request.Provider, Mode: provider.OAuth,
			ExpectedRevision: t.record.Request.ExpectedAuthRevision, Operation: access.Set, Credential: credential})
		if err == nil {
			result = &receipt
		} else {
			switch {
			case errors.Is(err, access.ErrRevisionConflict):
				reason = "revision_conflict"
			case errors.Is(err, access.ErrInUse):
				reason = "auth_in_use"
			default:
				reason = "recovery_required"
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked(t)
	if result != nil {
		t.record.Info.Result = result
		_ = m.transitionLocked(t, Completed, "")
	} else if reason == "recovery_required" {
		_ = m.transitionLocked(t, Interrupted, reason)
	} else {
		_ = m.transitionLocked(t, Failed, reason)
	}
}

func (m *Manager) stopLocked(t *transaction) {
	t.cancel()
	if t.server != nil {
		_ = t.server.Close()
		t.server = nil
	}
	t.login = provider.Login{}
}
