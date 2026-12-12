package screen

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/clipboard"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/parts"
)

type signInPhase uint8

const (
	noSignIn signInPhase = iota
	choosePlan
	confirmTerms
	openingBrowser
	waitingBrowser
	cancellingLogin
	loginFailed
	checkingStatus
	statusFailed
	chooseLogout
	signingOut
)

type signIn struct {
	phase            signInPhase
	explicit         bool
	claude           bool
	skipped, checked bool
	cancelOnOpen     bool
	cancelFailed     bool
	termsShown       p.SignInGuide
	login, url       string
	observed         uint64
	request          uint64
	fallback         []p.AuthState
	writeClipboard   func(context.Context, string) error
	copyState        addressCopyState
}

type addressCopyState uint8

const (
	copyIdle addressCopyState = iota
	copyPending
	copySucceeded
	copyFailed
)

type addressCopyResult struct {
	login string
	err   error
}

func (a *signIn) copyAddress() tea.Cmd {
	if a.phase != waitingBrowser || !a.hasAddress() || a.copyState == copyPending {
		return nil
	}
	a.copyState = copyPending
	write := a.writeClipboard
	if write == nil {
		write = clipboard.Write
	}
	login, url := a.login, a.url
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return addressCopyResult{login, write(ctx, url)}
	}
}

func (a *signIn) copied(r addressCopyResult) {
	if a.login != r.login || a.copyState != copyPending {
		return
	}
	a.copyState = copySucceeded
	if r.err != nil {
		a.copyState = copyFailed
	}
}

func (a signIn) provider() string {
	if a.claude {
		return "anthropic"
	}
	return "openai"
}

func (a signIn) plan() string {
	if a.claude {
		return "Claude"
	}
	return "ChatGPT"
}

func (m *Model) accountModal() bool {
	return m.accounts.phase != noSignIn && m.gates.front() == nil && m.detail == nil
}

func (m *Model) providers() []p.AuthState {
	if m.state.Auth != nil {
		return m.state.Auth
	}
	return m.accounts.fallback
}

func (m *Model) syncAccounts() tea.Cmd {
	a := &m.accounts
	accounts := m.providers()
	if accounts == nil {
		c := m.options.Connection
		if !a.checked && c != nil {
			a.checked = true
			return m.readAccounts()
		}
		return nil
	}
	if a.phase == chooseLogout || a.phase == signingOut {
		return nil
	}
	for _, provider := range accounts {
		if a.explicit && ((a.phase != openingBrowser && a.phase != waitingBrowser) || provider.Provider != a.provider()) {
			continue
		}
		if provider.State == p.SignedIn && !expiredSignIn(provider, m.now()) {
			if a.phase != noSignIn {
				if a.phase != checkingStatus {
					m.notice = m.words("You're connected. Ready when you are.", "연결이 끝났어요. 준비됐어요.")
					if len(planChoiceSignedIn(m)) > 1 {
						m.notice = fmt.Sprintf(m.frame.Copy.PlanChoice.Connected, a.plan())
					}
				}
				a.request++
			}
			a.phase, a.login, a.url, a.skipped, a.explicit = noSignIn, "", "", false, false
			return nil
		}
	}
	ended := slices.ContainsFunc(accounts, func(v p.AuthState) bool {
		return v.Provider == a.provider() && v.Display.Doing == "" && v.State != p.SignedIn
	})
	update := m.state.AuthUpdate
	fresh := update != nil && update.Seq > a.observed && update.Auth.Provider == a.provider()
	snapshot := update == nil && m.link == restored && m.state.Seq > a.observed
	if (a.phase == waitingBrowser || a.phase == openingBrowser) && ended && (fresh || snapshot) {
		a.phase, a.login, a.url = loginFailed, "", ""
		a.request++
	}
	if (a.phase == noSignIn && !a.skipped) || a.phase == checkingStatus || a.phase == statusFailed {
		a.phase = choosePlan
		for _, provider := range accounts {
			if expiredSignIn(provider, m.now()) {
				a.claude = provider.Provider == "anthropic"
				break
			}
		}
	}
	return nil
}

type accountReply struct {
	incarnation string
	serial      uint64
	status      *p.AuthStatusResult
	result      p.AuthLoginResult
	err         error
}

func (r accountReply) safe() accountReply {
	if r.err != nil {
		r.status, r.result, r.err = nil, p.AuthLoginResult{}, errAccountOperation
	}
	return r
}

var errAccountOperation = errors.New("account operation failed")

func (m *Model) accountCall(run func(context.Context, *conn.Accounts, *accountReply)) tea.Cmd {
	m.accounts.request++
	r := accountReply{incarnation: m.state.Incarnation, serial: m.accounts.request}
	client, capability := m.options.Connection, m.options.ManagementCapability
	return func() tea.Msg {
		if client == nil || capability == "" {
			r.err = errAccountOperation
			return r
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		c, err := client.OpenAccounts(ctx, capability)
		if err != nil {
			r.err = errAccountOperation
			return r
		}
		defer c.Close()
		run(ctx, c, &r)
		return r.safe()
	}
}

func (m *Model) readAccounts() tea.Cmd {
	m.accounts.phase = checkingStatus
	m.accounts.request++
	r := accountReply{incarnation: m.state.Incarnation, serial: m.accounts.request}
	client := m.options.Connection
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := client.AccountStatus(ctx)
		r.status, r.err = &out, err
		return r.safe()
	}
}

