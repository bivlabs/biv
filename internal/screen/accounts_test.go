package screen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func accountModel(t *testing.T, lang string, width, height int) (*Model, view.State) {
	t.Helper()
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	m := New(Options{Workspace: "bookshop", Language: lang, DraftDir: t.TempDir()}, nil)
	now := time.Date(2026, 11, 28, 14, 0, 0, 0, time.FixedZone("local", 9*3600))
	m.now = func() time.Time { return now }
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	s := view.State{Incarnation: "test", Auth: []p.AuthState{
		{Provider: "openai", State: p.SignedOut}, {Provider: "anthropic", State: p.SignedOut},
	}}
	m.Update(s)
	return m, s
}

func fallbackAddress() string {
	return "https://fixture.invalid/authorize?state=" + strings.Repeat("0123456789abcdef", 22) + "&prompt=login"
}

func TestClaudeSignInRequiresDisplayedGuide(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	guide := p.SignInGuide{TermsNotice: "notice-42", TermsURL: "https://example.com/terms", InstallURL: "https://example.com/install"}
	for _, tc := range []struct {
		name      string
		installed bool
		guide     p.SignInGuide
		accept    bool
	}{
		{"installed", true, guide, true},
		{"missing", false, guide, false},
		{"old state", true, p.SignInGuide{}, false},
		{"no notice", true, p.SignInGuide{TermsURL: guide.TermsURL}, false},
		{"no link", true, p.SignInGuide{TermsNotice: guide.TermsNotice}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, s := accountModel(t, "en", 60, 14)
			s.Auth[1].Installed, s.Auth[1].SignInGuide = tc.installed, tc.guide
			m.Update(s)
			press(m, tea.KeyDown, false)
			press(m, tea.KeyEnter, false)
			if cmd := press(m, tea.KeyEnter, false); cmd != nil || m.accounts.phase != confirmTerms {
				t.Fatal("accepted before render")
			}
			frame := ansi.Strip(m.View().Content)
			if tc.accept && (!strings.Contains(frame, guide.TermsNotice) || !strings.Contains(frame, guide.TermsURL)) {
				t.Fatal("frame missing notice or terms URL")
			}
			if !tc.installed && !strings.Contains(frame, guide.InstallURL) {
				t.Fatal("frame missing install URL")
			}
			if strings.Contains(frame, "Enter") != tc.accept {
				t.Fatalf("Enter hint did not match accept=%t", tc.accept)
			}
			if tc.accept {
				s.Auth[1].Installed = false
				m.Update(s)
				if cmd := press(m, tea.KeyEnter, false); cmd != nil {
					t.Fatal("accepted after the app disappeared")
				}
				s.Auth[1].Installed = true
				s.Auth[1].SignInGuide.TermsURL += "?new"
				m.Update(s)
				if cmd := press(m, tea.KeyEnter, false); cmd != nil {
					t.Fatal("accepted a changed link before render")
				}
				m.View()
			}
			if cmd := press(m, tea.KeyEnter, false); (cmd != nil) != tc.accept || (m.accounts.phase == openingBrowser) != tc.accept {
				t.Fatalf("phase=%d accept=%t", m.accounts.phase, cmd != nil)
			}
		})
	}
}

func TestBrowserAddressRows(t *testing.T) {
	address := fallbackAddress()
	for _, lang := range []string{"en", "ko"} {
		for _, size := range [][2]int{{80, 24}, {120, 36}} {
			m, _ := accountModel(t, lang, size[0], size[1])
			m.accounts = signIn{phase: waitingBrowser, login: "fixture", url: address}
			frame := m.View().Content
			if strings.Contains(frame, "\x1b]8;") {
				t.Fatal("no-color address contains a hyperlink")
			}
			checkGolden(t, fmt.Sprintf("account-address-%s-%dx%d", lang, size[0], size[1]), ansi.Strip(frame))
			t.Setenv("NO_COLOR", "")
			m.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
			var labels []string
			for row := range strings.SplitSeq(m.View().Content, "\n") {
				_, link, ok := strings.Cut(row, ansi.SetHyperlink(address))
				if !ok {
					continue
				}
				label, _, closed := strings.Cut(link, ansi.ResetHyperlink())
				if !closed || label == "" || strings.ContainsAny(label, "▌│") {
					t.Fatal("link crosses the card border")
				}
				labels = append(labels, label)
			}
			if len(labels) < 2 || strings.Join(labels, "") != address {
				t.Fatal("address rows do not each link to the full URL")
			}
		}
	}
}

