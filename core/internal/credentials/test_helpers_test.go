package credentials

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

type fakeSecurity struct {
	mu        sync.Mutex
	items     map[string]string
	calls     int
	commands  [][]string
	deleteErr error
}

func testVault(t *testing.T) (*Vault, *fakeSecurity) {
	t.Helper()
	native := &fakeSecurity{items: make(map[string]string)}
	v := New(filepath.Join(t.TempDir(), "vault"))
	v.run = native.run
	v.warn = &lockedBuffer{}
	return v, native
}

func (f *fakeSecurity) run(ctx context.Context, args []string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.commands = append(f.commands, slices.Clone(args))
	if len(args) < 5 || args[1] != "-s" || args[2] != keychainService || args[3] != "-a" {
		return nil, errors.New("invalid native command")
	}
	switch {
	case len(args) == 6 && args[0] == "find-generic-password" && args[5] == "-w":
		key, ok := f.items[args[4]]
		if !ok {
			return nil, errKeyMissing
		}
		return []byte(key + "\n"), nil
	case len(args) == 5 && args[0] == "delete-generic-password":
		if f.deleteErr != nil {
			return nil, f.deleteErr
		}
		delete(f.items, args[4])
		return nil, nil
	}
	return nil, errors.New("invalid native command")
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func warnings(v *Vault) string {
	b := v.warn.(*lockedBuffer)
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func noKeychain(t *testing.T) securityRunner {
	return func(context.Context, []string) ([]byte, error) {
		t.Error("the Keychain was accessed")
		return nil, errors.New("unexpected Keychain access")
	}
}

func vaultAccount(t *testing.T, v *Vault) string {
	t.Helper()
	root, err := v.open(false)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	return vaultID(root)
}

func sampleCredential(mode provider.AuthMode) provider.Credential {
	c := provider.Credential{Mode: mode, AccessToken: rand.Text()}
	if mode == provider.OAuth {
		c.AccessToken = strings.Repeat(c.AccessToken, 300)
		c.RefreshToken = rand.Text()
		c.AccountID = rand.Text()
		c.ExpiresAt = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	}
	return c
}

func savedVault(t *testing.T) (*Vault, *fakeSecurity, provider.Credential) {
	t.Helper()
	v, native := testVault(t)
	c := sampleCredential(provider.OAuth)
	if err := v.Save(t.Context(), provider.OpenAI, c); err != nil {
		t.Fatal(err)
	}
	return v, native, c
}

func legacyVault(t *testing.T) (*Vault, *fakeSecurity, provider.Credential, []byte) {
	t.Helper()
	v, native, c := savedVault(t)
	path := filepath.Join(v.dir, keyFileName)
	data, err := os.ReadFile(path)
	if err != nil || len(data) != keyFileSize {
		t.Fatalf("fixture key file: %v", err)
	}
	key := bytes.Clone(data[len(keyFileHeader):])
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	native.items[vaultAccount(t, v)] = base64.StdEncoding.EncodeToString(key)
	native.calls, native.commands = 0, nil
	return v, native, c, key
}
