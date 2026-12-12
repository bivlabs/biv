package access_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestPersistentRefreshIsSharedIndependentAndObserverCancellationIsLocal(t *testing.T) {
	v, dir := emptyVault(), controlDirectory(t)
	old := provider.Credential{Mode: provider.OAuth, AccessToken: "old", RefreshToken: "old-refresh", AccountID: "same-account", ExpiresAt: time.Unix(1, 0)}
	v.values["openai/oauth"] = old
	v.values["openai/api-key"] = provider.Credential{Mode: provider.APIKey, AccessToken: "other-key"}
	v.values["anthropic/oauth"] = provider.Credential{Mode: provider.OAuth, AccessToken: "other-oauth", ExpiresAt: time.Now().Add(time.Hour)}
	entered, release := make(chan struct{}), make(chan struct{})
	var unblock sync.Once
	defer unblock.Do(func() { close(release) })
	var calls atomic.Int32
	fresh := old
	fresh.AccessToken, fresh.RefreshToken, fresh.ExpiresAt = "fresh", "fresh-refresh", time.Now().UTC().Add(time.Hour)
	b := backend{refresh: func(ctx context.Context, attempted provider.Credential) (provider.Credential, error) {
		if calls.Add(1) != 1 || attempted.RefreshToken != old.RefreshToken {
			return provider.Credential{}, errors.New("refresh token consumed more than once")
		}
		close(entered)
		select {
		case <-release:
			return fresh, nil
		case <-ctx.Done():
			return provider.Credential{}, ctx.Err()
		}
	}}
	m := openManager(t, dir, v, map[provider.Name]provider.Backend{provider.OpenAI: b})
	before := authStatus(t, m, provider.OpenAI, provider.OAuth)
	old.BindingID = before.BindingID
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	firstCtx, stopFirst := context.WithCancel(ctx)
	first := make(chan error, 1)
	go func() { _, err := m.Get(firstCtx, provider.OpenAI, provider.OAuth); first <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("refresh did not start")
	}
	stopFirst()
	select {
	case err := <-first:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("first observer cancellation failed", err)
		}
	case <-ctx.Done():
		t.Fatal("observer stuck")
	}
	if s := authStatus(t, m, provider.OpenAI, provider.OAuth); s.AuthState != access.Unverified || s.LastVerifiedAt != nil {
		t.Fatal("pending refresh claimed acceptance")
	}
	for _, other := range []struct {
		name  provider.Name
		mode  provider.AuthMode
		token string
	}{
		{provider.OpenAI, provider.APIKey, "other-key"}, {provider.Anthropic, provider.OAuth, "other-oauth"},
	} {
		value, err := m.Get(ctx, other.name, other.mode)
		if err != nil || value.AccessToken != other.token {
			t.Fatal("unrelated route blocked or changed", err)
		}
	}
	if _, err := m.Change(ctx, setInput("other-mode", 1, provider.Credential{Mode: provider.APIKey, AccessToken: "replacement-key"})); err != nil {
		t.Fatal("unrelated change blocked", err)
	}
	results := make(chan error, 16)
	for range 16 {
		go func() {
			got, err := m.Refresh(ctx, provider.OpenAI, old)
			if err == nil && (got.AccessToken != fresh.AccessToken || got.BindingID != before.BindingID) {
				err = errors.New("shared refresh returned the wrong binding")
			}
			results <- err
		}()
	}
	unblock.Do(func() { close(release) })
	for range 16 {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("shared observers stalled")
		}
	}
	after := authStatus(t, m, provider.OpenAI, provider.OAuth)
	if calls.Load() != 1 || v.saves.Load() != 2 || after.BindingID != before.BindingID || after.Revision != before.Revision ||
		after.AuthState != access.RefreshVerified || after.LastVerifiedAt == nil || after.ExpiresAt == nil {
		t.Fatal("rotation duplicated or changed management identity")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = openManager(t, dir, v, nil)
	reopened := authStatus(t, m, provider.OpenAI, provider.OAuth)
	if !reflect.DeepEqual(after, reopened) {
		t.Fatal("same-account refresh identity did not survive restart")
	}
	loaded, err := m.Get(ctx, provider.OpenAI, provider.OAuth)
	if err != nil || loaded.BindingID != before.BindingID || loaded.AccessToken != fresh.AccessToken {
		t.Fatal("reopened manager lost rotated credential", err)
	}
	old.BindingID = ""
	if _, err := m.Refresh(ctx, provider.OpenAI, old); !errors.Is(err, access.ErrBindingMismatch) {
		t.Fatal("uncorrelated rejected token accepted by persistent manager", err)
	}
}

