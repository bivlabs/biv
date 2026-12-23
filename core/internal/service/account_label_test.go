package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/statefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

type accountLabelVault struct{ stored provider.Credential }

func (v accountLabelVault) Load(_ context.Context, name provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	if name != provider.OpenAI || mode != provider.OAuth {
		return provider.Credential{}, provider.ErrCredentials
	}
	return v.stored, nil
}
func (accountLabelVault) Save(context.Context, provider.Name, provider.Credential) error {
	return errors.New("unexpected save")
}
func (accountLabelVault) Delete(context.Context, provider.Name, provider.AuthMode) error {
	return errors.New("unexpected delete")
}
func (accountLabelVault) Configured(name provider.Name, mode provider.AuthMode) (bool, error) {
	return name == provider.OpenAI && mode == provider.OAuth, nil
}

type accountLabelRoute struct{ status claudecode.Status }

func (r accountLabelRoute) Status(context.Context) claudecode.Status { return r.status }
func (accountLabelRoute) Enable(context.Context, string, bool) (claudecode.Status, error) {
	return claudecode.Status{}, errors.New("unexpected enable")
}
func (accountLabelRoute) Disable(context.Context) (claudecode.Status, error) {
	return claudecode.Status{}, errors.New("unexpected disable")
}
func (accountLabelRoute) Changed() <-chan struct{} { return nil }

type accountLabelLogins struct{}

func (accountLabelLogins) Pending() (bool, <-chan struct{}) { return false, nil }
func (accountLabelLogins) StartCurrent(context.Context, string, string) (authflow.Info, error) {
	return authflow.Info{}, errors.New("unexpected sign-in")
}
func (accountLabelLogins) Cancel(context.Context, string) (authflow.Info, error) {
	return authflow.Info{}, errors.New("unexpected cancel")
}

func TestAccountStateSignInGuide(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ctx := t.Context()
	vault := access.New(accountLabelVault{}, nil)
	t.Cleanup(func() { _ = vault.Close() })
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	route := accountLabelRoute{claudecode.Inspect(ctx, dir, claudecode.Settings{Executable: filepath.Join(dir, "missing")})}
	accounts := service.NewAccounts(ctx, vault, accountLabelLogins{}, route)
	t.Cleanup(accounts.Close)
	lang, err := service.OpenLanguage(ctx, statefixture.Stores(t, t.TempDir()).Roster)
	if err != nil {
		t.Fatal(err)
	}
	accounts.Language = lang
	updates := make(chan p.AuthState, 3)
	if err := accounts.Observe(func(state p.AuthState) error { updates <- state; return nil }); err != nil {
		t.Fatal(err)
	}
	first := <-updates
	wire, err := json.Marshal(first)
	if err != nil || first.Provider != "openai" || strings.Contains(string(wire), `"sign_in_guide"`) {
		t.Fatalf("other provider: %s (%v)", wire, err)
	}
	var previous string
	for _, code := range []string{"en", "ko"} {
		if code == "ko" {
			if err := lang.Set(ctx, code); err != nil {
				t.Fatal(err)
			}
			if err := lang.Admit(ctx, func(string) error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
		select {
		case state := <-updates:
			g := state.SignInGuide
			if state.Provider != "anthropic" || g.TermsNotice == "" || g.TermsNotice == previous || g.TermsURL != claudecode.TermsURL || g.InstallURL != claudecode.InstallURL {
				t.Fatalf("%s: guide=%+v", code, g)
			}
			previous = g.TermsNotice
		case <-time.After(2 * time.Second):
			t.Fatalf("no account update for %s", code)
		}
	}
}

func TestAccountStateCarriesOnlyMaskedAccounts(t *testing.T) {
	email := "ab" + "cdef@example.com"
	token := "tok" + "_private_fixture"
	vault := access.New(accountLabelVault{provider.Credential{Mode: provider.OAuth, AccessToken: token, RefreshToken: token,
		AccountID: "acct-raw-id", AccountLabel: provider.MaskAccount(email), ExpiresAt: time.Now().Add(time.Hour)}}, nil)
	t.Cleanup(func() { _ = vault.Close() })
	route := accountLabelRoute{claudecode.Status{Installed: true, Enabled: true, SignedIn: true, BindingID: "binding",
		AccountLabel: provider.MaskAccount("gh" + "ijkl@example.org")}}
	a := service.NewAccounts(t.Context(), vault, accountLabelLogins{}, route)
	t.Cleanup(a.Close)
	var mu sync.Mutex
	var published []p.AuthState
	if err := a.Observe(func(s p.AuthState) error {
		mu.Lock()
		defer mu.Unlock()
		published = append(published, s)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	accounts := map[string]string{}
	for _, s := range published {
		accounts[s.Provider] = s.Account
	}
	if accounts["openai"] != "ab•••@example.com" || accounts["anthropic"] != "gh•••@example.org" {
		t.Fatalf("accounts %v", accounts)
	}
	wire, err := json.Marshal(published)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{email, "ijkl", token, "acct-raw-id", "binding"} {
		if strings.Contains(string(wire), secret) {
			t.Fatalf("the published account state holds %q", secret)
		}
	}
}
