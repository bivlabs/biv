package screen

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"testing"
	"testing/synctest"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/bivlabs/biv/internal/toolwords"
)

func planModeOf(q p.TurnStartParams) string {
	if q.Options == nil {
		return ""
	}
	return q.Options.Mode
}

func planModeFileGone(t *testing.T, m *Model, thread p.ThreadID) bool {
	t.Helper()
	path, err := planModePath(m, thread)
	if err != nil {
		t.Fatal(err)
	}
	_, err = os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

func TestPlanModeLastsUntilGoAndSaysSoOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := composeScreen(t)
		var said []string
		for _, text := range []string{"plan this first. no browser", "what about a table?", "now build it", "fix it"} {
			toolLimitSend(t, m, text)
			said = append(said, m.notice)
		}
		var modes []string
		for _, q := range c.start {
			modes = append(modes, planModeOf(q))
		}
		if !slices.Equal(modes, []string{p.TurnModePlan, p.TurnModePlan, p.TurnModeGo, ""}) || c.start[3].Options != nil {
			t.Fatalf("modes %q, last start %+v", modes, c.start[len(c.start)-1])
		}
		if !slices.Equal(c.start[0].Options.ToolsOff, []string{p.ToolGroupBrowser}) {
			t.Fatalf("planning with words left out %v", c.start[0].Options.ToolsOff)
		}
		if said[0] == "" || said[1] != "" || said[2] == "" || said[3] != "" || said[0] == said[2] {
			t.Fatalf("lines %q", said)
		}
	})
}

func TestPlanModeSurvivesClosingBivAndGoEndsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		first := &nextPeer{}
		m := nextScreen(t, dir, first)
		toolLimitSend(t, m, "계획부터 세워 줘")
		if len(first.start) != 1 || planModeOf(first.start[0]) != p.TurnModePlan || planModeFileGone(t, m, "thread") {
			t.Fatalf("plan start %+v", first.start)
		}
		again := &nextPeer{}
		m = nextScreen(t, dir, again)
		toolLimitSend(t, m, "표로 보여 줘")
		toolLimitSend(t, m, "이제 만들어 줘")
		if len(again.start) != 2 || planModeOf(again.start[0]) != p.TurnModePlan || planModeOf(again.start[1]) != p.TurnModeGo ||
			!planModeFileGone(t, m, "thread") {
			t.Fatalf("after reopening %+v", again.start)
		}
		later := &nextPeer{}
		m = nextScreen(t, dir, later)
		toolLimitSend(t, m, "now build it")
		if len(later.start) != 1 || later.start[0].Options != nil {
			t.Fatalf("go words outside planning switched: %+v", later.start)
		}
	})
}

func TestPlanModeStopLeavesWithoutBuilding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := composeScreen(t)
		toolLimitSend(t, m, "plan this first")
		toolLimitSend(t, m, "stop planning")
		stopLine := m.notice
		toolLimitSend(t, m, "hello")
		if len(c.start) != 3 || planModeOf(c.start[0]) != p.TurnModePlan || c.start[1].Options != nil || c.start[2].Options != nil ||
			stopLine == "" || !planModeFileGone(t, m, m.options.Thread) {
			t.Fatalf("starts %+v, stop line %q", c.start, stopLine)
		}
	})
}

func TestPlanModeNeverSwitchesOnASteerOrARefusedStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &nextPeer{fail: []error{errors.New("lost")}}
		m := nextScreen(t, t.TempDir(), c)
		toolLimitSend(t, m, "plan this first")
		if planModeOn(m, "thread") || !planModeFileGone(t, m, "thread") {
			t.Fatal("a start that failed switched to planning")
		}
		m = nextScreen(t, t.TempDir(), &nextPeer{})
		m.Update(view.State{ActiveTurns: map[p.TurnID]p.Turn{"here": {ID: "here", Thread: "thread"}}})
		toolLimitSend(t, m, "plan this first")
		if planModeOn(m, "thread") {
			t.Fatal("a steer switched to planning")
		}
	})
}

func TestPlanModeSavedRequestPlansAndANewConversationDoesNot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		c := &nextPeer{}
		m := nextScreen(t, dir, c)
		planModeKeep(m, "thread", true)
		update(m, runningTurn("a"))
		saveNext(m, "add a table")
		update(m, endedTurn("a", p.TurnCompleted))
		if len(c.start) != 1 || planModeOf(c.start[0]) != p.TurnModePlan {
			t.Fatalf("saved request while planning: %+v", c.start)
		}
		other := New(Options{Thread: "other", DraftDir: dir}, nil)
		if planModeOn(other, "other") {
			t.Fatal("a new conversation started in planning")
		}
	})
}

func TestPlanModeUnreadableFileKeepsPlanning(t *testing.T) {
	dir := t.TempDir()
	m := New(Options{Thread: "thread", DraftDir: dir}, nil)
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if !planModeOn(m, "thread") {
		t.Fatal("an unreadable planning file did not keep planning")
	}
}

func TestPlanModeQuotedPhrasesAreInTheTable(t *testing.T) {
	for _, phrase := range []string{planModeGoEn, planModeGoKo} {
		if !toolwords.ReadPlan(phrase).Go {
			t.Fatalf("%q does not go", phrase)
		}
	}
}

func planModeMark(m *Model) bool {
	m.View()
	return m.frame.Planning
}

func TestPlanModeFooterMarkFollowsTheConversation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		m := nextScreen(t, dir, &nextPeer{})
		if planModeMark(m) {
			t.Fatal("marked before planning")
		}
		toolLimitSend(t, m, "plan this first")
		started := m.notice
		if !planModeMark(m) || started == "" {
			t.Fatalf("planning: mark %t, line %q", m.frame.Planning, started)
		}
		m = nextScreen(t, dir, &nextPeer{})
		if !planModeMark(m) {
			t.Fatal("the mark did not come back with the conversation")
		}
		toolLimitSend(t, m, "now build it")
		built := m.notice
		if planModeMark(m) || built == "" || built == started {
			t.Fatalf("after go: mark %t, line %q", m.frame.Planning, built)
		}
		toolLimitSend(t, m, "계획부터 세워 줘")
		toolLimitSend(t, m, "계획 그만")
		stopped := m.notice
		if planModeMark(m) || stopped == "" || stopped == started || stopped == built {
			t.Fatalf("after stop: mark %t, line %q", m.frame.Planning, stopped)
		}
		other := New(Options{Thread: "other", DraftDir: dir}, nil)
		if planModeMark(other) {
			t.Fatal("another conversation was marked")
		}
	})
}
