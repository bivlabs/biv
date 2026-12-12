package screen

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

func TestEscHintsFollowActiveControl(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		for _, scene := range []string{"approval", "tiny", "required", "composer", "limits"} {
			t.Run(lang+"/"+scene, func(t *testing.T) {
				m, peer, _, state := gateFixture(t, lang)
				c, q := m.frame.Copy, parts.QuestionWords(lang)
				_, cancel, _ := strings.Cut(c.AllowCancel, " · ")
				anchor, normal := q.Move, cancel
				switch scene {
				case "tiny":
					m.Update(tea.WindowSizeMsg{Width: 45, Height: 2})
					anchor, _, _ = strings.Cut(c.AllowCancel, " · ")
				case "required":
					question := state.Questions["a"]
					question.Required = true
					state.Approvals, state.Questions["a"] = nil, question
					normal = ""
				case "composer":
					state.Approvals, state.Questions = nil, nil
					anchor, normal = c.Footer.Steer, "Esc "+c.Footer.Stop
				case "limits":
					m.OpenLimits()
					anchor, normal = c.Ready, c.Usage.Close
					state.ActiveTurns = nil
				}
				for _, step := range []struct {
					name     string
					computer *p.Computer
					active   bool
				}{
					{"active", &p.Computer{Active: true}, true},
					{"paused", &p.Computer{Active: true, Paused: true}, false},
					{"inactive", &p.Computer{}, false},
					{"absent", nil, false},
				} {
					state.Computer = step.computer
					m.Update(state)
					var row string
					for line := range strings.SplitSeq(ansi.Strip(m.View().Content), "\n") {
						if strings.Contains(line, anchor) {
							row = line
							break
						}
					}
					want := normal
					if step.active {
						want = c.StopControl
					}
					if row == "" || !strings.Contains(row, want) || strings.Contains(strings.Replace(row, want, "", 1), "Esc") ||
						!step.active && strings.Contains(row, c.StopControl) {
						t.Errorf("%s: wrong Esc hint on row %q (want %q)", step.name, row, want)
					}
					if scene == "limits" && step.active {
						sendKey(t, m, tea.KeyEscape)
						if !limitsOpen(m) || len(peer.pauses) != 1 || !peer.pauses[0].Paused {
							t.Fatal("first Esc must pause control without closing limits")
						}
					}
				}
				if scene == "limits" {
					press(m, tea.KeyEscape, false)
					if limitsOpen(m) || len(peer.pauses) != 1 {
						t.Fatal("ordinary Esc must close limits without another pause")
					}
				}
			})
		}
	}
}

func TestActiveAppEscapeWinsOverGate(t *testing.T) {
	var trace struct {
		Updates  []p.ComputerChanged   `json:"updates"`
		Request  p.ComputerPauseParams `json:"request"`
		Reply    p.ComputerResult      `json:"reply"`
		Rejected bool                  `json:"action_rejected"`
		Acts     int                   `json:"helper_actions"`
	}
	raw, err := os.ReadFile("../../core/protocol/testdata/gate-active-app.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &trace); err != nil {
		t.Fatal(err)
	}
	for _, scene := range []string{"card", "modal", "armed-exit", "tiny", "tiny-history"} {
		t.Run(scene, func(t *testing.T) {
			m, r, _, s := gateFixture(t, "en")
			apply := func(u p.ComputerChanged) {
				t.Helper()
				params, err := json.Marshal(u)
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Apply(p.Message{Method: "computer/updated", Params: params}); err != nil {
					t.Fatal(err)
				}
				m.Update(s)
			}
			var paused p.ComputerChanged
			for _, u := range trace.Updates {
				if u.Computer.Paused {
					paused = u
					break
				}
				apply(u)
			}
			if c := m.state.Computer; c == nil || !c.Active || c.App == nil || *c.App != (p.ComputerApp{Name: "Field Notes", BundleID: "example.notes"}) {
				t.Fatalf("wrong active target: %+v", c)
			}
			switch scene {
			case "modal":
				m.OpenLimits()
			case "armed-exit":
				press(m, 'c', true)
				if !m.exit.armed {
					t.Fatal("exit not armed")
				}
			case "tiny", "tiny-history":
				m.Update(tea.WindowSizeMsg{Width: 45, Height: 2})
				m.historyBlocked = scene == "tiny-history"
			}
			frame := ansi.Strip(m.View().Content)
			if scene == "card" {
				checkGolden(t, "active-app", frame)
			}
			card := m.gates.front()
			if card == nil {
				t.Fatal("no pending approval")
			}
			before := *card
			repeat := func() {
				t.Helper()
				if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape, IsRepeat: true}); cmd != nil {
					t.Fatal("repeat dispatched")
				}
			}
			repeat()
			sendKey(t, m, tea.KeyEscape)
			repeat()
			if len(r.pauses) != 1 || r.pauses[0].Paused != trace.Request.Paused || r.pauses[0].RequestKey == "" {
				t.Fatalf("pause requests: %+v", r.pauses)
			}
			if !trace.Reply.Computer.Paused || !trace.Rejected || trace.Acts != 0 {
				t.Fatal("pending helper action was not rejected")
			}
			apply(paused)
			repeat()
			if len(r.decisions)+len(r.answers)+len(r.stops) != 0 || m.gates.front() != card || !reflect.DeepEqual(*card, before) ||
				m.state.Computer.App != nil || !m.state.Computer.Paused || m.exit.armed || scene == "modal" && !limitsOpen(m) {
				t.Fatal("stop changed the pending card, closed the modal, or left control active")
			}
		})
	}
}