func TestLateRefreshCannotReviveLogoutOrOverwriteReplacement(t *testing.T) {
	for _, operation := range []string{access.Delete, access.Set} {
		for _, permanentFailure := range []bool{false, true} {
			t.Run(operation+map[bool]string{false: "-success", true: "-rejected"}[permanentFailure], func(t *testing.T) {
				v := emptyVault()
				v.values["openai/oauth"] = provider.Credential{Mode: provider.OAuth, AccessToken: "old", RefreshToken: "old-refresh", AccountID: "old-account", ExpiresAt: time.Now().Add(time.Hour)}
				entered, release := make(chan struct{}), make(chan struct{})
				b := backend{refresh: func(ctx context.Context, c provider.Credential) (provider.Credential, error) {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
						return provider.Credential{}, ctx.Err()
					}
					if permanentFailure {
						return provider.Credential{}, provider.ErrAuthentication
					}
					c.AccessToken, c.RefreshToken = "late-token", "late-refresh"
					return c, nil
				}}
				m := openManager(t, controlDirectory(t), v, map[provider.Name]provider.Backend{provider.OpenAI: b})
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				old, err := m.Get(ctx, provider.OpenAI, provider.OAuth)
				if err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { _, err := m.Refresh(ctx, provider.OpenAI, old); done <- err }()
				select {
				case <-entered:
				case <-ctx.Done():
					t.Fatal("refresh did not start")
				}
				input := deleteInput("replace-or-delete", 1, provider.OAuth)
				if operation == access.Set {
					input = setInput("replace-or-delete", 1, provider.Credential{Mode: provider.OAuth, AccessToken: "new-account-token", RefreshToken: "new-account-refresh", AccountID: "new-account", ExpiresAt: time.Now().Add(time.Hour)})
				}
				receipt, err := m.Change(ctx, input)
				if err != nil {
					t.Fatal("management waited on provider network", err)
				}
				close(release)
				select {
				case err := <-done:
					if !errors.Is(err, access.ErrBindingMismatch) {
						t.Fatal("late result not rejected", err)
					}
				case <-ctx.Done():
					t.Fatal("late refresh stalled")
				}
				if s := authStatus(t, m, provider.OpenAI, provider.OAuth); !reflect.DeepEqual(s, receipt.Snapshot) {
					t.Fatal("late refresh altered current binding state")
				}
				if _, err := m.Refresh(ctx, provider.OpenAI, old); !errors.Is(err, access.ErrBindingMismatch) {
					t.Fatal("old rejected token silently switched accounts", err)
				}
				present, err := m.Configured(provider.OpenAI, provider.OAuth)
				if err != nil || present != (operation == access.Set) {
					t.Fatal("late refresh revived deleted record", err)
				}
				if operation == access.Set {
					got, err := m.Get(ctx, provider.OpenAI, provider.OAuth)
					if err != nil || got.AccessToken != "new-account-token" {
						t.Fatal("late refresh overwrote replacement", err)
					}
				}
			})
		}
	}
}

