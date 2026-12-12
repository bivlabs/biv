package screen

import (
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestTypedAnswerSourceOnQuestionCard(t *testing.T) {
	for _, tc := range []struct {
		name     string
		multiple bool
		check    bool
		paste    string
		keys     []string
		want     p.InputSource
	}{
		{name: "typed", keys: []string{"옅은", " ", "파랑"}, want: p.InputTyped},
		{name: "typed-newline", keys: []string{"옅은", "\n", "파랑"}, want: p.InputTyped},
		{name: "pasted-part", paste: "옅은 ", keys: []string{"파랑"}, want: p.InputPasted},
		{name: "pasted-only", paste: "옅은 파랑", want: p.InputPasted},
		{name: "typed-with-choice", multiple: true, check: true, keys: []string{"파랑"}},
		{name: "choice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, r, _, s := gateFixture(t, "en")
				q := s.Questions["a"]
				q.Multiple = tc.multiple
				s.Approvals, s.Questions["a"] = nil, q
				m.Update(s)
				m.View()
				if tc.check {
					m.Update(tea.KeyPressMsg{Code: ' ', Text: " "})
				}
				if tc.paste != "" || len(tc.keys) != 0 {
					press(m, tea.KeyDown, false)
					press(m, tea.KeyDown, false)
				}
				if tc.paste != "" {
					m.Update(tea.PasteMsg{Content: tc.paste})
				}
				for _, k := range tc.keys {
					if k == "\n" {
						m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
						continue
					}
					m.Update(tea.KeyPressMsg{Code: tea.KeyExtended, Text: k})
				}
				sendKey(t, m, tea.KeyEnter)
				if len(r.answers) != 1 || r.answers[0].InputSource != tc.want {
					t.Fatalf("answers %+v; want source %q", r.answers, tc.want)
				}
			})
		})
	}
}