func (m *Model) startLogin(consent bool) tea.Cmd {
	a := &m.accounts
	a.phase, a.observed = openingBrowser, m.state.Seq
	a.cancelOnOpen, a.cancelFailed = false, false
	a.copyState = copyIdle
	req := p.AuthLoginParams{RequestKey: rand.Text(), Provider: a.provider(), AcceptTerms: consent}
	return m.accountCall(func(ctx context.Context, c *conn.Accounts, r *accountReply) {
		r.result, r.err = c.Login(ctx, req)
	})
}

func (m *Model) cancelLogin() tea.Cmd {
	a := &m.accounts
	a.phase, a.cancelFailed = cancellingLogin, false
	req := p.AuthCancelParams{RequestKey: rand.Text(), Login: a.login}
	return m.accountCall(func(ctx context.Context, c *conn.Accounts, r *accountReply) {
		r.err = c.Cancel(ctx, req)
	})
}

func (m *Model) accountReply(r accountReply) tea.Cmd {
	a := &m.accounts
	if r.incarnation != m.state.Incarnation || r.serial != a.request {
		return nil
	}
	switch {
	case a.phase == signingOut:
		a.phase, a.explicit = noSignIn, false
		if r.err != nil {
			m.notice = m.words("Couldn't sign out. Try /logout again.", "로그아웃하지 못했어요. /logout으로 다시 시도해 주세요.")
			return nil
		}
		if m.state.Auth == nil && r.status != nil {
			a.fallback = slices.Clone(r.status.Providers)
		}
		m.notice = a.plan() + m.words(" signed out.", " 로그아웃했어요.")
		return m.syncAccounts()
	case r.status != nil || a.phase == checkingStatus:
		if m.state.Auth == nil {
			if r.err != nil || r.status == nil {
				a.phase = statusFailed
				return nil
			}
			a.fallback = append([]p.AuthState{}, r.status.Providers...)
		}
		return m.syncAccounts()
	case a.phase == cancellingLogin:
		if r.err != nil {
			a.phase, a.cancelFailed, a.cancelOnOpen = waitingBrowser, true, false
		} else {
			a.phase, a.login, a.url = choosePlan, "", ""
		}
	case a.phase == openingBrowser:
		if r.err != nil || r.result.Login == "" {
			a.phase = loginFailed
			return nil
		}
		a.phase, a.login, a.url = waitingBrowser, r.result.Login, r.result.URL
		if a.cancelOnOpen {
			return m.cancelLogin()
		}
	}
	return nil
}

func (m *Model) accountKey(k tea.KeyPressMsg) tea.Cmd {
	if k.IsRepeat || m.frame.Size == parts.Tiny {
		return nil
	}
	a := &m.accounts
	switch k.String() {
	case "up", "down":
		if a.phase == choosePlan || a.phase == chooseLogout && canSignOut(m, k.String() == "down") {
			a.claude = k.String() == "down"
		}
	case "esc":
		switch a.phase {
		case choosePlan, chooseLogout, statusFailed, checkingStatus:
			a.phase, a.skipped, a.explicit = noSignIn, true, false
			a.request++
		case confirmTerms, loginFailed:
			a.phase = choosePlan
		case openingBrowser:
			a.cancelOnOpen = true
		case waitingBrowser:
			return m.cancelLogin()
		}
	case "enter":
		switch a.phase {
		case chooseLogout:
			if canSignOut(m, a.claude) {
				a.phase = signingOut
				req := p.AuthLogoutParams{RequestKey: rand.Text(), Provider: a.provider()}
				return m.accountCall(func(ctx context.Context, c *conn.Accounts, r *accountReply) {
					out, err := c.Logout(ctx, req)
					r.status, r.err = &out, err
				})
			}
		case choosePlan, loginFailed:
			if a.claude {
				state := claudeSignInState(m)
				if !state.Installed || !state.TermsAccepted {
					a.phase, a.termsShown = confirmTerms, p.SignInGuide{}
					return nil
				}
			}
			return m.startLogin(false)
		case confirmTerms:
			state := claudeSignInState(m)
			if state.Installed && a.termsShown.TermsNotice != "" && a.termsShown == state.SignInGuide {
				return m.startLogin(true)
			}
		case statusFailed:
			return m.readAccounts()
		case waitingBrowser:
			return a.copyAddress()
		}
	}
	return nil
}

func claudeSignInState(m *Model) p.AuthState {
	for _, state := range m.providers() {
		if state.Provider == "anthropic" {
			return state
		}
	}
	return p.AuthState{}
}

func canSignOut(m *Model, claude bool) bool {
	provider := (signIn{claude: claude}).provider()
	return slices.ContainsFunc(m.providers(), func(v p.AuthState) bool {
		return v.Provider == provider && (v.State == p.SignedIn || v.State == p.Expired)
	})
}

func openAccountPicker(m *Model, logout bool) tea.Cmd {
	a := &m.accounts
	if logout && !canSignOut(m, false) && !canSignOut(m, true) {
		m.notice = m.words("No connected subscriptions.", "연결된 구독이 없어요.")
		return nil
	}
	a.explicit, a.phase = true, choosePlan
	a.claude = canSignOut(m, false) && !canSignOut(m, true)
	if logout {
		a.phase, a.claude = chooseLogout, !canSignOut(m, false)
	}
	return nil
}
