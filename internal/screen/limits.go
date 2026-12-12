package screen

import (
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

type limitsView struct {
	open bool
	top  int
}

func init() {
	register(feature{
		name: "limits", rank: 10,
		viewOpen:  limitsOpen,
		viewKey:   limitsKey,
		viewFrame: limitsFrame,
		closeView: func(m *Model) { slot[limitsView](m).open = false },
	})
}

func (m *Model) OpenLimits() {
	*slot[limitsView](m) = limitsView{open: true}
}

func limitsOpen(m *Model) bool {
	return slot[limitsView](m).open
}

func limitsKey(m *Model, k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "esc", "?":
		slot[limitsView](m).open = false
		m.help = k.String() == "?"
		if !m.help {
			return m.commitFinished()
		}
	default:
		moveLimits(m, k.String())
	}
	return nil
}

func limitsRows(m *Model) (rows []string, checked string) {
	var provider string
	if t := m.activeTurn(); t != nil {
		provider = t.Provider
	}
	now, windows := m.now(), m.plan.windows()
	plans := parts.UsagePlans(m.providers(), windows, now)
	rows = parts.UsageRowsWithAccounts(m.frame, plans, accountLabelsByPlan(m.providers()), windows, provider, now)
	return append(rows, usedPlanRows(m)...), lastChecked(m, plans, now)
}

func accountLabelsByPlan(auth []p.AuthState) map[string]string {
	labels := make(map[string]string, len(auth))
	for _, a := range auth {
		labels[a.Provider] = a.Account
	}
	return labels
}

func lastChecked(m *Model, plans []string, now time.Time) string {
	var oldest, newest time.Time
	known := false
	seeded := false
	for _, name := range plans {
		r := m.plan.seen[name]
		if !r.confirmed {
			seeded = seeded || len(r.windows) > 0
			continue
		}
		if !known || r.at.Before(oldest) {
			oldest = r.at
		}
		if !known || r.at.After(newest) {
			newest = r.at
		}
		known = true
	}
	t := m.frame.Theme
	if m.plan.asking && (!known || now.Sub(newest) >= time.Minute) {
		return t.Tool.Render(parts.RunningMark(m.spin, t.Motion)) + " " +
			t.Dim.Render(m.words("Checking latest usage...", "최신 사용량을 확인하고 있어요..."))
	}
	style := t.Faint
	head := m.words("No usage reading yet", "아직 사용량 정보를 받아오지 못했어요")
	tail := m.words("checking again soon", "잠시 후 다시 확인해요")
	if seeded {
		head = m.words("Couldn't check the latest usage yet", "최신 사용량을 아직 확인하지 못했어요")
	} else if known {
		age := now.Sub(oldest)
		when := m.words("just now", "방금 전")
		switch {
		case age >= time.Hour:
			when = fmt.Sprintf(m.frame.Copy.Footer.AgoHours, int(age/time.Hour))
		case age >= time.Minute:
			when = fmt.Sprintf(m.frame.Copy.Footer.Ago, int(age/time.Minute))
		}
		head = m.words("Last checked: ", "마지막 확인: ") + when
		if age >= 10*time.Minute {
			style = t.Warn
			tail = m.words("retrying soon", "잠시 후 다시 확인해요")
		} else {
			tail = m.words("refreshes every 1m while working, 5m idle", "작업 중 1분마다, 대기 중 5분마다 갱신")
		}
	}
	if full := head + " · " + tail; ansi.StringWidth(full) <= m.frame.Block-4 {
		head = full
	}
	return style.Render(head)
}

func moveLimits(m *Model, key string) {
	room := limitsRoom(m)
	rows, _ := limitsRows(m)
	last := max(0, len(rows)-room)
	v := slot[limitsView](m)
	switch key {
	case "up":
		v.top--
	case "down":
		v.top++
	case "pgup":
		v.top -= room
	case "pgdown":
		v.top += room
	}
	v.top = min(last, max(0, v.top))
}

func limitsRoom(m *Model) int {
	return max(1, m.frame.Height-len(m.header())-7)
}

func limitsFrame(m *Model) string {
	f := m.frame
	f.Full = true
	header := m.header()
	body, checked := limitsRows(m)
	room := limitsRoom(m)
	top := min(slot[limitsView](m).top, max(0, len(body)-room))
	closeHint := f.EscHint(f.Copy.Usage.Close)
	keys := closeHint
	if len(body) > room {
		keys += " · " + f.Copy.Detail.Scroll
	}
	card, _ := f.Card(f.Copy.Usage.Title, "/limits", checked+"\n"+keys, body[top:], 0, room+5, f.Theme.Accent)
	turn, now := m.activeTurn(), m.now()
	f.Readings = m.plan.readings(turn, m.providers(), now)
	f.AccountWarning, _ = m.signInWarning()
	f.Started = len(m.state.Order) > 0
	status := "○ " + f.Copy.Ready
	if turn != nil {
		status = "● " + f.Copy.Working
	}
	footer := f.GateFooter(status, closeHint, now)
	return f.Join(header, append([]string{""}, card...), nil, withExitNotice(m, []string{footer}), true)
}

func computerBanner(m *Model) []string {
	c, f := m.state.Computer, m.frame
	switch {
	case c == nil:
		return nil
	case c.Paused:
		line := m.words("Screen control paused. Your next message resumes it.", "화면 조작을 멈췄어요. 다음 메시지를 보내면 이어가요.")
		return []string{"  " + f.Theme.Dim.Render(ansi.Truncate(line, f.Width-2, "…"))}
	case c.Active:
		hint := f.EscHint("")
		line := m.words("Biv is using your screen", "Biv가 화면을 조작하고 있어요")
		if c.App != nil {
			format := m.words("Biv is using %s", "Biv가 %s 앱을 조작하고 있어요")
			name := ansi.Truncate(gateText(c.App.Name), max(1, f.Width-6-ansi.StringWidth(fmt.Sprintf(format, "")+" · "+hint)), "…")
			line = fmt.Sprintf(format, name)
		}
		line += " · " + hint
		return []string{"  " + f.Theme.Warn.Bold(true).Render(ansi.Truncate("▌ ! "+line, f.Width-2, "…"))}
	default:
		return nil
	}
}
