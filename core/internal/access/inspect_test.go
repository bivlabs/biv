package access_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
)

type inspectVault struct {
	*observedVault
	presenceCalls atomic.Int32
	presence      func(provider.Name, provider.AuthMode) (bool, error)
}

func (v *inspectVault) Configured(name provider.Name, mode provider.AuthMode) (bool, error) {
	v.presenceCalls.Add(1)
	if v.presence != nil {
		return v.presence(name, mode)
	}
	return v.observedVault.Configured(name, mode)
}

func inspectSnapshot(t *testing.T, m *access.Manager, name provider.Name, mode provider.AuthMode) access.Snapshot {
	t.Helper()
	s, err := m.Inspect(t.Context(), name, mode)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func inspectStorage(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string][]byte, len(entries))
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = raw
	}
	db := storagecheck.ProfileDB(t, filepath.Dir(dir))
	var generation string
	storagecheck.OK(t, db.Read(t.Context(), func(tx *sql.Tx) error { return tx.QueryRow(`SELECT generation FROM access_state`).Scan(&generation) }))
	files["sql-generation"] = []byte(generation)
	return files
}

func TestInspectDriftPreservesRecordedIdentityAndStorage(t *testing.T) {
	v, dir := emptyVault(), controlDirectory(t)
	old := provider.Credential{Mode: provider.OAuth, AccessToken: "fixture-old", RefreshToken: "fixture-refresh", AccountID: "fixture-account", ExpiresAt: time.Unix(1, 0)}
	v.values["openai/oauth"] = old
	var calls atomic.Int32
	b := backend{refresh: func(_ context.Context, c provider.Credential) (provider.Credential, error) {
		calls.Add(1)
		c.AccessToken, c.ExpiresAt = "fixture-fresh", time.Now().UTC().Add(time.Hour)
		return c, nil
	}}
	m := openManager(t, dir, v, map[provider.Name]provider.Backend{provider.OpenAI: b})
	if _, err := m.Get(t.Context(), provider.OpenAI, provider.OAuth); err != nil {
		t.Fatal(err)
	}
	recorded := authStatus(t, m, provider.OpenAI, provider.OAuth)
	absent := authStatus(t, m, provider.OpenAI, provider.APIKey)
	if recorded.LastVerifiedAt == nil || recorded.ExpiresAt == nil {
		t.Fatal("fixture did not establish verification timestamps")
	}
	_, release, err := m.Acquire(t.Context(), provider.OpenAI, provider.OAuth, recorded.BindingID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	files := inspectStorage(t, dir)
	loads, saves, deletes, refreshes := v.loads.Load(), v.saves.Load(), v.deletes.Load(), calls.Load()
	if err := v.routeVault.Delete(t.Context(), provider.OpenAI, provider.OAuth); err != nil {
		t.Fatal(err)
	}
	if err := v.routeVault.Save(t.Context(), provider.OpenAI, provider.Credential{Mode: provider.APIKey, AccessToken: "fixture-external"}); err != nil {
		t.Fatal(err)
	}
	want := recorded
	want.Configured, want.AuthState, want.ActiveUses = false, access.RecoveryRequired, 1
	got := inspectSnapshot(t, m, provider.OpenAI, provider.OAuth)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("drift changed recorded identity or verification: got %+v, want %+v", got, want)
	}
	wantAbsent := absent
	wantAbsent.Configured, wantAbsent.AuthState = true, access.RecoveryRequired
	if got := inspectSnapshot(t, m, provider.OpenAI, provider.APIKey); !reflect.DeepEqual(got, wantAbsent) {
		t.Fatalf("new presence invented an identity: %+v", got)
	}
	*got.ExpiresAt, *got.LastVerifiedAt = time.Unix(2, 0), time.Unix(3, 0)
	got.BindingID, got.Revision = "caller-mutation", 99
	if got := inspectSnapshot(t, m, provider.OpenAI, provider.OAuth); !reflect.DeepEqual(got, want) {
		t.Fatal("returned snapshot aliases manager state")
	}
	if !reflect.DeepEqual(files, inspectStorage(t, dir)) {
		t.Fatal("Inspect changed fixture storage during presence drift")
	}
	if err := v.routeVault.Save(t.Context(), provider.OpenAI, old); err != nil {
		t.Fatal(err)
	}
	if err := v.routeVault.Delete(t.Context(), provider.OpenAI, provider.APIKey); err != nil {
		t.Fatal(err)
	}
	release()
	if got := authStatus(t, m, provider.OpenAI, provider.OAuth); !reflect.DeepEqual(got, recorded) {
		t.Fatal("Inspect changed the recorded state observed by Status")
	}
	if got := authStatus(t, m, provider.OpenAI, provider.APIKey); !reflect.DeepEqual(got, absent) {
		t.Fatal("Inspect initialized an externally added binding")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = openManager(t, dir, v, nil)
	if got := inspectSnapshot(t, m, provider.OpenAI, provider.OAuth); !reflect.DeepEqual(got, recorded) {
		t.Fatal("recorded identity did not survive reopening after Inspect")
	}
	if !reflect.DeepEqual(files, inspectStorage(t, dir)) {
		t.Fatal("Inspect altered durable state")
	}
	if v.loads.Load() != loads || v.saves.Load() != saves || v.deletes.Load() != deletes || calls.Load() != refreshes {
		t.Fatal("Inspect loaded or mutated credentials or called a provider")
	}
}

func TestInspectLazyRoutesStayDetached(t *testing.T) {
	for _, name := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		for _, mode := range []provider.AuthMode{provider.OAuth, provider.APIKey} {
			t.Run(string(name)+"/"+string(mode), func(t *testing.T) {
				v := emptyVault()
				m := access.New(v, map[provider.Name]provider.Backend{name: backend{}})
				t.Cleanup(func() { _ = m.Close() })
				for _, present := range []bool{false, true, false, true} {
					if present {
						if err := v.routeVault.Save(t.Context(), name, provider.Credential{Mode: mode, AccessToken: "fixture-lazy", ExpiresAt: time.Unix(1, 0)}); err != nil {
							t.Fatal(err)
						}
					} else if err := v.routeVault.Delete(t.Context(), name, mode); err != nil {
						t.Fatal(err)
					}
					want := access.Snapshot{Provider: name, Mode: mode, Configured: present, AuthState: access.NotConfigured}
					if present {
						want.AuthState = access.Unverified
					}
					for range 2 {
						if got := inspectSnapshot(t, m, name, mode); !reflect.DeepEqual(got, want) {
							t.Fatalf("lazy observation created recorded state: got %+v, want %+v", got, want)
						}
					}
				}
				if err := v.routeVault.Delete(t.Context(), name, mode); err != nil {
					t.Fatal(err)
				}
				if got := authStatus(t, m, name, mode); got.Configured || got.BindingID != "" || got.Revision != 0 || got.AuthState != access.NotConfigured {
					t.Fatal("Inspect left a lazy route initialized")
				}
				if v.loads.Load() != 0 || v.saves.Load() != 0 || v.deletes.Load() != 0 {
					t.Fatal("lazy inspection accessed credentials")
				}
			})
		}
	}
}

