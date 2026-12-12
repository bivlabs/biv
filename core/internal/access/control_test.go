package access_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/accessfixture"
)

type observedVault struct {
	*routeVault
	loads       atomic.Int32
	saves       atomic.Int32
	deletes     atomic.Int32
	afterSave   func() error
	afterDelete func() error
}

func (v *observedVault) Load(ctx context.Context, name provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	v.loads.Add(1)
	return v.routeVault.Load(ctx, name, mode)
}
func (v *observedVault) Save(ctx context.Context, name provider.Name, c provider.Credential) error {
	v.saves.Add(1)
	if err := v.routeVault.Save(ctx, name, c); err != nil {
		return err
	}
	if v.afterSave != nil {
		return v.afterSave()
	}
	return nil
}
func (v *observedVault) Delete(ctx context.Context, name provider.Name, mode provider.AuthMode) error {
	v.deletes.Add(1)
	if err := v.routeVault.Delete(ctx, name, mode); err != nil {
		return err
	}
	if v.afterDelete != nil {
		return v.afterDelete()
	}
	return nil
}

func emptyVault() *observedVault {
	return &observedVault{routeVault: &routeVault{values: make(map[string]provider.Credential)}}
}

func controlDirectory(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "auth")
}

func openManager(t *testing.T, dir string, v access.Vault, backends map[provider.Name]provider.Backend) *access.Manager {
	t.Helper()
	m, err := accessfixture.Open(t, t.Context(), access.Config{Directory: dir, Vault: v, Backends: backends})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m
}

