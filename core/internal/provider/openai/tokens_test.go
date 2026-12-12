package openai_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestOAuthExchangeExtractsAccountFromAccessToken(t *testing.T) {
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		tokenBody(t, w, map[string]any{
			"access_token":  jwt(`{"exp":4102444800,"https://api.openai.com/auth":{"chatgpt_account_id":"access-account"}}`),
			"refresh_token": "fixture-refresh",
		})
	})
	login, err := client.BeginOAuth("http://127.0.0.1:1455/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.ExchangeOAuth(t.Context(), login, "fixture-code")
	if err != nil || got.AccountID != "access-account" || got.Mode != provider.OAuth {
		t.Fatalf("access-token account extraction failed: %v", err)
	}
}

func TestOAuthExchangeRejectsMissingOrConflictingAccounts(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing", true: "conflicting"}[conflict], func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				body := map[string]any{
					"access_token": "fixture-access", "refresh_token": "fixture-refresh", "expires_in": 3600,
				}
				if conflict {
					body["access_token"] = jwt(`{"https://api.openai.com/auth":{"chatgpt_account_id":"access-account"}}`)
					body["id_token"] = jwt(`{"https://api.openai.com/auth":{"chatgpt_account_id":"different-account"}}`)
				}
				tokenBody(t, w, body)
			})
			login, err := client.BeginOAuth("")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.ExchangeOAuth(t.Context(), login, "fixture-code"); !errors.Is(err, provider.ErrAuthentication) {
				t.Fatalf("invalid account binding accepted: %v", err)
			}
		})
	}
}

func TestOAuthCancellationStopsTokenBodyRead(t *testing.T) {
	started := make(chan struct{})
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
		}
		close(started)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.RefreshOAuth(ctx, provider.Credential{Mode: provider.OAuth, RefreshToken: "fixture-refresh"})
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("token request never started")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("token request lost cancellation: %v", err)
	}
}