func TestInspectPendingAndGlobalFailureDoNotPersist(t *testing.T) {
	for _, failure := range []string{"pending", "global"} {
		t.Run(failure, func(t *testing.T) {
			v, dir := emptyVault(), controlDirectory(t)
			v.values["openai/oauth"] = provider.Credential{Mode: provider.OAuth, AccessToken: "fixture-recorded"}
			m := openManager(t, dir, v, nil)
			recorded := authStatus(t, m, provider.OpenAI, provider.OAuth)
			var input access.ChangeInput
			if failure == "pending" {
				v.afterSave = func() error { return errors.New("fixture ambiguous vault write") }
				input = setInput("pending-inspection", recorded.Revision, provider.Credential{Mode: provider.OAuth, AccessToken: "fixture-replacement"})
			} else {
				if err := os.WriteFile(filepath.Join(dir, "auth-state.json"), []byte("fixture corrupt metadata"), 0600); err != nil {
					t.Fatal(err)
				}
				input = setInput("failed-inspection", 0, provider.Credential{Mode: provider.APIKey, AccessToken: "fixture-key"})
			}
			if _, err := m.Change(t.Context(), input); !errors.Is(err, access.ErrRecoveryRequired) {
				t.Fatal("fixture did not fail its mutation", err)
			}
			files := inspectStorage(t, dir)
			loads, saves, deletes := v.loads.Load(), v.saves.Load(), v.deletes.Load()
			want := recorded
			want.AuthState = access.RecoveryRequired
			for range 2 {
				if got := inspectSnapshot(t, m, provider.OpenAI, provider.OAuth); !reflect.DeepEqual(got, want) {
					t.Fatalf("recovery changed the recorded binding: got %+v, want %+v", got, want)
				}
			}
			if !reflect.DeepEqual(files, inspectStorage(t, dir)) || v.loads.Load() != loads || v.saves.Load() != saves || v.deletes.Load() != deletes {
				t.Fatal("inspection changed storage or accessed credentials during recovery")
			}
		})
	}
}

