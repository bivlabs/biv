package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/cli"
)

func TestOAuthCallbackRequiresMatchingStateAndAcceptsOnlyOneResponse(t *testing.T) {
	backend := newLoginBackend()
	directory := loginService(t, backend)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var once sync.Once
	unblock := func() { once.Do(func() { close(backend.release) }) }
	defer unblock()
	var output, diagnostics bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- cli.Run(ctx, []string{"--data-dir", directory, "auth", "login", "--provider", "openai", "--browser=false", "--request-id", "cli-login"},
			cli.Streams{In: strings.NewReader("not an authorization code input"), Out: &output, Err: &diagnostics})
	}()
	var callback string
	select {
	case login := <-backend.started:
		callback = login.RedirectURI
	case <-ctx.Done():
		t.Fatal("CLI did not start the core-owned login")
	}
	respond := func(state, code string, want int) {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, callback+"?"+url.Values{"state": {state}, "code": {code}}.Encode(), nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_, readErr := io.Copy(io.Discard, response.Body)
		closeErr := response.Body.Close()
		if response.StatusCode != want || readErr != nil || closeErr != nil {
			t.Fatalf("callback returned %d, expected %d; read=%v close=%v", response.StatusCode, want, readErr, closeErr)
		}
	}
	respond("wrong", "private-callback-code", http.StatusBadRequest)
	if backend.exchanges.Load() != 0 {
		t.Fatal("wrong-state callback reached exchange")
	}
	respond("expected-state", "private-callback-code", http.StatusOK)
	select {
	case <-backend.exchanging:
	case <-ctx.Done():
		t.Fatal("accepted callback did not reach exchange")
	}
	respond("expected-state", "another-private-code", http.StatusConflict)
	unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("CLI did not observe login completion")
	}
	var info authflow.Info
	if err := json.Unmarshal(output.Bytes(), &info); err != nil || info.State != authflow.Completed || info.Result == nil ||
		!info.Result.Snapshot.Configured || backend.exchanges.Load() != 1 {
		t.Fatal("CLI did not receive one committed core login", err)
	}
	for _, secret := range []string{"private-login-token", "private-refresh-token", "private-callback-code", strings.Repeat("v", 43)} {
		if strings.Contains(output.String()+diagnostics.String(), secret) {
			t.Fatal("CLI exposed private login material")
		}
	}
}
