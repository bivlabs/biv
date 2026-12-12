package access_test

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type storedObservations struct {
	Key      string
	Routes   map[string]struct{ Pending, Managed bool }
	Requests map[string]struct{ Fingerprint string }
}

type accessFixture struct {
	manager    *access.Manager
	generation storagecheck.Generation
	inspect    func([]byte) storedObservations
}

func runStorageSuite(t *testing.T, open func(*testing.T, access.Vault) accessFixture) {
	v := emptyVault()
	cred := provider.Credential{Mode: provider.OAuth, AccessToken: "fixture-access-only", RefreshToken: "fixture-refresh-only"}
	v.values["openai/oauth"] = cred
	f := open(t, v)
	m, g := f.manager, f.generation
	ctx := t.Context()
	status := authStatus(t, m, provider.OpenAI, provider.OAuth)
	inspect, err := m.Inspect(ctx, provider.OpenAI, provider.OAuth)
	storagecheck.OK(t, err)
	pending := authStatus(t, m, provider.Anthropic, provider.OAuth)
	if _, found, err := m.LookupChange(ctx, "pending"); found || !errors.Is(err, access.ErrRecoveryRequired) {
		t.Fatalf("pending lookup: found=%v err=%v", found, err)
	}
	receipt, found, err := m.LookupChange(ctx, "signed")
	storagecheck.OK(t, err)
	if !found {
		t.Fatal("missing signed receipt")
	}
	retry, err := m.Change(ctx, setInput("signed", 0, cred))
	storagecheck.OK(t, err)
	changed := cred
	changed.RefreshToken += "-changed"
	if _, err := m.Change(ctx, setInput("signed", 0, changed)); !errors.Is(err, access.ErrRequestConflict) {
		t.Fatalf("changed fingerprint: %v", err)
	}
	lease, release, err := m.Acquire(ctx, provider.OpenAI, provider.OAuth, status.BindingID)
	storagecheck.OK(t, err)
	release()
	present, err := m.Configured(provider.OpenAI, provider.OAuth)
	storagecheck.OK(t, err)
	raw := g.Read()
	disk := f.inspect(raw)
	views := map[string]any{"status": status, "inspect": inspect, "pending_status": pending, "receipt": receipt, "retry": retry, "lease": lease, "present": present, "availability": m.Availability(provider.OpenAI, provider.OAuth), "route_bits": disk.Routes, "fingerprints": disk.Requests}
	public, err := json.Marshal(views)
	storagecheck.OK(t, err)
	for _, s := range []string{cred.AccessToken, cred.RefreshToken} {
		if bytes.Contains(raw, []byte(s)) || bytes.Contains(public, []byte(s)) {
			t.Fatal("credential exposed by metadata")
		}
	}
	const fakeKey = "fake-hmac-key-for-storage-test!!"
	for _, s := range []string{fakeKey, hex.EncodeToString([]byte(fakeKey)), base64.StdEncoding.EncodeToString([]byte(fakeKey)), base64.StdEncoding.EncodeToString([]byte(disk.Key))} {
		if bytes.Contains(public, []byte(s)) {
			t.Fatal("HMAC key exposed by metadata read")
		}
	}
	if v.loads.Load() != 0 || v.saves.Load() != 0 || v.deletes.Load() != 0 {
		t.Fatal("metadata operation opened or changed vault credentials")
	}
	storagecheck.Golden(t, views)
	if bytes.Equal(g.Original, raw) {
		t.Fatal("pending route was not reconciled")
	}
	g.Restore()
	if _, err := m.Change(ctx, deleteInput("changed-on-disk", 1, provider.OAuth)); !errors.Is(err, access.ErrRecoveryRequired) {
		t.Fatalf("external change: %v", err)
	}
	if !bytes.Equal(g.Read(), g.Original) {
		t.Fatal("external generation overwritten")
	}
}
