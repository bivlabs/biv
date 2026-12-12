package authflow

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"
)

func LoopbackCode(ctx context.Context, state, issuer string, requireIssuer bool, begin func(string) error) (string, error) {
	listener, redirect, err := bindRedirect("http://127.0.0.1:0/callback")
	if err != nil {
		return "", err
	}
	callback, _ := url.Parse(redirect)
	codes := make(chan string, 1)
	var once sync.Once
	server := &http.Server{ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second,
		IdleTimeout: 5 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			q, valid := callbackQuery(r, callback, state)
			if !valid || len(q["iss"]) > 1 || ((q.Has("iss") || requireIssuer) && q.Get("iss") != issuer) {
				http.Error(w, "Invalid sign-in response.", http.StatusBadRequest)
				return
			}
			accepted := false
			once.Do(func() {
				accepted = true
				_, _ = io.WriteString(w, "Sign-in response received. You can close this tab.")
				_ = http.NewResponseController(w).Flush()
				codes <- q.Get("code")
			})
			if !accepted {
				http.Error(w, "This sign-in response was already received.", http.StatusConflict)
			}
		})}
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(listener) }()
	defer func() { _ = server.Close(); <-done }()
	if err := begin(redirect); err != nil {
		return "", err
	}
	select {
	case code := <-codes:
		if code == "" {
			return "", errors.New("sign-in was declined")
		}
		return code, nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-done:
		return "", ErrCallbackUnavailable
	}
}