func TestBrowserAddressCopy(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		for _, fail := range []bool{false, true} {
			m, _ := accountModel(t, lang, 80, 24)
			address := fallbackAddress()
			m.accounts = signIn{phase: waitingBrowser, login: "fixture", url: address}
			calls := 0
			m.accounts.writeClipboard = func(ctx context.Context, text string) error {
				calls++
				if _, bounded := ctx.Deadline(); !bounded || text != address {
					t.Fatal("unbounded writer or incomplete address")
				}
				if fail {
					return errors.New("fixture failure")
				}
				return nil
			}
			cmd := press(m, tea.KeyEnter, false)
			if cmd == nil || calls != 0 || m.accounts.copyState != copyPending {
				t.Fatal("copy was not dispatched off the UI goroutine")
			}
			m.Update(cmd())
			result, want := "copied", copySucceeded
			if fail {
				result, want = "copy-failed", copyFailed
			}
			if calls != 1 || m.accounts.copyState != want {
				t.Fatal("wrong copy outcome")
			}
			checkGolden(t, "account-"+result+"-"+lang+"-80x24", ansi.Strip(m.View().Content))
		}
	}
}

func TestBrowserEndedBeforeReplyOrDuringReconnect(t *testing.T) {
	for _, reconnect := range []bool{false, true} {
		m, s := accountModel(t, "ko", 80, 24)
		press(m, tea.KeyEnter, false)
		reply := accountReply{serial: m.accounts.request, incarnation: s.Incarnation, result: p.AuthLoginResult{Login: "ended", URL: fallbackAddress()}}
		if reconnect {
			m.Update(reply)
			m.link = restored
		}
		s.Seq++
		if !reconnect {
			s.AuthUpdate = &p.AuthChanged{Change: p.Change{Seq: s.Seq}, Auth: s.Auth[0]}
		}
		m.Update(s)
		m.Update(reply)
		if m.accounts.phase != loginFailed || m.accounts.url != "" || m.accounts.login != "" ||
			press(m, tea.KeyEnter, false) == nil || m.accounts.phase != openingBrowser {
			t.Fatal("expired handoff did not leave a retryable card")
		}
	}
}

func TestAccountFrames(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		for _, size := range [][2]int{{80, 24}, {120, 36}} {
			for _, state := range []string{"first", "browser", "connected", "failed", "terms", "expiry"} {
				m, s := accountModel(t, lang, size[0], size[1])
				switch state {
				case "terms":
					s.Auth[1].SignInGuide.InstallURL = "https://example.com/install"
					m.Update(s)
					press(m, tea.KeyDown, false)
					press(m, tea.KeyEnter, false)
				case "browser", "failed", "connected":
					cmd := press(m, tea.KeyEnter, false)
					if state == "failed" {
						m.Update(cmd())
						break
					}
					m.Update(accountReply{serial: m.accounts.request, incarnation: "test", result: p.AuthLoginResult{Login: "private-id", URL: "[masked]"}})
					if state == "connected" {
						s.Auth[0].State = p.SignedIn
						s.Auth[0].Display.Title = "private-engine-title"
						m.Update(s)
					}
				case "expiry":
					when := m.now().UTC().Add(45 * time.Minute)
					s.Auth[0].State, s.Auth[0].ExpiresAt = p.SignedIn, &when
					m.accounts = signIn{}
					m.Update(s)
				}
				v := m.View()
				frame := ansi.Strip(v.Content)
				if !v.AltScreen || strings.Contains(frame, "private-") || strings.Contains(frame, "api-key") {
					t.Fatal("invalid public frame")
				}
				lines := strings.Split(frame, "\n")
				if len(lines) != size[1] {
					t.Fatalf("%s: got %d rows", state, len(lines))
				}
				for _, line := range lines {
					if ansi.StringWidth(line) > size[0] {
						t.Fatalf("%s: overflowing line %q", state, line)
					}
				}
				checkGolden(t, fmt.Sprintf("account-%s-%s-%dx%d", state, lang, size[0], size[1]), frame)
			}
		}
	}
}

