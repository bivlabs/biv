package screen

import (
	"strings"
	"testing"
	"testing/synctest"

	"charm.land/lipgloss/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/toolwords"
)

func TestOnceWordsGoWithThatRequestOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := composeScreen(t)
		toolLimitSend(t, m, "fix the login. just for this task, also run   the linter.")
		said := m.notice
		toolLimitSend(t, m, "fix it")
		if len(c.start) != 2 || c.start[0].Text != "fix the login." || c.start[0].Options == nil ||
			c.start[0].Options.Instruction != "run   the linter" || c.start[0].Options.Mode != "" || c.start[0].Options.ToolsOff != nil {
			t.Fatalf("first start %+v", c.start)
		}
		if said == "" || said != onceLine(m, toolwords.Once{Instruction: "run the linter"}) {
			t.Fatalf("notice %q", said)
		}
		if c.start[1].Options != nil || c.start[1].Text != "fix it" || m.notice != "" {
			t.Fatalf("the next request carried it: %+v notice %q", c.start[1], m.notice)
		}
	})
}

func TestOnceWordsWithoutThemTheStartIsUnchanged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := composeScreen(t)
		for _, text := range []string{"fix the login", "just for this task, also run the linter.",
			"fix it. " + "just for this task, also " + strings.Repeat("check ", 200)} {
			toolLimitSend(t, m, text)
		}
		for i, start := range c.start {
			if start.Options != nil {
				t.Fatalf("start %d carried options %+v", i, start.Options)
			}
		}
		if len(c.start) != 3 || c.start[0].Text != "fix the login" || c.start[1].Text != "just for this task, also run the linter." ||
			!strings.HasSuffix(c.start[2].Text, "check ") {
			t.Fatalf("starts %+v", c.start)
		}
		if m.notice != onceLine(m, toolwords.Once{TooLong: true}) || m.notice == "" {
			t.Fatalf("too long said %q", m.notice)
		}
	})
}

func TestOnceWordsKeepPlanningAndToolLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := composeScreen(t)
		toolLimitSend(t, m, "plan this first. just read. just for this task, also write the notes file.")
		o := c.start[0].Options
		if len(c.start) != 1 || o == nil || o.Mode != p.TurnModePlan || o.Instruction != "write the notes file" ||
			len(o.ToolsOff) != 1 || o.ToolsOff[0] != p.ToolGroupChanges || c.start[0].Text != "plan this first. just read." {
			t.Fatalf("start %+v options %+v", c.start, o)
		}
		if !strings.HasSuffix(m.notice, onceLine(m, toolwords.Once{Instruction: "write the notes file"})) {
			t.Fatalf("notice %q", m.notice)
		}
	})
}

func TestOnceWordsLongInstructionFitsTheNotice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := composeScreen(t)
		asked := "run the linter on every package and then " + strings.Repeat("check the docs ", 8) + "too"
		toolLimitSend(t, m, "fix the login. just for this task, also "+asked+".")
		fitted := parts.FitText(asked, 44)
		if len(c.start) != 1 || c.start[0].Options == nil || c.start[0].Options.Instruction != asked {
			t.Fatalf("starts %+v", c.start)
		}
		if fitted == "" || fitted == asked || lipgloss.Width(fitted) > 44 || !strings.HasSuffix(m.notice, fitted) ||
			m.notice != onceLine(m, toolwords.Once{Instruction: asked}) {
			t.Fatalf("notice %q, fitted %q (%d cells)", m.notice, fitted, lipgloss.Width(fitted))
		}
	})
}

func TestOnceWordsSavedNextRequestCarriesThem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &nextPeer{}
		m := nextScreen(t, t.TempDir(), c)
		update(m, runningTurn("a"))
		saveNext(m, "fix it. just for this task, also run the linter.")
		update(m, endedTurn("a", p.TurnCompleted))
		if len(c.start) != 1 || c.start[0].Text != "fix it." || c.start[0].Options == nil ||
			c.start[0].Options.Instruction != "run the linter" {
			t.Fatalf("starts %+v", c.start)
		}
	})
}
