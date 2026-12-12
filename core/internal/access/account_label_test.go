package access_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestAccountLabelReadsTheStoredLabelWithoutRefreshing(t *testing.T) {
	var refreshes atomic.Int32
	b := backend{refresh: func(_ context.Context, c provider.Credential) (provider.Credential, error) {
		refreshes.Add(1)
		c.AccessToken, c.ExpiresAt = "new", time.Now().Add(time.Hour)
		return c, nil
	}}
	v := emptyVault()
	v.values["openai/oauth"] = provider.Credential{Mode: provider.OAuth, AccessToken: "old", RefreshToken: "refresh",
		AccountID: "account-a", AccountLabel: "do•••@example.com", ExpiresAt: time.Now().Add(time.Second)}
	m := openManager(t, controlDirectory(t), v, map[provider.Name]provider.Backend{provider.OpenAI: b})
	label, err := access.AccountLabel(t.Context(), m, provider.OpenAI, provider.OAuth)
	if err != nil || label != "do•••@example.com" || refreshes.Load() != 0 {
		t.Fatalf("label %q, refreshes %d: %v", label, refreshes.Load(), err)
	}
	loads := v.loads.Load()
	if label, err := access.AccountLabel(t.Context(), m, provider.Anthropic, provider.OAuth); err != nil || label != "" || v.loads.Load() != loads {
		t.Fatalf("a route without a sign-in has label %q or was loaded: %v", label, err)
	}
}
