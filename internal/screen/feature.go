package screen

import (
	"cmp"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/bivlabs/biv/internal/screen/parts"
)

type feature struct {
	name string
	rank int

	synced    func(*Model) tea.Cmd
	message   func(*Model, tea.Msg) (bool, tea.Cmd)
	submitted func(*Model, submitResult) tea.Cmd
	claim     func(*Model, tea.KeyPressMsg) (bool, tea.Cmd)
	deadline  func(*Model) time.Duration

	viewOpen   func(*Model) bool
	viewKey    func(*Model, tea.KeyPressMsg) tea.Cmd
	viewFrame  func(*Model) string
	viewCursor func(*Model) *tea.Cursor
	closeView  func(*Model)

	cardOpen func(*Model) bool
	cardKey  func(*Model, tea.KeyPressMsg) tea.Cmd
	card     func(*Model, int) []string
	footer   func(*Model, parts.Frame, time.Time) (string, bool)
}

var registered []feature

func register(f feature) {
	registered = withFeature(registered, f)
}

func withFeature(list []feature, f feature) []feature {
	if slices.ContainsFunc(list, func(g feature) bool { return g.name == f.name }) {
		panic("screen: feature " + f.name + " registered twice")
	}
	list = append(slices.Clip(list), f)
	slices.SortStableFunc(list, func(a, b feature) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.name, b.name))
	})
	return list
}

func slot[T any](m *Model) *T {
	key := any((*T)(nil))
	if s, ok := m.slots[key]; ok {
		return s.(*T)
	}
	s := new(T)
	if m.slots == nil {
		m.slots = map[any]any{}
	}
	m.slots[key] = s
	return s
}

func openView(m *Model) *feature {
	for i := range m.features {
		if f := &m.features[i]; f.viewOpen != nil && f.viewOpen(m) {
			return f
		}
	}
	return nil
}

func openCard(m *Model) *feature {
	for i := range m.features {
		if f := &m.features[i]; f.cardOpen != nil && f.cardOpen(m) {
			return f
		}
	}
	return nil
}

func viewKey(m *Model, k tea.KeyPressMsg) (bool, tea.Cmd) {
	f := openView(m)
	if f == nil {
		return false, nil
	}
	if f.viewKey == nil {
		return true, nil
	}
	return true, f.viewKey(m, k)
}

func cardKey(m *Model, k tea.KeyPressMsg) (bool, tea.Cmd) {
	f := openCard(m)
	if f == nil {
		return false, nil
	}
	if f.cardKey == nil {
		return true, nil
	}
	return true, f.cardKey(m, k)
}

func claimKey(m *Model, k tea.KeyPressMsg) (bool, tea.Cmd) {
	for _, f := range m.features {
		if f.claim == nil {
			continue
		}
		if handled, cmd := f.claim(m, k); handled {
			return true, cmd
		}
	}
	return false, nil
}

func viewFrame(m *Model) (content string, cursor *tea.Cursor, open bool) {
	f := openView(m)
	if f == nil {
		return "", nil, false
	}
	if f.viewCursor != nil {
		cursor = f.viewCursor(m)
	}
	if f.viewFrame == nil {
		return "", cursor, true
	}
	return f.viewFrame(m), cursor, true
}

func closeViews(m *Model) {
	for _, f := range m.features {
		if f.closeView != nil {
			f.closeView(m)
		}
	}
}

func featureCard(m *Model, height int) (rows []string, open bool) {
	f := openCard(m)
	if f == nil {
		return nil, false
	}
	if f.card == nil {
		return nil, true
	}
	return f.card(m, height), true
}

func featureFooter(m *Model, frame parts.Frame, now time.Time) (string, bool) {
	if f := openCard(m); f != nil && f.footer != nil {
		return f.footer(m, frame, now)
	}
	return "", false
}

func featureMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	for _, f := range m.features {
		if f.message == nil {
			continue
		}
		if handled, cmd := f.message(m, msg); handled {
			return true, cmd
		}
	}
	return false, nil
}

func featureSynced(m *Model) tea.Cmd {
	var cmds []tea.Cmd
	for _, f := range m.features {
		if f.synced != nil {
			cmds = append(cmds, f.synced(m))
		}
	}
	return tea.Batch(cmds...)
}

func featureSubmitted(m *Model, r submitResult) tea.Cmd {
	var cmds []tea.Cmd
	for _, f := range m.features {
		if f.submitted != nil {
			cmds = append(cmds, f.submitted(m, r))
		}
	}
	return tea.Batch(cmds...)
}

func featureDeadline(m *Model) time.Duration {
	var soonest time.Duration
	for _, f := range m.features {
		if f.deadline == nil {
			continue
		}
		if d := f.deadline(m); d > 0 && (soonest == 0 || d < soonest) {
			soonest = d
		}
	}
	return soonest
}
