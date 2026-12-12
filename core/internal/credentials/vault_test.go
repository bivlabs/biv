package credentials

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestVaultPersistsEachProviderAndMode(t *testing.T) {
	v, native := testVault(t)
	for _, name := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
			t.Run(string(name)+"/"+string(mode), func(t *testing.T) {
				want := sampleCredential(mode)
				if err := v.Save(t.Context(), name, want); err != nil {
					t.Fatal(err)
				}
				reopened := New(v.dir)
				reopened.run = native.run
				got, err := reopened.Load(t.Context(), name, mode)
				if err != nil || got != want {
					t.Fatalf("credential roundtrip failed: %v", err)
				}
				file, err := recordName(name, mode)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(filepath.Join(v.dir, file))
				if err != nil {
					t.Fatal(err)
				}
				for _, secret := range []string{want.AccessToken, want.RefreshToken, want.AccountID} {
					if secret != "" && bytes.Contains(raw, []byte(secret)) {
						t.Fatal("plaintext persisted")
					}
				}
				for path, mode := range map[string]os.FileMode{v.dir: 0700, filepath.Join(v.dir, file): 0600} {
					info, err := os.Stat(path)
					if err != nil || info.Mode().Perm() != mode {
						t.Fatalf("private permissions were not preserved: %v", err)
					}
				}
			})
		}
	}
	if native.calls != 0 || !keyFileExists(t, v) {
		t.Fatal("one vault must keep one key file and no Keychain item")
	}
}

func TestOverwriteReplacesInodeAndPreservesOtherModes(t *testing.T) {
	v, _, previous := savedVault(t)
	path := filepath.Join(v.dir, "openai-oauth.credential")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	old, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	apiKey := sampleCredential(provider.APIKey)
	if err := v.Save(t.Context(), provider.OpenAI, apiKey); err != nil {
		t.Fatal(err)
	}
	next := sampleCredential(provider.OAuth)
	if err := v.Save(t.Context(), provider.OpenAI, next); err != nil {
		t.Fatal(err)
	}
	oldData := make([]byte, len(before))
	if _, err := old.ReadAt(oldData, 0); err != nil || !bytes.Equal(oldData, before) {
		t.Fatal("overwrite changed the already-open record")
	}
	got, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth)
	if err != nil || got != next || got == previous {
		t.Fatalf("overwrite did not load the replacement: %v", err)
	}
	got, err = v.Load(t.Context(), provider.OpenAI, provider.APIKey)
	if err != nil || got != apiKey {
		t.Fatalf("overwrite changed another authentication mode: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Save(t.Context(), provider.OpenAI, next); err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(path)
	if err != nil || bytes.Equal(after, again) {
		t.Fatal("repeated save reused ciphertext/nonce")
	}
	entries, err := os.ReadDir(v.dir)
	if err != nil || len(entries) != 4 {
		t.Fatal("save left unexpected temporary files")
	}
}

func TestMissingAndStatusNeverAccessKeychain(t *testing.T) {
	v, native := testVault(t)
	if _, err := v.Load(t.Context(), provider.OpenAI, provider.APIKey); !errors.Is(err, provider.ErrCredentials) {
		t.Fatalf("missing record did not return ErrCredentials: %v", err)
	}
	if configured, err := v.Configured(provider.OpenAI, provider.APIKey); err != nil || configured {
		t.Fatalf("absent vault status was not false: %v", err)
	}
	if err := v.Delete(t.Context(), provider.OpenAI, provider.APIKey); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(v.dir); !errors.Is(err, os.ErrNotExist) || native.calls != 0 {
		t.Fatal("read-only/absent operations created storage or accessed Keychain")
	}
	if err := v.Save(t.Context(), provider.OpenAI, sampleCredential(provider.APIKey)); err != nil {
		t.Fatal(err)
	}
	v.run = noKeychain(t)
	if _, err := v.Load(t.Context(), provider.Anthropic, provider.OAuth); !errors.Is(err, provider.ErrCredentials) {
		t.Fatal("missing mode did not return ErrCredentials")
	}
	if err := os.WriteFile(filepath.Join(v.dir, "openai-api-key.credential"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if configured, err := v.Configured(provider.OpenAI, provider.APIKey); err != nil || !configured {
		t.Fatalf("presence-only status tried to verify contents: %v", err)
	}
	for range 2 {
		if err := v.Delete(t.Context(), provider.OpenAI, provider.APIKey); err != nil {
			t.Fatal(err)
		}
	}
	if configured, err := v.Configured(provider.OpenAI, provider.APIKey); err != nil || configured {
		t.Fatalf("logout retained the credential: %v", err)
	}
	if !keyFileExists(t, v) || native.calls != 0 {
		t.Fatal("logout removed the shared master key")
	}
}

func TestIndependentVaultsHaveDifferentKeys(t *testing.T) {
	first, _, c := savedVault(t)
	second := New(filepath.Join(t.TempDir(), "other"))
	second.run = noKeychain(t)
	if err := second.Save(t.Context(), provider.OpenAI, c); err != nil {
		t.Fatal(err)
	}
	firstKey, err := os.ReadFile(filepath.Join(first.dir, keyFileName))
	if err != nil {
		t.Fatal(err)
	}
	secondKey, err := os.ReadFile(filepath.Join(second.dir, keyFileName))
	if err != nil || bytes.Equal(firstKey, secondKey) {
		t.Fatal("distinct vaults reused a key")
	}
	data, err := os.ReadFile(filepath.Join(first.dir, "openai-oauth.credential"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(second.dir, "openai-oauth.credential"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Load(t.Context(), provider.OpenAI, provider.OAuth); !errors.Is(err, errRecord) {
		t.Fatal("a copied record was accepted in another vault")
	}
}
