package screen

import (
	"cmp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
)

func featureNames(list []feature) []string {
	var names []string
	for _, f := range list {
		names = append(names, f.name)
	}
	return names
}

func TestFeaturesSortByRankThenName(t *testing.T) {
	want := []string{"a", "b", "c", "d"}
	for _, order := range [][]feature{
		{{name: "d", rank: 2}, {name: "c", rank: 1}, {name: "b", rank: 1}, {name: "a", rank: 0}},
		{{name: "b", rank: 1}, {name: "a", rank: 0}, {name: "d", rank: 2}, {name: "c", rank: 1}},
		{{name: "a", rank: 0}, {name: "b", rank: 1}, {name: "c", rank: 1}, {name: "d", rank: 2}},
	} {
		var list []feature
		for _, f := range order {
			list = withFeature(list, f)
		}
		if got := featureNames(list); !slices.Equal(got, want) {
			t.Errorf("registered %v, got %v", featureNames(order), got)
		}
	}
	if !slices.IsSortedFunc(registered, func(a, b feature) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.name, b.name))
	}) {
		t.Errorf("shared registry out of order: %v", featureNames(registered))
	}
}

func TestFeatureNameRegisteredTwicePanics(t *testing.T) {
	list := withFeature(nil, feature{name: "x", rank: 1})
	defer func() {
		if recover() == nil {
			t.Fatal("a second feature named x was accepted")
		}
	}()
	withFeature(list, feature{name: "x", rank: 2})
}

type probePing struct{}

type probePong struct{}

type probeState struct {
	viewOpen, cardOpen bool
	deadline           time.Duration
	synced, submitted  int
	messages, claimed  int
	viewKeys, cardKeys []string
}

func probe() feature {
	return feature{
		name: "probe", rank: 0,
		synced: func(m *Model) tea.Cmd { slot[probeState](m).synced++; return nil },
		message: func(m *Model, msg tea.Msg) (bool, tea.Cmd) {
			if _, ok := msg.(probePing); !ok {
				return false, nil
			}
			slot[probeState](m).messages++
			return true, func() tea.Msg { return probePong{} }
		},
		submitted: func(m *Model, _ submitResult) tea.Cmd { slot[probeState](m).submitted++; return nil },
		claim: func(m *Model, k tea.KeyPressMsg) (bool, tea.Cmd) {
			if k.String() != "z" {
				return false, nil
			}
			slot[probeState](m).claimed++
			return true, nil
		},
		deadline: func(m *Model) time.Duration { return slot[probeState](m).deadline },
		viewOpen: func(m *Model) bool { return slot[probeState](m).viewOpen },
		viewKey: func(m *Model, k tea.KeyPressMsg) tea.Cmd {
			s := slot[probeState](m)
			s.viewKeys = append(s.viewKeys, k.String())
			return nil
		},
		viewFrame: func(*Model) string { return "probe view" },
		closeView: func(m *Model) { slot[probeState](m).viewOpen = false },
		cardOpen:  func(m *Model) bool { return slot[probeState](m).cardOpen },
		cardKey: func(m *Model, k tea.KeyPressMsg) tea.Cmd {
			s := slot[probeState](m)
			s.cardKeys = append(s.cardKeys, k.String())
			return nil
		},
		card:   func(*Model, int) []string { return []string{"probe card"} },
		footer: func(*Model, parts.Frame, time.Time) (string, bool) { return "probe footer", true },
	}
}

func probeScreen(t *testing.T, withProbe bool) *Model {
	t.Helper()
	m := New(Options{Thread: "thread", Language: "en", DraftDir: t.TempDir()}, nil)
	if withProbe {
		m.features = withFeature(m.features, probe())
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return m
}

func carries(cmd tea.Cmd, want tea.Msg) bool {
	if cmd == nil {
		return false
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		return slices.ContainsFunc(msg, func(c tea.Cmd) bool { return carries(c, want) })
	default:
		return msg == want
	}
}

func TestFeatureHooksReachOneModelOnly(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	m, other := probeScreen(t, true), probeScreen(t, false)
	s := slot[probeState](m)

	_, cmd := m.Update(probePing{})
	if s.messages != 1 || !carries(cmd, probePong{}) {
		t.Fatalf("message: handled %d", s.messages)
	}
	m.Update(submitResult{})
	m.Update(view.State{})
	if s.submitted != 1 || s.synced != 1 {
		t.Fatalf("submitted %d synced %d", s.submitted, s.synced)
	}

	m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if s.claimed != 1 || m.input.text != "a" {
		t.Fatalf("claimed %d, composer %q", s.claimed, m.input.text)
	}

	s.viewOpen = true
	for _, k := range []tea.KeyPressMsg{{Code: 'q', Text: "q"}, {Code: tea.KeyUp}, {Code: 'z', Text: "z"}, {Code: tea.KeyEscape}} {
		m.Update(k)
	}
	if v := m.View(); !slices.Equal(s.viewKeys, []string{"q", "up", "z", "esc"}) || s.claimed != 1 || m.input.text != "a" ||
		!v.AltScreen || v.Content != "probe view" {
		t.Fatalf("view keys %v claimed %d composer %q content %q", s.viewKeys, s.claimed, m.input.text, v.Content)
	}
	closeViews(m)

	s.cardOpen = true
	m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	content := m.View().Content
	if !slices.Equal(s.cardKeys, []string{"q"}) || m.input.text != "a" || m.composerFocused() ||
		!strings.Contains(content, "probe card") || !strings.Contains(content, "probe footer") {
		t.Fatalf("card keys %v composer %q focused %v\n%s", s.cardKeys, m.input.text, m.composerFocused(), content)
	}

	if slices.Contains(featureNames(other.features), "probe") || slices.Contains(featureNames(registered), "probe") {
		t.Fatal("the probe leaked into another model or the shared registry")
	}
	if o := slot[probeState](other); o.messages+o.synced+o.submitted+o.claimed != 0 || strings.Contains(other.View().Content, "probe") {
		t.Fatal("another model saw the probe's state")
	}
}

func TestFeatureDeadlineShortensTheNextTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		t.Setenv("BIV_MOTION", "off")
		m := probeScreen(t, true)
		m.tickPending = false
		slot[probeState](m).deadline = 2 * time.Second
		tick := m.elapsedTick()
		if tick == nil {
			t.Fatal("no tick for the deadline")
		}
		start := time.Now()
		if _, ok := tick().(elapsedTick); !ok || time.Since(start) != 2*time.Second {
			t.Fatalf("ticked after %v", time.Since(start))
		}
	})
}
