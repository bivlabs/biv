package screen

import (
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/computerhost"
)

type ComputerHost interface {
	Start(language string) (<-chan computerhost.Exit, error)
}

type computerHostState struct {
	want    p.ThreadID
	episode int
	handled bool
}

type computerHostLeft struct {
	episode int
	thread  p.ThreadID
	exit    computerhost.Exit
}

func init() {
	register(feature{name: "computer-host", synced: computerHostCheck, message: computerHostMessage})
}

func computerHostCheck(m *Model) tea.Cmd {
	s := slot[computerHostState](m)
	var wanted p.ThreadID
	if c := m.state.Computer; c != nil {
		wanted = c.Wanted
	}
	if wanted != s.want {
		s.want, s.handled = wanted, false
		s.episode++
	}
	if wanted == "" || wanted != m.options.Thread || s.handled {
		return nil
	}
	s.handled = true
	host := m.options.Computer
	if host == nil {
		m.notice = m.words("Biv can't use this Mac in this window. Open Biv the usual way and try again.",
			"이 창에서는 Biv가 이 컴퓨터를 쓸 수 없어요. 평소처럼 다시 열어 주세요.")
		return nil
	}
	exit, err := host.Start(m.options.Language)
	switch {
	case errors.Is(err, computerhost.ErrMissing):
		m.notice = m.words("Part of Biv is missing, so it can't use this Mac. Install Biv again.",
			"Biv 일부가 빠져 있어 이 컴퓨터를 쓸 수 없어요. Biv를 다시 설치해 주세요.")
		return nil
	case err != nil:
		m.notice = computerHostFailed(m)
		computerHostRecord(m, wanted, "start: "+err.Error())
		return nil
	}
	episode := s.episode
	return func() tea.Msg { return computerHostLeft{episode, wanted, <-exit} }
}

func computerHostMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	left, ok := msg.(computerHostLeft)
	if !ok {
		return false, nil
	}
	c := m.state.Computer
	standing := left.episode == slot[computerHostState](m).episode && c != nil && c.Wanted != "" && !c.Available
	if line := computerHostExitLine(m, left.exit.Code); standing && line != "" {
		m.notice = line
	}
	if left.exit.Code != 0 && left.exit.Line != "" {
		computerHostRecord(m, left.thread, fmt.Sprintf("exit %d: %s", left.exit.Code, left.exit.Line))
	}
	return true, nil
}

func computerHostExitLine(m *Model, code int) string {
	switch code {
	case 0, 3:
		return ""
	case 2:
		return m.words("Parts of Biv don't match, so it can't use this Mac. Install Biv again.",
			"Biv 일부가 서로 맞지 않아 이 컴퓨터를 쓸 수 없어요. 다시 설치해 주세요.")
	case 4:
		return m.words("Biv is set up with another copy, so it can't use this Mac. Run biv setup.",
			"다른 Biv와 연결돼 있어 이 컴퓨터를 쓸 수 없어요. biv setup을 실행해 주세요.")
	}
	return computerHostFailed(m)
}

func computerHostRecord(m *Model, thread p.ThreadID, text string) {
	if path, err := draftFile(m.options.DraftDir, thread); err == nil {
		_ = storeDraft(path+".computer", text+"\n")
	}
}

func computerHostFailed(m *Model) string {
	return m.words("Biv couldn't start using this Mac. Try again in a moment.",
		"Biv가 이 컴퓨터 조작을 시작하지 못했어요. 잠시 뒤 다시 해 주세요.")
}
