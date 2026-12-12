package screen

import (
	"strings"
	"unicode"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

func (a signIn) hasAddress() bool {
	return a.url != "" && strings.IndexFunc(a.url, unicode.IsControl) == -1
}

func signInAccount(m *Model, claude bool) parts.PlanAccount {
	a := parts.PlanAccount{Provider: (signIn{claude: claude}).provider(), State: p.SignedOut}
	for _, v := range m.providers() {
		if v.Provider == a.Provider {
			a.Label, a.State = v.Account, v.State
		}
	}
	return a
}

func (m *Model) signInFrame() string {
	f, a, say := m.frame, &m.accounts, m.words
	step := say("Connect an account", "계정 연결")
	title := say("Choose a subscription", "연결할 구독 선택")
	later := f.EscHint(say("Esc Later", "Esc 나중에"))
	back := f.EscHint(say("Esc Back", "Esc 돌아가기"))
	hint := say("Enter Sign in · ↑↓ Choose", "Enter 로그인 · ↑↓ 선택") + " · " + later
	status := say("○ Waiting for an account", "○ 계정 연결 대기")
	badge := say("Subscriptions", "구독")
	prompt := ""
	style := f.Theme.Accent
	var intro, body []string
	add := func(s string) {
		body = append(body, strings.Split(ansi.Wrap(s, f.Block-4, ""), "\n")...)
	}
	addAddress := func(url string) {
		if url == "" {
			return
		}
		for row := range strings.SplitSeq(ansi.Hardwrap(url, f.Block-4, true), "\n") {
			if strings.HasPrefix(url, "https://") {
				row = f.Theme.Link(url, row)
			}
			body = append(body, row)
		}
	}
	switch a.phase {
	case choosePlan:
		prompt = say("Press Enter to sign in to "+a.plan(), "Enter를 눌러 "+a.plan()+" 로그인을 시작해요")
		intro = []string{"", "  " + f.Copy.Hello, "  " + say("Connect one AI account to get started.", "시작하기 전에 사용할 AI 계정을 하나만 연결하면 돼요."), ""}
		for i, text := range []string{
			say("ChatGPT plan · Sign in in your browser (recommended)", "ChatGPT 구독 · 브라우저로 바로 로그인 (추천)"),
			say("Claude plan · Connect on this Mac", "Claude 구독 · 이 컴퓨터에서 연결"),
		} {
			add(parts.AccountChoiceRow(f, signInAccount(m, i == 1), text, (i == 1) == a.claude))
		}
		add("")
		add(say("Connect both plans to keep working when one reaches its limit.", "두 구독을 연결하면 한쪽 한도가 찼을 때 다른 쪽으로 이어 가요."))
		if warning, _ := m.signInWarning(); warning != "" {
			status = warning
		}
	case chooseLogout, signingOut:
		step, title = say("Manage accounts", "계정 관리"), say("Choose a subscription to sign out", "로그아웃할 구독 선택")
		status = step
		hint = say("Enter Sign out · ↑↓ Choose", "Enter 로그아웃 · ↑↓ 선택") + " · " + back
		for _, claude := range []bool{false, true} {
			if canSignOut(m, claude) {
				add(parts.AccountChoiceRow(f, signInAccount(m, claude), "", claude == a.claude))
			}
		}
		if a.phase == signingOut {
			hint = say("Signing out…", "로그아웃 중이에요…")
		}
	case confirmTerms:
		title = say("Connect Claude", "Claude 연결")
		hint = back
		state := claudeSignInState(m)
		guide := state.SignInGuide
		a.termsShown = p.SignInGuide{}
		switch {
		case !state.Installed:
			badge = say("Install", "설치")
			add(say("Install Claude Code to connect your Claude subscription.", "Claude 구독을 연결하려면 Claude Code를 설치해 주세요."))
			addAddress(guide.InstallURL)
			add(say("After installing, run biv setup --sign-in.", "설치한 뒤 biv setup --sign-in을 실행해 주세요."))
		case guide.TermsNotice == "" || guide.TermsURL == "":
			badge = say("Terms", "약관 확인")
			add(say("Couldn't load the terms. Run biv setup --sign-in to continue.", "약관을 불러오지 못했어요. biv setup --sign-in을 실행해 주세요."))
		default:
			badge = say("Terms", "약관 확인")
			add(guide.TermsNotice)
			addAddress(guide.TermsURL)
			add(say("Accept the terms and connect?", "약관에 동의하고 연결할까요?"))
			hint = say("Enter Accept and connect", "Enter 동의하고 연결") + " · " + back
			a.termsShown = guide
		}
	case checkingStatus:
		title = say("Checking subscriptions", "구독 연결 확인 중")
		add(say("Checking which subscriptions are connected to this Mac.", "이 컴퓨터에 연결된 구독을 확인하고 있어요."))
		hint = later
	case openingBrowser, waitingBrowser, cancellingLogin:
		step, badge = say("Browser sign-in", "브라우저 확인 중"), say("Browser", "브라우저")
		title = a.plan() + say(" sign-in", " 로그인")
		hint = f.EscHint(say("Esc Cancel and go back", "Esc 취소하고 돌아가기"))
		status = say("◌ Waiting for browser sign-in", "◌ 브라우저 로그인 기다리는 중")
		switch {
		case a.phase == cancellingLogin || a.cancelOnOpen:
			add(say("Cancelling sign-in…", "로그인을 취소하는 중이에요…"))
			hint = ""
		case a.phase == openingBrowser:
			add(say("Opening your browser…", "브라우저를 여는 중이에요…"))
		default:
			add(say("Finish signing in in your browser.", "브라우저에서 로그인을 마쳐 주세요."))
			if a.hasAddress() {
				hint = say("Enter Copy address", "Enter 주소 복사") + " · " + hint
				switch a.copyState {
				case copySucceeded:
					add(f.Theme.OK.Render("✓ ") + say("Address copied. Paste it into your browser.", "주소를 복사했어요. 브라우저 주소창에 붙여 넣어 주세요."))
				case copyFailed:
					add(say("Couldn't copy automatically. Click the address below to open it.", "자동으로 복사하지 못했어요. 아래 주소를 눌러 열어 주세요."))
				default:
					add(say("If no window opened, press Enter to copy the address or open it below.", "창이 열리지 않으면 Enter로 주소를 복사하거나, 아래 주소를 열어 주세요."))
				}
				addAddress(a.url)
			}
			add("")
			add(say("When you're signed in, this screen will return to your conversation.", "로그인이 끝나면 이 화면이 자동으로 대화 화면으로 바뀌어요."))
			if a.cancelFailed {
				add(say("Couldn't confirm cancellation.", "취소됐는지 확인하지 못했어요.") + " " + f.EscHint(say("Press Esc to try again.", "Esc로 다시 취소해 주세요.")))
			}
		}
	case loginFailed, statusFailed:
		style = f.Theme.Warn
		badge = say("Not connected", "연결되지 않음")
		title = say("Couldn't finish signing in", "로그인을 마치지 못했어요")
		if a.phase == statusFailed {
			title = say("Couldn't check your subscriptions", "구독 연결 상태를 확인하지 못했어요")
		}
		add(say("Press Enter to try again.", "Enter를 눌러 다시 시도해 주세요."))
		hint = say("Enter Retry", "Enter 다시 시도") + " · " + back
	}
	heading := say("Getting started", "처음 시작하기")
	if a.explicit {
		heading = say("Accounts", "계정 관리")
	}
	header := f.Header(heading, step, false)
	card, _ := f.Card(title, badge, hint, body, 0, f.Height-len(header)-4, style)
	rule := f.Theme.Faint.Render(strings.Repeat("─", f.Width))
	bottom := []string{rule, f.Theme.Accent.Render("› ") + f.Theme.Faint.Render(prompt), rule, f.Theme.Dim.Render(status)}
	return f.Join(header, append(intro, card...), nil, withExitNotice(m, bottom), f.Full)
}
