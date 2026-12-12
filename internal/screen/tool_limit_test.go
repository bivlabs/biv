package screen

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/bivlabs/biv/internal/toolwords"
)

func toolLimitSend(t *testing.T, m *Model, text string) {
	t.Helper()
	m.Update(tea.PasteMsg{Content: text})
	sendKey(t, m, tea.KeyEnter)
}

func TestToolLimitWordsLimitOnlyThatRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := composeScreen(t)
		toolLimitSend(t, m, "do this without the browser")
		said := m.notice
		toolLimitSend(t, m, "fix it")
		if len(c.start) != 2 || c.start[0].Options == nil || !slices.Equal(c.start[0].Options.ToolsOff, []string{p.ToolGroupBrowser}) ||
			c.start[0].Options.NoTools || said != toolLimitLine(m, toolwords.Limit{Off: []string{p.ToolGroupBrowser}}) {
			t.Fatalf("first start %+v notice %q", c.start, said)
		}
		if c.start[1].Options != nil || m.notice != "" {
			t.Fatalf("the next request was limited: %+v notice %q", c.start[1], m.notice)
		}
	})
}

func TestToolLimitNoToolsKeepsTheSkillsOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := composeScreen(t)
		fake := &skillsOffFake{off: []string{"pack/alpha"}}
		m.options.SkillsOff = fake.read
		toolLimitSend(t, m, "도구 없이 답해 줘")
		said := m.notice
		toolLimitSend(t, m, "just read, change nothing")
		if said == "" || said != toolLimitLine(m, toolwords.Limit{None: true}) || m.notice != toolLimitLine(m, toolwords.Limit{Off: []string{p.ToolGroupChanges}}) || said == m.notice {
			t.Fatalf("lines %q then %q", said, m.notice)
		}
		if len(c.start) != 2 || c.start[0].Options == nil || !c.start[0].Options.NoTools || c.start[0].Options.ToolsOff != nil ||
			!slices.Equal(c.start[0].Options.SkillsOff, []string{"pack/alpha"}) {
			t.Fatalf("no tools: %+v", c.start)
		}
		if o := c.start[1].Options; o == nil || o.NoTools || !slices.Equal(o.ToolsOff, []string{p.ToolGroupChanges}) ||
			!slices.Equal(o.SkillsOff, []string{"pack/alpha"}) {
			t.Fatalf("read only: %+v", c.start[1])
		}
	})
}

func TestToolLimitUnknownToolSendsNoLimitAndSaysSo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := composeScreen(t)
		toolLimitSend(t, m, "without the foo tool")
		if len(c.start) != 1 || c.start[0].Options != nil || m.notice == "" {
			t.Fatalf("starts %+v notice %q", c.start, m.notice)
		}
	})
}

func TestToolLimitSteerIsNeverLimited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := composeScreen(t)
		m.Update(view.State{ActiveTurns: map[p.TurnID]p.Turn{"here": {ID: "here", Thread: m.options.Thread}}})
		toolLimitSend(t, m, "just read")
		if len(c.start) != 0 || len(c.steer) != 1 || c.steer[0].Text != "just read" {
			t.Fatalf("starts %+v steers %+v", c.start, c.steer)
		}
	})
}

func TestToolLimitSavedNextRequestIsLimitedAndSaysSo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &nextPeer{}
		m := nextScreen(t, t.TempDir(), c)
		update(m, runningTurn("a"))
		saveNext(m, "read only. why does it fail?", "now fix it")
		update(m, endedTurn("a", p.TurnCompleted))
		if len(c.start) != 1 || c.start[0].Options == nil || !slices.Equal(c.start[0].Options.ToolsOff, []string{p.ToolGroupChanges}) ||
			m.notice == "" || m.notice == m.frame.Copy.Next.Started {
			t.Fatalf("starts %+v notice %q", c.start, m.notice)
		}
		update(m, runningTurn("b"))
		update(m, endedTurn("b", p.TurnCompleted))
		if len(c.start) != 2 || c.start[1].Options != nil {
			t.Fatalf("the later saved request was limited: %+v", c.start)
		}
	})
}

func terminalPathOf(start p.TurnStartParams) string {
	if start.Options == nil || start.Options.ExecutionPath == nil {
		return "<none>"
	}
	return *start.Options.ExecutionPath
}

func TestTerminalPathGoesWithEveryStart(t *testing.T) {
	const path = "/term/bin:/usr/bin"
	synctest.Test(t, func(t *testing.T) {
		m, c := composeScreen(t)
		toolLimitSend(t, m, "fix it")
		if data, err := json.Marshal(c.start[0]); err != nil || strings.Contains(string(data), `"options"`) {
			t.Fatalf("a screen without a path sent options: %s %v", data, err)
		}
		m.options.ExecutionPath = new(path)
		toolLimitSend(t, m, "fix it again")
		m.options.SkillsOff = (&skillsOffFake{off: []string{"pack/alpha"}}).read
		toolLimitSend(t, m, "do this without the browser")
		if len(c.start) != 3 || terminalPathOf(c.start[1]) != path || terminalPathOf(c.start[2]) != path ||
			!slices.Equal(c.start[2].Options.SkillsOff, []string{"pack/alpha"}) ||
			!slices.Equal(c.start[2].Options.ToolsOff, []string{p.ToolGroupBrowser}) {
			t.Fatalf("starts %+v", c.start)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c := &nextPeer{}
		m := nextScreen(t, t.TempDir(), c)
		m.options.ExecutionPath = new(path)
		update(m, runningTurn("a"))
		saveNext(m, "now fix it")
		update(m, endedTurn("a", p.TurnCompleted))
		if len(c.start) != 1 || terminalPathOf(c.start[0]) != path {
			t.Fatalf("saved start %+v", c.start)
		}
	})
}
