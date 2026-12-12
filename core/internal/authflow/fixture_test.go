package authflow

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/accessfixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type fixtureVault struct {
	dir        string
	aead       cipher.AEAD
	beforeSave func(context.Context) error
	saves      atomic.Int32
}

func (v *fixtureVault) path(name provider.Name, mode provider.AuthMode) string {
	return filepath.Join(v.dir, string(name)+"-"+string(mode))
}

func (v *fixtureVault) Save(ctx context.Context, name provider.Name, credential provider.Credential) error {
	if v.beforeSave != nil {
		if err := v.beforeSave(ctx); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(credential)
	if err != nil {
		return err
	}
	defer clear(raw)
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	data := v.aead.Seal(nonce, nonce, raw, nil)
	if err := os.WriteFile(v.path(name, credential.Mode), data, 0600); err != nil {
		return err
	}
	v.saves.Add(1)
	return nil
}

func (v *fixtureVault) Load(ctx context.Context, name provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	if err := ctx.Err(); err != nil {
		return provider.Credential{}, err
	}
	data, err := os.ReadFile(v.path(name, mode))
	if err != nil {
		return provider.Credential{}, err
	}
	n := v.aead.NonceSize()
	if len(data) < n {
		return provider.Credential{}, errors.New("invalid fixture ciphertext")
	}
	raw, err := v.aead.Open(nil, data[:n], data[n:], nil)
	if err != nil {
		return provider.Credential{}, err
	}
	defer clear(raw)
	var credential provider.Credential
	err = json.Unmarshal(raw, &credential)
	return credential, err
}

func (v *fixtureVault) Configured(name provider.Name, mode provider.AuthMode) (bool, error) {
	_, err := os.Stat(v.path(name, mode))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (v *fixtureVault) Delete(ctx context.Context, name provider.Name, mode provider.AuthMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := os.Remove(v.path(name, mode))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

type fixture struct {
	m            *Manager
	a            *access.Manager
	v            *fixtureVault
	config       Config
	accessConfig access.Config
	client       *http.Client
	root         string
}

func newFixture(t *testing.T, backends map[provider.Name]provider.Backend) *fixture {
	t.Helper()
	return newFixtureAt(t, t.TempDir(), backends)
}

func newFixtureAt(t *testing.T, root string, backends map[provider.Name]provider.Backend) *fixture {
	t.Helper()
	return newFixtureStores(t, root, backends, func(ctx context.Context, c access.Config) (*access.Manager, error) {
		return accessfixture.Open(t, ctx, c)
	}, func(ctx context.Context, c Config) (*Manager, error) { return openLogin(t, ctx, c) })
}

func newFixtureStores(t *testing.T, root string, backends map[provider.Name]provider.Backend, openAccess func(context.Context, access.Config) (*access.Manager, error), openLogin func(context.Context, Config) (*Manager, error)) *fixture {
	t.Helper()
	key := sha256.Sum256([]byte("authflow-test-fixture:" + root))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	vaultDir := filepath.Join(root, "vault")
	if err := os.Mkdir(vaultDir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	f := &fixture{v: &fixtureVault{dir: vaultDir, aead: aead}, root: root,
		client: &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}}
	f.accessConfig = access.Config{Directory: filepath.Join(root, "access"), Vault: f.v, Backends: backends}
	f.a, err = openAccess(t.Context(), f.accessConfig)
	if err != nil {
		t.Fatal(err)
	}
	f.config = Config{Directory: filepath.Join(root, "logins"), Access: f.a, Backends: backends,
		Redirects: map[provider.Name]string{provider.OpenAI: "http://localhost:0/auth/callback", provider.Anthropic: "http://localhost:0/callback"}}
	f.m, err = openLogin(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		f.client.CloseIdleConnections()
		if err := f.m.Close(); err != nil {
			t.Error(err)
		}
		if err := f.a.Close(); err != nil {
			t.Error(err)
		}
	})
	return f
}

func start(t *testing.T, f *fixture, name provider.Name) Info {
	t.Helper()
	info, err := f.m.Start(t.Context(), "operator", StartRequest{RequestID: "request-" + string(name), Provider: name})
	if err != nil {
		t.Fatal(err)
	}
	if info.State != AwaitingAuthorization || info.AuthorizationURL == "" {
		t.Fatalf("login not awaiting authorization: %+v", info)
	}
	return info
}

func callbackAddress(t *testing.T, info Info) (string, string) {
	t.Helper()
	u, err := url.Parse(info.AuthorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("redirect_uri"), u.Query().Get("state")
}

func callbackStatus(t *testing.T, f *fixture, address, query string) int {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address+"?"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := f.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode
}

func waitTerminal(t *testing.T, m *Manager, id string) Info {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		info, _, changed, err := m.Events(ctx, id, 0)
		if err != nil {
			t.Fatal(err)
		}
		if info.State.Terminal() {
			return info
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("login did not reach a terminal state")
		}
	}
}

func await(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture synchronization timed out")
	}
}

func assertCallbackClosed(t *testing.T, info Info) {
	t.Helper()
	address, _ := callbackAddress(t, info)
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", u.Port()), time.Second)
	if err == nil {
		connection.Close()
		t.Fatal("terminal login left its callback listener open")
	}
}

func openLogin(t *testing.T, ctx context.Context, c Config) (*Manager, error) {
	t.Helper()
	return OpenSQL(ctx, storagecheck.ProfileDB(t, filepath.Dir(c.Directory)), c)
}