func TestRefreshAccountClaimsCannotChangeOrBecomeKnownImplicitly(t *testing.T) {
	for _, accounts := range [][2]string{{"known-a", "known-b"}, {"", "known"}, {"known", ""}} {
		t.Run(accounts[0]+"-to-"+accounts[1], func(t *testing.T) {
			v := emptyVault()
			v.values["openai/oauth"] = provider.Credential{Mode: provider.OAuth, AccessToken: "old", RefreshToken: "refresh", AccountID: accounts[0], ExpiresAt: time.Now().Add(time.Hour)}
			b := backend{refresh: func(_ context.Context, c provider.Credential) (provider.Credential, error) {
				c.AccessToken, c.AccountID = "new", accounts[1]
				return c, nil
			}}
			m := openManager(t, controlDirectory(t), v, map[provider.Name]provider.Backend{provider.OpenAI: b})
			old, err := m.Get(t.Context(), provider.OpenAI, provider.OAuth)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := m.Refresh(t.Context(), provider.OpenAI, old); !errors.Is(err, access.ErrBindingMismatch) {
				t.Fatal("account transition silently accepted", err)
			}
			state := authStatus(t, m, provider.OpenAI, provider.OAuth)
			if state.BindingID != old.BindingID || state.Revision != 1 || state.AuthState != access.ReauthRequired || state.LastVerifiedAt != nil || v.saves.Load() != 0 {
				t.Fatal("account mismatch changed or verified binding")
			}
			if _, err := m.Get(t.Context(), provider.OpenAI, provider.OAuth); !errors.Is(err, provider.ErrAuthentication) {
				t.Fatal("rejected identity kept being used", err)
			}
		})
	}
}

func TestCloseCancelsAndJoinsOwnedRefresh(t *testing.T) {
	v := emptyVault()
	v.values["openai/oauth"] = provider.Credential{Mode: provider.OAuth, AccessToken: "old", RefreshToken: "refresh", ExpiresAt: time.Unix(1, 0)}
	entered, ended := make(chan struct{}), make(chan struct{})
	b := backend{refresh: func(ctx context.Context, _ provider.Credential) (provider.Credential, error) {
		close(entered)
		<-ctx.Done()
		close(ended)
		return provider.Credential{}, ctx.Err()
	}}
	m := openManager(t, controlDirectory(t), v, map[provider.Name]provider.Backend{provider.OpenAI: b})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := m.Get(ctx, provider.OpenAI, provider.OAuth); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("refresh did not start")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	default:
		t.Fatal("Close returned before refresh ended")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) && !errors.Is(err, access.ErrClosed) {
			t.Fatal("closed refresh returned success", err)
		}
	case <-ctx.Done():
		t.Fatal("observer did not finish")
	}
	if v.saves.Load() != 0 {
		t.Fatal("closed refresh persisted a token")
	}
	if _, err := m.Get(ctx, provider.OpenAI, provider.OAuth); !errors.Is(err, access.ErrClosed) {
		t.Fatal("closed manager accepted work", err)
	}
}

func TestRejectionOfRotatedTokenStartsANewAttempt(t *testing.T) {
	v := emptyVault()
	v.values["openai/oauth"] = provider.Credential{Mode: provider.OAuth, AccessToken: "first", RefreshToken: "first-refresh", ExpiresAt: time.Now().Add(time.Hour)}
	var calls atomic.Int32
	b := backend{refresh: func(_ context.Context, c provider.Credential) (provider.Credential, error) {
		if calls.Add(1) == 1 {
			c.AccessToken, c.RefreshToken = "second", "second-refresh"
		} else {
			if c.AccessToken != "second" || c.RefreshToken != "second-refresh" {
				return provider.Credential{}, errors.New("next rotation did not use the current token")
			}
			c.AccessToken, c.RefreshToken = "third", "third-refresh"
		}
		return c, nil
	}}
	m := openManager(t, controlDirectory(t), v, map[provider.Name]provider.Backend{provider.OpenAI: b})
	first, err := m.Get(t.Context(), provider.OpenAI, provider.OAuth)
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.Refresh(t.Context(), provider.OpenAI, first)
	if err != nil {
		t.Fatal(err)
	}
	third, err := m.Refresh(t.Context(), provider.OpenAI, second)
	if err != nil || third.AccessToken != "third" || calls.Load() != 2 || third.BindingID != first.BindingID {
		t.Fatal("a newly rejected token joined an earlier token's completed attempt", err)
	}
	reused, err := m.Refresh(t.Context(), provider.OpenAI, first)
	if err != nil || reused.AccessToken != third.AccessToken || calls.Load() != 2 {
		t.Fatal("an old rejection consumed the latest refresh token again", err)
	}
}