func TestSeparateAccountSocketsReplay(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("BIV_MOTION", "off")
	synctest.Test(t, func(t *testing.T) {
		s := readAccountTape(t)
		s.open(t, false)
		s.frame(t, "Choose a subscription")
		s.exchange(t, "status", s.m.readAccounts())
		cmd := press(s.m, tea.KeyEnter, false)
		s.frame(t, "Opening your browser")
		s.exchange(t, "login", cmd)
		s.update(t, 0)
		s.frame(t, "[masked]")
		cmd = press(s.m, tea.KeyEsc, false)
		if press(s.m, tea.KeyEsc, false) != nil {
			t.Fatal("sent a second cancel")
		}
		s.exchange(t, "cancel", cmd)
		s.update(t, 1)
		s.frame(t, "Choose a subscription")
		s.exchange(t, "again", press(s.m, tea.KeyEnter, false))
		s.update(t, 2)
		s.frame(t, "[masked]")
		s.update(t, 3)
		s.update(t, 4)
		s.frame(t, "You're connected")
		typeKeys(s.m, "/login")
		press(s.m, tea.KeyEnter, false)
		s.m.Update(s.state)
		s.frame(t, "Choose a subscription")
		press(s.m, tea.KeyEsc, false)
		typeKeys(s.m, "/logout")
		press(s.m, tea.KeyEnter, false)
		s.frame(t, "Choose a subscription to sign out")
		s.exchange(t, "logout", press(s.m, tea.KeyEnter, false))
		s.update(t, 5)
		s.frame(t, "Choose a subscription")
	})
}

func TestAccountStatusFallbackAndConsent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := readAccountTape(t)
		reply := s.replies["status"]
		var status p.AuthStatusResult
		if err := json.Unmarshal(reply.Result, &status); err != nil {
			t.Fatal(err)
		}
		status.Providers[1].SignInGuide = p.SignInGuide{TermsNotice: "notice-42", TermsURL: "https://example.com/terms"}
		reply.Result, _ = json.Marshal(status)
		s.replies["status"] = reply
		s.open(t, true)
		press(s.m, tea.KeyDown, false)
		if cmd := press(s.m, tea.KeyEnter, false); cmd != nil || s.m.accounts.phase != confirmTerms {
			t.Fatal("sent login without consent")
		}
		if press(s.m, tea.KeyEnter, false) != nil {
			t.Fatal("accepted terms before the question was shown")
		}
		s.frame(t, "Accept the terms and connect?")
		req := s.requests["login"]
		req.Params, _ = json.Marshal(p.AuthLoginParams{RequestKey: "yes", Provider: "anthropic", AcceptTerms: true})
		s.requests["login"] = req
		cmd := press(s.m, tea.KeyEnter, false)
		press(s.m, tea.KeyEsc, false)
		cancel := s.exchange(t, "login", cmd)
		if press(s.m, tea.KeyEsc, false) != nil {
			t.Fatal("sent a duplicate early cancel")
		}
		s.exchange(t, "cancel", cancel)
		s.frame(t, "Choose a subscription")
	})
}

