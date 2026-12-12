package credentials

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestInvalidBoundariesDoNotTouchStorage(t *testing.T) {
	for _, pair := range []struct {
		name provider.Name
		mode provider.AuthMode
	}{
		{"../outside", provider.APIKey},
		{"", provider.APIKey},
		{provider.OpenAI, "../outside"},
		{provider.Anthropic, ""},
	} {
		v, native := testVault(t)
		_, loadErr := v.Load(t.Context(), pair.name, pair.mode)
		saveErr := v.Save(t.Context(), pair.name, provider.Credential{Mode: pair.mode, AccessToken: "synthetic"})
		deleteErr := v.Delete(t.Context(), pair.name, pair.mode)
		_, statusErr := v.Configured(pair.name, pair.mode)
		for _, err := range []error{loadErr, saveErr, deleteErr, statusErr} {
			if !errors.Is(err, provider.ErrInvalidInput) {
				t.Fatalf("invalid boundary was accepted: %v", err)
			}
		}
		if _, err := os.Stat(v.dir); !errors.Is(err, os.ErrNotExist) || native.calls != 0 {
			t.Fatal("invalid input touched storage")
		}
	}
}

func TestInvalidCredentialFieldsAreRejected(t *testing.T) {
	for _, c := range []provider.Credential{
		{Mode: provider.APIKey},
		{Mode: provider.APIKey, AccessToken: " \t"},
		{Mode: provider.APIKey, AccessToken: "synthetic", RefreshToken: "synthetic"},
		{Mode: provider.APIKey, AccessToken: "synthetic", AccountID: "synthetic"},
		{Mode: provider.APIKey, AccessToken: "synthetic", ExpiresAt: time.Unix(1, 0)},
		{Mode: provider.OAuth, AccessToken: "\xff"},
		{Mode: provider.OAuth, AccessToken: "synthetic", RefreshToken: "\xff"},
		{Mode: provider.OAuth, AccessToken: "synthetic", AccountID: "\xff"},
		{Mode: provider.OAuth, AccessToken: strings.Repeat("x", maxRecordSize)},
		{Mode: provider.OAuth, AccessToken: "synthetic", ExpiresAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)},
	} {
		v, native := testVault(t)
		if err := v.Save(t.Context(), provider.OpenAI, c); !errors.Is(err, provider.ErrInvalidInput) {
			t.Fatalf("invalid fields were accepted: %v", err)
		}
		if native.calls != 0 {
			t.Fatal("invalid fields accessed Keychain")
		}
	}
}

func TestMalformedEnvelopeRejectedBeforeKeychain(t *testing.T) {
	for _, raw := range [][]byte{
		nil,
		[]byte("plaintext"),
		append([]byte(recordHeader), make([]byte, 27)...),
		make([]byte, maxRecordSize+1),
		append([]byte("BIV\x00\x02"), make([]byte, 28)...),
	} {
		v, native, _ := savedVault(t)
		before := native.calls
		if err := os.WriteFile(filepath.Join(v.dir, "openai-oauth.credential"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth); !errors.Is(err, errRecord) {
			t.Fatal("malformed envelope was accepted")
		}
		if native.calls != before {
			t.Fatal("malformed envelope accessed Keychain")
		}
	}
}

func TestAuthenticatedMalformedRecordsAreRejectedWithoutLeaking(t *testing.T) {
	for _, plain := range []string{
		`null`,
		`{"mode":"oauth","access_token":""}`,
		`{"mode":"oauth","access_token":"fixture","expires_at":"sensitive-invalid-date"}`,
		`{"mode":"oauth","access_token":"fixture","unknown":"sensitive-field"}`,
		`{"mode":"oauth","access_token":"first","access_token":"second"}`,
		`{"mode":"oauth","access_token":"fixture"}{}`,
		`{"mode":"api-key","access_token":"fixture","expires_at":"0001-01-01T00:00:00Z"}`,
	} {
		v, _, _ := savedVault(t)
		root, err := v.open(false)
		if err != nil {
			t.Fatal(err)
		}
		key, err := v.masterKey(t.Context(), root, false)
		if err != nil {
			t.Fatal(err)
		}
		aead, err := recordCipher(key)
		if err != nil {
			t.Fatal(err)
		}
		data := append([]byte(recordHeader), aead.Seal(nil, nil, []byte(plain), recordBinding(root, "openai-oauth.credential"))...)
		if err := root.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(v.dir, "openai-oauth.credential"), data, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth)
		if !errors.Is(err, errRecord) || got != (provider.Credential{}) {
			t.Fatal("malformed authenticated payload was accepted")
		}
		if strings.Contains(err.Error(), "sensitive") || strings.Contains(err.Error(), "fixture") {
			t.Fatal("malformed record error exposed payload")
		}
	}
}

func TestCiphertextTamperingAndRecordSubstitutionAreRejected(t *testing.T) {
	for _, target := range []string{"openai-oauth.credential", "anthropic-oauth.credential", "openai-api-key.credential"} {
		t.Run(target, func(t *testing.T) {
			v, _, _ := savedVault(t)
			data, err := os.ReadFile(filepath.Join(v.dir, "openai-oauth.credential"))
			if err != nil {
				t.Fatal(err)
			}
			name, mode := provider.OpenAI, provider.OAuth
			switch target {
			case "openai-oauth.credential":
				data[len(data)-1] ^= 1
			case "anthropic-oauth.credential":
				name = provider.Anthropic
			case "openai-api-key.credential":
				mode = provider.APIKey
			}
			if err := os.WriteFile(filepath.Join(v.dir, target), data, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := v.Load(t.Context(), name, mode); !errors.Is(err, errRecord) {
				t.Fatal("tampering or provider/mode substitution was accepted")
			}
		})
	}
}

func TestCancelledOperationsDoNotTouchStorage(t *testing.T) {
	v, native := testVault(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, loadErr := v.Load(ctx, provider.OpenAI, provider.APIKey)
	saveErr := v.Save(ctx, provider.OpenAI, sampleCredential(provider.APIKey))
	deleteErr := v.Delete(ctx, provider.OpenAI, provider.APIKey)
	for _, err := range []error{loadErr, saveErr, deleteErr} {
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation was not preserved: %v", err)
		}
	}
	if _, err := os.Stat(v.dir); !errors.Is(err, os.ErrNotExist) || native.calls != 0 {
		t.Fatal("cancelled operation touched storage")
	}
}
