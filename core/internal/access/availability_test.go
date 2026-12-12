package access_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestAvailabilityTellsWhyASignInCannotBeUsedWithoutLoadingOrRefreshingIt(t *testing.T) {
	expired := provider.Credential{Mode: provider.OAuth, AccessToken: "old", RefreshToken: "refresh", AccountID: "account-a",
		ExpiresAt: time.Now().Add(-time.Hour)}
	for _, tc := range []struct {
		name   string
		stored bool
		after  func(*testing.T, *access.Manager, *observedVault)
		want   string
	}{
		{"no sign-in", false, nil, access.NotSignedIn},
		{"an expired sign-in it can still refresh", true, nil, ""},
		{"a refresh answered for another account", true, func(t *testing.T, m *access.Manager, _ *observedVault) {
			if _, err := m.Get(t.Context(), provider.OpenAI, provider.OAuth); err == nil {
				t.Fatal("a refresh for another account was used")
			}
		}, access.ReauthRequired},
		{"a sign-in gone from the vault", true, func(_ *testing.T, _ *access.Manager, v *observedVault) {
			delete(v.values, "openai/oauth")
		}, access.RecoveryRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var refreshes atomic.Int32
			b := backend{refresh: func(_ context.Context, c provider.Credential) (provider.Credential, error) {
				refreshes.Add(1)
				c.AccessToken, c.AccountID, c.ExpiresAt = "new", "account-b", time.Now().Add(time.Hour)
				return c, nil
			}}
			v := emptyVault()
			if tc.stored {
				v.values["openai/oauth"] = expired
			}
			m := openManager(t, controlDirectory(t), v, map[provider.Name]provider.Backend{provider.OpenAI: b})
			if tc.after != nil {
				tc.after(t, m, v)
			}
			loads, refreshed := v.loads.Load(), refreshes.Load()
			if got := m.Availability(provider.OpenAI, provider.OAuth); got != tc.want {
				t.Fatalf("the ChatGPT route reads %q, want %q", got, tc.want)
			}
			if v.loads.Load() != loads || refreshes.Load() != refreshed {
				t.Fatal("telling availability loaded or refreshed the sign-in")
			}
		})
	}
}
