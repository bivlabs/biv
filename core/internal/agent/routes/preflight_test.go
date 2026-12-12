package routes

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
)

type preflightVault struct {
	access.Vault
	records map[subscriptionRoute]credentials.ProbeResult
	reads   []subscriptionRoute
}

func (v *preflightVault) Configured(n provider.Name, m provider.AuthMode) (bool, error) {
	key := subscriptionRoute{n, m}
	v.reads = append(v.reads, key)
	return v.records[key].State == credentials.ProbeUsable, nil
}

func (v *preflightVault) Probe(_ context.Context, n provider.Name, m provider.AuthMode) credentials.ProbeResult {
	key := subscriptionRoute{n, m}
	v.reads = append(v.reads, key)
	return v.records[key]
}

type preflightBackend struct {
	provider.Backend
}

type delegatedFixture struct {
	preflightBackend
	bindings map[string]access.SignInState
	reads    []string
}

func (b *delegatedFixture) SubscriptionStatus(_ context.Context, pin string, _ claudecode.StatusRunner) access.SignInState {
	b.reads = append(b.reads, pin)
	return b.bindings[pin]
}

func TestPreflightNeverPromptsUnlocksOrFallsBack(t *testing.T) {
	for _, name := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		for _, tc := range []struct {
			state credentials.ProbeState
			want  access.SignInState
		}{
			{credentials.ProbeUsable, access.SignInUsable}, {credentials.ProbeAbsent, access.SignInAbsent},
			{credentials.ProbeLocked, access.SignInLocked}, {credentials.ProbeMigrationPending, access.SignInTransient},
			{credentials.ProbeUnavailable, access.SignInTransient}, {credentials.ProbeUnreadable, access.SignInTransient},
		} {
			t.Run(string(name)+"/"+string(tc.state), func(t *testing.T) {
				oauth := subscriptionRoute{provider.OpenAI, provider.OAuth}
				v := &preflightVault{records: map[subscriptionRoute]credentials.ProbeResult{
					oauth:                              {State: credentials.ProbeUsable},
					{provider.OpenAI, provider.APIKey}: {State: credentials.ProbeUsable},
				}}
				base := map[provider.Name]provider.Backend{provider.OpenAI: preflightBackend{}, provider.Anthropic: preflightBackend{}}
				m := access.New(v, base)
				t.Cleanup(func() { _ = m.Close() })
				s, err := m.Status(t.Context(), oauth.provider, oauth.auth)
				if err != nil || s.BindingID == "" {
					t.Fatal("missing fixture binding", err)
				}
				delegated := &delegatedFixture{bindings: map[string]access.SignInState{
					"selected": access.SignInUsable, "other": access.SignInUsable,
				}}
				pin := SubscriptionPin{name, provider.OAuth, s.BindingID}
				if name == provider.Anthropic {
					pin.BindingID, delegated.bindings["selected"] = "selected", tc.want
				} else {
					v.records[oauth] = credentials.ProbeResult{State: tc.state}
				}
				v.reads = nil
				r := New(base, map[provider.Name]provider.Backend{provider.Anthropic: delegated}, time.Now, nil)
				changed := r.SignInSignal()
				if got := r.Preflight(t.Context(), pin, m, nil); got != tc.want {
					t.Fatalf("state=%s want=%s", got, tc.want)
				}
				if name == provider.OpenAI && (len(delegated.reads) != 0 || !slices.Equal(v.reads, []subscriptionRoute{oauth})) ||
					name == provider.Anthropic && (len(v.reads) != 0 || !slices.Equal(delegated.reads, []string{"selected"})) {
					t.Fatalf("vault reads=%v delegated reads=%v", v.reads, delegated.reads)
				}
				v.reads, delegated.reads = nil, nil
				if name == provider.OpenAI {
					wrong := pin
					wrong.BindingID = "replaced"
					if got := r.Preflight(t.Context(), wrong, m, nil); got != access.SignInTransient {
						t.Fatalf("replaced binding state=%s", got)
					}
					if len(v.reads) != 0 {
						t.Fatal("inspected replacement credential")
					}
					v.records[oauth] = credentials.ProbeResult{State: credentials.ProbeUsable, ExpiresAt: time.Unix(1, 0)}
					if got := r.Preflight(t.Context(), pin, m, nil); got != access.SignInTransient || !slices.Equal(v.reads, []subscriptionRoute{oauth}) {
						t.Fatalf("expired binding state=%s reads=%v", got, v.reads)
					}
					v.reads = nil
				}
				pin.Auth = provider.APIKey
				if got := r.Preflight(t.Context(), pin, m, nil); got != access.SignInTransient ||
					len(v.reads)+len(delegated.reads) != 0 || changed != r.SignInSignal() {
					t.Fatal("examined a replacement or paid route, or switched backends")
				}
			})
		}
	}
}
