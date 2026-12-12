package service

import (
	"context"
	"maps"
	"reflect"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	p "github.com/bivlabs/biv/core/protocol"
)

type accountWake struct {
	vault, browser, route, own, language <-chan struct{}
	expiry                               *time.Time
}

func (a *Accounts) Observe(publish func(p.AuthState) error) error {
	a.publish = publish
	_, wake, err := a.read(a.ctx)
	if err != nil {
		return err
	}
	a.wg.Go(func() {
		for a.ctx.Err() == nil {
			var expiry <-chan time.Time
			var timer *time.Timer
			if wake.expiry != nil {
				timer = time.NewTimer(time.Until(*wake.expiry))
				expiry = timer.C
			}
			select {
			case <-a.ctx.Done():
			case <-wake.vault:
			case <-wake.browser:
			case <-wake.route:
			case <-wake.own:
			case <-wake.language:
			case <-expiry:
			}
			if timer != nil {
				timer.Stop()
			}
			if a.ctx.Err() == nil {
				_, wake, _ = a.read(a.ctx)
			}
		}
	})
	return nil
}

func (a *Accounts) read(ctx context.Context) (p.AuthStatusResult, accountWake, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out p.AuthStatusResult
	var wake accountWake
	pending, browser := a.logins.Pending()
	delegated, own := a.own.pending()
	wake.vault, wake.route, wake.browser, wake.own = a.vault.Changed(), a.route.Changed(), browser, own
	s, err := a.vault.Status(ctx, provider.OpenAI, provider.OAuth)
	if err != nil {
		return out, wake, err
	}
	first := p.AuthState{Provider: string(provider.OpenAI), State: p.SignedOut, ExpiresAt: s.ExpiresAt, Display: p.Display{Title: "ChatGPT"}}
	if s.Configured {
		if first.Account, err = access.AccountLabel(ctx, a.vault, provider.OpenAI, provider.OAuth); err != nil {
			return out, wake, err
		}
		switch {
		case s.AuthState == access.ReauthRequired || s.ExpiresAt != nil && !s.ExpiresAt.After(time.Now()):
			first.State = p.Expired
		case s.AuthState != access.RecoveryRequired:
			first.State = p.SignedIn
			wake.expiry = s.ExpiresAt
		}
	}
	status := a.route.Status(ctx)
	if err := ctx.Err(); err != nil {
		return out, wake, err
	}
	notice := "Biv uses your Claude subscription through Claude Code, and Anthropic's terms apply."
	waiting := "Waiting for sign-in"
	if v := a.Language; v != nil {
		v.mu.Lock()
		wake.language = v.changed
		lang, err := v.currentLocked(ctx)
		v.mu.Unlock()
		if err != nil {
			return out, wake, err
		}
		if lang == string(present.Korean) {
			notice = "Biv는 Claude Code로 내 Claude 구독을 사용하고, Anthropic 이용 약관이 적용돼요."
			waiting = "로그인을 기다리고 있어요"
		}
	}
	second := p.AuthState{Provider: string(provider.Anthropic), State: p.SignedOut, Installed: status.Installed,
		TermsAccepted: status.Enabled, Display: p.Display{Title: "Claude"}}
	if status.TermsURL != "" {
		second.SignInGuide = p.SignInGuide{TermsNotice: notice, TermsURL: status.TermsURL, InstallURL: claudecode.InstallURL}
	}
	if status.Enabled && status.SignedIn {
		second.State, second.Account = p.SignedIn, status.AccountLabel
	}
	if pending {
		first.Display.Doing = waiting
	}
	if delegated {
		second.Display.Doing = waiting
	}
	out.Providers = []p.AuthState{first, second}
	for i, reading := range out.Providers {
		if a.publish != nil && (i >= len(a.last) || !reflect.DeepEqual(reading, a.last[i])) {
			if err := a.publish(reading); err != nil {
				return out, wake, err
			}
		}
	}
	a.last = out.Providers
	bindings := make(map[string]string)
	if first.State == p.SignedIn {
		bindings[first.Provider] = s.BindingID
	}
	if second.State == p.SignedIn {
		bindings[second.Provider] = status.BindingID
	}
	if a.bindingChanged == nil || !maps.Equal(bindings, a.bindings) {
		if a.bindingChanged != nil {
			close(a.bindingChanged)
		}
		a.bindings, a.bindingChanged = bindings, make(chan struct{})
	}
	return out, wake, nil
}

func (a *Accounts) Subscriptions() (map[string]string, <-chan struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.bindings, a.bindingChanged
}