func TestAccountFailureRetryOverWire(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	synctest.Test(t, func(t *testing.T) {
		s := readAccountTape(t)
		s.open(t, false)
		s.replies["login"] = p.Message{Error: &p.Error{Code: p.CodeBiv, Message: "private manage-secret diagnostic"}}
		login := press(s.m, tea.KeyEnter, false)
		s.exchange(t, "login", func() tea.Msg {
			r := login().(accountReply)
			if r.err == nil || strings.Contains(r.err.Error(), "manage-secret") || r.result != (p.AuthLoginResult{}) {
				t.Error("private diagnostic in screen account reply")
			}
			return r
		})
		s.frame(t, "Couldn't finish signing in")
		s.exchange(t, "again", press(s.m, tea.KeyEnter, false))
		s.frame(t, "[masked]")
		s.update(t, 2)
		s.frame(t, "[masked]")
		failed := p.AuthChanged{Change: p.Change{Seq: s.state.Seq + 1}, Auth: p.AuthState{Provider: "openai", State: p.SignedOut}}
		raw, err := json.Marshal(failed)
		if err != nil {
			t.Fatal(err)
		}
		s.updates = append(s.updates, p.Message{Method: "auth/updated", Params: raw})
		s.update(t, len(s.updates)-1)
		s.frame(t, "Couldn't finish signing in")
	})
}

func TestSignInExpiryBoundaries(t *testing.T) {
	m, s := accountModel(t, "en", 80, 24)
	s.Auth[0].State = p.SignedIn
	when := m.now().UTC().Add(signInWarningWindow + time.Second)
	s.Auth[0].ExpiresAt = &when
	m.Update(s)
	if text, next := m.signInWarning(); text != "" || next != time.Second {
		t.Fatalf("outside warning window: %q, next %v", text, next)
	}
	when = when.Add(-time.Second)
	if text, _ := m.signInWarning(); !strings.Contains(text, "14:00") {
		t.Fatalf("warning not in local time at inclusive boundary: %q", text)
	}
	when = m.now()
	if text, _ := m.signInWarning(); !strings.Contains(text, "Sign in again") {
		t.Fatal("no expiry prompt at boundary")
	}
	s.Auth[0].State, s.Auth[0].ExpiresAt = p.Expired, nil
	m.Update(s)
	if !strings.Contains(m.View().Content, "Sign in again") || press(m, tea.KeyEnter, false) == nil {
		t.Fatal("an expired account cannot sign in again")
	}
}

func TestAccountKeysAndRace(t *testing.T) {
	m, s := accountModel(t, "en", 80, 24)
	press(m, tea.KeyDown, false)
	if cmd := press(m, tea.KeyEnter, false); cmd != nil || m.accounts.phase != confirmTerms {
		t.Fatal("missing terms question")
	}
	press(m, tea.KeyEsc, false)
	if m.accounts.phase != choosePlan {
		t.Fatal("declining terms started sign-in")
	}
	press(m, tea.KeyUp, false)
	sendKey(t, m, tea.KeyEnter)
	if m.accounts.phase != loginFailed {
		t.Fatal("failed login not reported")
	}
	cmd := press(m, tea.KeyEnter, false)
	if cmd == nil || m.accounts.phase != openingBrowser {
		t.Fatal("retry did not start a fresh sign-in")
	}
	s.Auth[0].State = p.SignedIn
	m.Update(s)
	m.Update(cmd())
	if m.accounts.phase != noSignIn || m.View().Cursor == nil {
		t.Fatal("signed-in conversation lost to stale login reply")
	}
}

func TestSecondSignInSaysWhereToChoose(t *testing.T) {
	for _, tc := range []struct {
		name   string
		openai p.SignIn
		both   bool
	}{{"second plan", p.SignedIn, true}, {"first plan", p.SignedOut, false}} {
		t.Run(tc.name, func(t *testing.T) {
			m, s := accountModel(t, "en", 80, 24)
			m.accounts = signIn{phase: waitingBrowser, explicit: true, claude: true, login: "fixture"}
			s.Auth = []p.AuthState{{Provider: "openai", State: tc.openai}, {Provider: "anthropic", State: p.SignedIn}}
			s.Seq++
			m.Update(s)
			connected := fmt.Sprintf(m.frame.Copy.PlanChoice.Connected, "Claude")
			if m.accounts.phase != noSignIn || m.notice == "" || (m.notice == connected) != tc.both {
				t.Fatalf("phase=%d notice=%q", m.accounts.phase, m.notice)
			}
		})
	}
}