func authStatus(t *testing.T, m *access.Manager, name provider.Name, mode provider.AuthMode) access.Snapshot {
	t.Helper()
	s, err := m.Status(t.Context(), name, mode)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func setInput(id string, revision uint64, c provider.Credential) access.ChangeInput {
	return access.ChangeInput{RequestID: id, Provider: provider.OpenAI, Mode: c.Mode,
		ExpectedRevision: revision, Operation: access.Set, Credential: c}
}

func deleteInput(id string, revision uint64, mode provider.AuthMode) access.ChangeInput {
	return access.ChangeInput{RequestID: id, Provider: provider.OpenAI, Mode: mode,
		ExpectedRevision: revision, Operation: access.Delete}
}

func TestOpenBootstrapsPresenceWithoutDecryptingOrVerifying(t *testing.T) {
	v := emptyVault()
	v.values["openai/oauth"] = provider.Credential{Mode: provider.OAuth, AccessToken: "fixture-existing", AccountID: "secret-account", ExpiresAt: time.Unix(1, 0)}
	dir := controlDirectory(t)
	m := openManager(t, dir, v, nil)
	s := authStatus(t, m, provider.OpenAI, provider.OAuth)
	if !s.Configured || s.BindingID == "" || s.Revision != 1 || s.AuthState != access.Unverified ||
		s.ExpiresAt != nil || s.LastVerifiedAt != nil || v.loads.Load() != 0 {
		t.Fatal("bootstrap inferred unobserved secret or verification information")
	}
	lease, release, err := m.Acquire(t.Context(), provider.OpenAI, provider.OAuth, s.BindingID)
	if err != nil || lease.ActiveUses != 1 || v.loads.Load() != 0 {
		t.Fatal("lease decrypted a credential or failed", err)
	}
	release()
	release()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openManager(t, dir, v, nil)
	got := authStatus(t, reopened, provider.OpenAI, provider.OAuth)
	if !reflect.DeepEqual(s, got) || v.loads.Load() != 0 {
		t.Fatal("bootstrap identity changed on reopen")
	}
	absent := authStatus(t, reopened, provider.Anthropic, provider.APIKey)
	if absent.Configured || absent.Revision != 0 || absent.BindingID != "" || absent.AuthState != access.NotConfigured {
		t.Fatal("absent mode fell back to another binding")
	}
}

func TestChangeCASLeasesDurableRetryAndSecretFreeLookup(t *testing.T) {
	v, dir := emptyVault(), controlDirectory(t)
	m := openManager(t, dir, v, nil)
	c := provider.Credential{Mode: provider.OAuth, AccessToken: "SECRET-access-only", RefreshToken: "SECRET-refresh-only", AccountID: "SECRET-account-only", ExpiresAt: time.Now().UTC().Add(time.Hour)}
	input := setInput("login-fixture", 0, c)
	first, err := m.Change(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if first.Snapshot.Revision != 1 || !first.Snapshot.Configured || first.Snapshot.AuthState != access.Unverified ||
		first.Snapshot.LastVerifiedAt != nil || first.Snapshot.ExpiresAt == nil || first.ProviderRevocation != "not_performed" {
		t.Fatal("credential registration claimed provider acceptance")
	}
	if _, err := m.Change(t.Context(), setInput("wrong-revision", 0, c)); !errors.Is(err, access.ErrRevisionConflict) {
		t.Fatal("missing CAS conflict", err)
	}
	changed := input
	changed.Credential.AccessToken = "SECRET-different"
	if _, err := m.Change(t.Context(), changed); !errors.Is(err, access.ErrRequestConflict) {
		t.Fatal("changed request did not conflict", err)
	}
	_, release, err := m.Acquire(t.Context(), provider.OpenAI, provider.OAuth, first.Snapshot.BindingID)
	if err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []access.ChangeInput{deleteInput("delete-in-use", 1, provider.OAuth), setInput("set-in-use", 1, c)} {
		_, err := m.Change(t.Context(), mutation)
		var inUse *access.InUseError
		if !errors.As(err, &inUse) || inUse.Count != 1 || !errors.Is(err, access.ErrInUse) {
			t.Fatal("lease did not atomically block mutation", err)
		}
	}
	if err := m.Delete(t.Context(), provider.OpenAI, provider.OAuth); !errors.Is(err, access.ErrInUse) {
		t.Fatal("legacy deletion bypassed lease")
	}
	if err := m.Save(t.Context(), provider.OpenAI, c); !errors.Is(err, access.ErrInUse) {
		t.Fatal("legacy save bypassed lease")
	}
	if got, err := m.Change(t.Context(), input); err != nil || !reflect.DeepEqual(first, got) {
		t.Fatal("idempotent retry should survive an active lease", err)
	}
	release()
	release()
	replaced, err := m.Change(t.Context(), setInput("replacement", 1, c))
	if err != nil || replaced.Snapshot.BindingID == first.Snapshot.BindingID || replaced.Snapshot.Revision != 2 {
		t.Fatal("replacement did not change binding", err)
	}
	if _, _, err := m.Acquire(t.Context(), provider.OpenAI, provider.OAuth, first.Snapshot.BindingID); !errors.Is(err, access.ErrBindingMismatch) {
		t.Fatal("old binding admitted", err)
	}
	deleted, err := m.Change(t.Context(), deleteInput("logout", 2, provider.OAuth))
	if err != nil || deleted.Snapshot.Revision != 3 || deleted.Snapshot.Configured || deleted.Snapshot.BindingID != "" {
		t.Fatal("local deletion receipt incorrect", err)
	}
	if _, _, err := m.Acquire(t.Context(), provider.OpenAI, provider.OAuth, ""); !errors.Is(err, provider.ErrCredentials) {
		t.Fatal("absent binding admitted", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = openManager(t, dir, v, nil)
	got, err := m.Change(t.Context(), input)
	if err != nil || !reflect.DeepEqual(first, got) || v.saves.Load() != 2 || v.deletes.Load() != 1 {
		t.Fatal("durable retry repeated or altered a committed effect", err)
	}
	lookup, found, err := m.LookupChange(t.Context(), input.RequestID)
	if err != nil || !found || !reflect.DeepEqual(first, lookup) {
		t.Fatal("secret-free recovery lost committed receipt", err)
	}
	if _, found, err := m.LookupChange(t.Context(), "unknown"); found || err != nil {
		t.Fatal("unknown receipt falsely confirmed", err)
	}
	*lookup.Snapshot.ExpiresAt = time.Unix(1, 0)
	again, _, err := m.LookupChange(t.Context(), input.RequestID)
	if err != nil || !reflect.DeepEqual(first, again) {
		t.Fatal("caller mutated internal receipt", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "auth-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{c.AccessToken, c.RefreshToken, c.AccountID, changed.Credential.AccessToken} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("secret persisted in control metadata")
		}
	}
	encoded, err := json.Marshal(provider.Credential{Mode: provider.OAuth, BindingID: "must-not-serialize"})
	if err != nil || bytes.Contains(encoded, []byte("must-not-serialize")) || bytes.Contains(encoded, []byte("BindingID")) {
		t.Fatal("binding changed vault JSON format")
	}
}

func TestAcquireAndChangeHaveOneAtomicWinner(t *testing.T) {
	for range 20 {
		v := emptyVault()
		m := access.New(v, nil)
		if err := m.Save(t.Context(), provider.OpenAI, provider.Credential{Mode: provider.APIKey, AccessToken: "fixture-key"}); err != nil {
			t.Fatal(err)
		}
		before := authStatus(t, m, provider.OpenAI, provider.APIKey)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		gate := make(chan struct{})
		type admission struct {
			release func()
			err     error
		}
		admitted := make(chan admission, 1)
		changed := make(chan error, 1)
		go func() {
			<-gate
			_, release, err := m.Acquire(ctx, provider.OpenAI, provider.APIKey, before.BindingID)
			admitted <- admission{release, err}
		}()
		go func() {
			<-gate
			_, err := m.Change(ctx, deleteInput("race", before.Revision, provider.APIKey))
			changed <- err
		}()
		close(gate)
		var result admission
		select {
		case result = <-admitted:
		case <-ctx.Done():
			t.Fatal("admission stalled")
		}
		var changeErr error
		select {
		case changeErr = <-changed:
		case <-ctx.Done():
			t.Fatal("change stalled")
		}
		if result.err == nil {
			if !errors.Is(changeErr, access.ErrInUse) {
				t.Fatal("mutation crossed a live lease", changeErr)
			}
			result.release()
		} else if !errors.Is(result.err, access.ErrBindingMismatch) || changeErr != nil {
			t.Fatal("concurrent mutation/admission did not have one winner", result.err, changeErr)
		}
		cancel()
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
