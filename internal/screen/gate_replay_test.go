package screen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func TestGateCardRecordedLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, client, settled string
		watchOnly             bool
	}{
		{"approval", "a", "Already allowed in another window.", false},
		{"approval", "b", "✓ Allowed · Allow a change outside this workspace?", false},
		{"question", "a", "Reading list → By author", false},
		{"approval", "a", "Already allowed in another window.", true},
		{"question", "a", "Answered in another window · Reading list → By author", true},
	} {
		t.Run(tc.name+tc.client, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				raw, err := os.ReadFile(filepath.Join("..", "..", "core", "protocol", "testdata", "flows", tc.name+".jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				m, recorder, _, _ := gateFixture(t, "en")
				var state view.State
				var request tea.Cmd
				var opened, closed bool
				for line := range bytes.Lines(raw) {
					var event struct {
						Dir, Conn string
						Msg       p.Message
					}
					if err := json.Unmarshal(line, &event); err != nil {
						t.Fatal(err)
					}
					if event.Conn != tc.client {
						continue
					}
					msg := event.Msg
					if tc.watchOnly && msg.ID == "3" {
						continue
					}
					switch {
					case event.Dir == "to_engine" && msg.ID == "3":
						key := tea.KeyEnter
						if tc.name == "approval" && tc.client == "a" {
							key = tea.KeyEscape
						}
						request = press(m, key, false)
						if request == nil {
							t.Fatal("recorded response unavailable on screen")
						}
						continue
					case event.Dir != "to_screen":
						continue
					case msg.ID == "2":
						var attach p.AttachResult
						if err := json.Unmarshal(msg.Result, &attach); err != nil {
							t.Fatal(err)
						}
						if err := state.Reset(attach); err != nil {
							t.Fatal(err)
						}
						m.options.Thread = attach.Snapshot.Running[0].Thread
					case msg.ID == "3":
						if msg.Error != nil {
							recorder.err = msg.Error
						}
						r := request().(gateReply)
						if r.err == nil {
							if tc.name == "approval" {
								var v p.ApprovalResult
								if err := json.Unmarshal(msg.Result, &v); err != nil {
									t.Fatal(err)
								}
								r.approval = &v.Approval
							} else {
								var v p.QuestionResult
								if err := json.Unmarshal(msg.Result, &v); err != nil {
									t.Fatal(err)
								}
								r.question = &v.Question
							}
						}
						m.Update(r)
					case msg.Kind() == p.KindNotification:
						if err := state.Apply(msg); err != nil {
							t.Fatal(err)
						}
					default:
						continue
					}
					m.Update(state)
					frame := ansi.Strip(m.View().Content)
					switch msg.Method {
					case "approval/requested", "question/requested":
						opened = strings.Contains(frame, "Waiting 1 / 1")
					case "approval/resolved", "question/answered":
						closed = !strings.Contains(frame, "Waiting 1 / 1") && strings.Count(frame, tc.settled) == 1
					}
				}
				if !opened || !closed || strings.Count(ansi.Strip(m.View().Content), tc.settled) != 1 {
					t.Fatalf("open=%t closed=%t final:\n%s", opened, closed, ansi.Strip(m.View().Content))
				}
			})
		})
	}
}

func TestRemoteQuestionClosesBeforeLosingReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, _, s := gateFixture(t, "en")
		s.Approvals = nil
		m.Update(s)
		m.View()
		send := press(m, tea.KeyEnter, false)
		if send == nil {
			t.Fatal("no question request")
		}
		q := s.Questions["a"]
		q.Answer = &p.Answer{Choices: []string{"night"}}
		s.Questions = nil
		s.Resolution = &view.GateResolution{Seq: 12, Question: &q}
		m.Update(s)
		if strings.Contains(m.View().Content, "Waiting 1 /") {
			t.Fatal("waited for our reply instead of closing on notification")
		}
		r.err = &p.Error{Data: &p.ErrorData{Kind: p.ErrAlreadyDecided, Question: &q}}
		m.Update(send())
		frame := ansi.Strip(m.View().Content)
		if strings.Count(frame, "Answered in another window") != 1 || !strings.Contains(frame, "Which style? → Night") {
			t.Fatal(frame)
		}
	})
}
