package credentials

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMCPRecordAlongsideProvider(t *testing.T) {
	v, _, old := savedVault(t)
	v.run = noKeychain(t)
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(v.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	const providerFile = "openai-oauth.credential"
	before, key := read(providerFile), read(keyFileName)
	r := MCPCredential{Resource: "https://notes.example/mcp", ClientID: "test-client", TokenURL: "https://auth.example/token", AccessToken: "test-only-access-value", RefreshToken: "test-only-refresh-value"}
	if err := v.SaveMCP(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	const file = "mcp-e176c5461767fc67.credential"
	b := read(file)
	if !validEnvelope(b) || bytes.Contains(b, []byte(r.AccessToken)) || bytes.Contains(b, []byte(r.RefreshToken)) {
		t.Fatal("expected encrypted MCP record")
	}
	if !bytes.Equal(before, read(providerFile)) || !bytes.Equal(key, read(keyFileName)) {
		t.Fatal("existing credential or key changed")
	}
	if got, err := v.Load(t.Context(), provider.OpenAI, old.Mode); err != nil || got != old {
		t.Fatal("existing credential did not round trip", err)
	}
	if got, err := v.LoadMCP(t.Context(), r.Resource); err != nil || got != r {
		t.Fatal("MCP credential did not round trip", err)
	}
	other := r.Resource + "/other"
	if err := os.WriteFile(filepath.Join(v.dir, mcpRecordName(other)), b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := v.LoadMCP(t.Context(), other); !errors.Is(err, errRecord) {
		t.Fatal("ciphertext transplanted between resources", err)
	}
}

func TestMCPDoesNotMigrateLegacyVault(t *testing.T) {
	v, _, _, _ := legacyVault(t)
	v.run = noKeychain(t)
	r := MCPCredential{Resource: "https://notes.example/mcp", TokenURL: "https://auth.example/token", ClientID: "fixture", AccessToken: "fixture-access"}
	if err := v.SaveMCP(t.Context(), r); !errors.Is(err, errKeyMissing) {
		t.Fatal("expected existing key to be required", err)
	}
}
