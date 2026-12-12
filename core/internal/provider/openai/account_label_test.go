package openai_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestOAuthKeepsOnlyAMaskedAccountLabel(t *testing.T) {
	email, other := "ab"+"cdef@example.com", "gh"+"ijkl@example.org"
	var body atomic.Pointer[map[string]any]
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) { tokenBody(t, w, *body.Load()) })
	answer := func(identity string) {
		b := map[string]any{
			"access_token":  jwt(`{"exp":4102444800,"https://api.openai.com/auth":{"chatgpt_account_id":"access-account"}}`),
			"refresh_token": "fixture-refresh",
		}
		if identity != "" {
			b["id_token"] = jwt(identity)
		}
		body.Store(&b)
	}

	answer(`{"email":"` + email + `","https://api.openai.com/auth":{"chatgpt_account_id":"access-account"}}`)
	login, err := client.BeginOAuth("http://127.0.0.1:1455/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.ExchangeOAuth(t.Context(), login, "fixture-code")
	if err != nil || got.AccountLabel != "ab•••@example.com" {
		t.Fatalf("label %q: %v", got.AccountLabel, err)
	}
	if raw, err := json.Marshal(got); err != nil || strings.Contains(string(raw), email) {
		t.Fatalf("the stored credential holds the raw e-mail: %v", err)
	}

	answer("")
	kept, err := client.RefreshOAuth(t.Context(), got)
	if err != nil || kept.AccountLabel != got.AccountLabel {
		t.Fatalf("a refresh without an e-mail changed the label to %q: %v", kept.AccountLabel, err)
	}
	answer(`{"email":"` + other + `"}`)
	renamed, err := client.RefreshOAuth(t.Context(), kept)
	if err != nil || renamed.AccountLabel != "gh•••@example.org" {
		t.Fatalf("a refresh with a new e-mail kept %q: %v", renamed.AccountLabel, err)
	}

	answer("")
	login, err = client.BeginOAuth("http://127.0.0.1:1455/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	bare, err := client.ExchangeOAuth(t.Context(), login, "fixture-code")
	if err != nil || bare.AccountLabel != provider.MaskAccount("access-account") || bare.AccountLabel == "access-account" {
		t.Fatalf("a sign-in without an e-mail is labelled %q: %v", bare.AccountLabel, err)
	}
}