func TestInspectErrorsAreSanitizedAndDoNotInitialize(t *testing.T) {
	v := &inspectVault{observedVault: emptyVault()}
	m := access.New(v, nil)
	t.Cleanup(func() { _ = m.Close() })
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, route := range []struct {
		ctx  context.Context
		name provider.Name
		mode provider.AuthMode
		want error
	}{
		{canceled, provider.OpenAI, provider.OAuth, context.Canceled},
		{t.Context(), "private-invalid-provider", provider.OAuth, provider.ErrInvalidInput},
		{t.Context(), provider.OpenAI, "private-invalid-mode", provider.ErrInvalidInput},
	} {
		got, err := m.Inspect(route.ctx, route.name, route.mode)
		if err != route.want || got != (access.Snapshot{}) {
			t.Fatal("incorrect inspection error", err)
		}
	}
	if v.presenceCalls.Load() != 0 {
		t.Fatal("invalid or canceled inspection reached the vault")
	}
	v.presence = func(provider.Name, provider.AuthMode) (bool, error) {
		return false, errors.New("fixture-private-path-and-secret")
	}
	if got, err := m.Inspect(t.Context(), provider.OpenAI, provider.OAuth); err != access.ErrRecoveryRequired || got != (access.Snapshot{}) {
		t.Fatal("presence failure escaped sanitized boundary", err)
	}
	v.presence = nil
	if got := inspectSnapshot(t, m, provider.OpenAI, provider.OAuth); got.AuthState != access.NotConfigured {
		t.Fatal("presence failure quarantined a lazy route")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	calls := v.presenceCalls.Load()
	if got, err := m.Inspect(t.Context(), provider.OpenAI, provider.OAuth); err != access.ErrClosed || got != (access.Snapshot{}) {
		t.Fatal("closed inspection returned a snapshot", err)
	}
	if v.presenceCalls.Load() != calls || v.loads.Load() != 0 || v.saves.Load() != 0 || v.deletes.Load() != 0 {
		t.Fatal("error inspection accessed credentials or a closed vault")
	}
}

func TestInspectCancellationAndCloseDuringPresenceRead(t *testing.T) {
	for _, stop := range []string{"cancel", "close"} {
		t.Run(stop, func(t *testing.T) {
			v := &inspectVault{observedVault: emptyVault()}
			m := access.New(v, nil)
			t.Cleanup(func() { _ = m.Close() })
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			v.presence = func(provider.Name, provider.AuthMode) (bool, error) {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
				}
				return true, nil
			}
			observer, stopObserver := context.WithCancel(ctx)
			defer stopObserver()
			result := make(chan error, 1)
			go func() { _, err := m.Inspect(observer, provider.OpenAI, provider.OAuth); result <- err }()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("inspection never read presence")
			}
			want := error(context.Canceled)
			if stop == "cancel" {
				stopObserver()
			} else {
				want = access.ErrClosed
				if err := m.Close(); err != nil {
					t.Fatal(err)
				}
			}
			unblock()
			select {
			case err := <-result:
				if err != want {
					t.Fatal("inspection ignored cancellation or close", err)
				}
			case <-ctx.Done():
				t.Fatal("inspection did not return")
			}
		})
	}
}

func TestInspectWaitsForRouteMutationAndCanCancel(t *testing.T) {
	v, dir := emptyVault(), controlDirectory(t)
	m := openManager(t, dir, v, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	v.afterSave = func() error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	type changeResult struct {
		receipt access.Receipt
		err     error
	}
	changed := make(chan changeResult, 1)
	go func() {
		r, err := m.Change(ctx, setInput("inspect-concurrent", 0, provider.Credential{Mode: provider.APIKey, AccessToken: "fixture-key"}))
		changed <- changeResult{r, err}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("mutation did not reach its vault boundary")
	}
	prepared := inspectStorage(t, dir)
	observer, stopObserver := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { _, err := m.Inspect(observer, provider.OpenAI, provider.APIKey); done <- err }()
	stopObserver()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatal("inspection bypassed held route lock", err)
		}
	case <-ctx.Done():
		t.Fatal("canceled inspection waited for mutation")
	}
	if got, err := m.Inspect(ctx, provider.Anthropic, provider.OAuth); err != nil || got.AuthState != access.NotConfigured {
		t.Fatal("unrelated inspection waited for mutation", err)
	}
	if !reflect.DeepEqual(prepared, inspectStorage(t, dir)) {
		t.Fatal("inspection rewrote a prepared mutation")
	}
	type inspectResult struct {
		snapshot access.Snapshot
		err      error
	}
	inspected := make(chan inspectResult, 1)
	go func() {
		s, err := m.Inspect(ctx, provider.OpenAI, provider.APIKey)
		inspected <- inspectResult{s, err}
	}()
	unblock()
	var committed changeResult
	select {
	case committed = <-changed:
		if committed.err != nil {
			t.Fatal(committed.err)
		}
	case <-ctx.Done():
		t.Fatal("mutation did not finish")
	}
	select {
	case got := <-inspected:
		if got.err != nil || !reflect.DeepEqual(got.snapshot, committed.receipt.Snapshot) {
			t.Fatal("inspection combined presence and state from different commits", got.err)
		}
	case <-ctx.Done():
		t.Fatal("inspection did not finish after mutation")
	}
	raw := inspectStorage(t, dir)["sql-generation"]
	if bytes.Equal(raw, prepared["sql-generation"]) || v.loads.Load() != 0 || v.saves.Load() != 1 || v.deletes.Load() != 0 {
		t.Fatal("fixture commit did not complete exactly once")
	}
}
