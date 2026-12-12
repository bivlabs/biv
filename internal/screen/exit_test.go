package screen

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/colorprofile"
)

func requireQuit(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("missing quit")
	}
	if msg := cmd(); msg != tea.Quit() {
		t.Fatalf("want quit, got %T", msg)
	}
}

func TestExitArming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, peer, _, _ := gateFixture(t, "en")
		typeKeys(m, "draft")
		before := m.View().Content
		first := press(m, 'c', true)
		if first == nil || m.View().Content == before {
			t.Fatal("first press did not show a notice and schedule disarming")
		}
		if _, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl, IsRepeat: true}); cmd != nil {
			t.Fatal("held key confirmed the exit")
		}
		press(m, tea.KeyLeft, false)
		if m.View().Content != before || m.input.text != "draft" {
			t.Fatal("other key did not disarm or changed the draft")
		}
		second := press(m, 'c', true)
		expired, ok := first().(exitExpired)
		if !ok {
			t.Fatal("first press sent something other than its expiry")
		}
		m.Update(expired)
		if !m.exit.armed {
			t.Fatal("older timer disarmed a newer confirmation")
		}
		m.Update(second())
		if m.View().Content != before || m.exit.armed || len(peer.stops) != 0 {
			t.Fatal("expiry sent work or left the notice visible")
		}
		press(m, 'c', true)
		requireQuit(t, press(m, 'c', true))
		if m.input.text != "draft" || len(peer.stops) != 0 {
			t.Fatal("idle exit changed the draft or sent a stop")
		}
	})
}

func TestExitAcrossScreens(t *testing.T) {
	for _, scene := range []string{"question", "approval", "details", "limits", "conversations", "help", "sign-in", "reconnecting", "tiny"} {
		t.Run(scene, func(t *testing.T) {
			m, peer, _, s := gateFixture(t, "ko")
			typeKeys(m, "draft")
			switch scene {
			case "question", "approval", "details":
				if scene == "question" {
					s.Approvals = nil
				}
				m.Update(s)
				if scene == "details" {
					press(m, 'o', true)
				}
			case "limits":
				m.OpenLimits()
			case "conversations":
				m.list = &conversationList{}
			case "help":
				m.help = true
			case "sign-in":
				m.accounts.phase = choosePlan
			case "reconnecting":
				m.link = reconnecting
			case "tiny":
				s.Approvals = nil
				m.Update(s)
				m.Update(tea.WindowSizeMsg{Width: 52, Height: 12})
			}
			before := m.View().Content
			press(m, 'c', true)
			v := m.View().Content
			if scene == "tiny" && !strings.Contains(v, before) {
				t.Fatal("notice hid the card that still owns Enter")
			}
			row := exitNotice(m)
			if row == "" || !strings.Contains(v, row) || len(peer.stops) != 0 {
				t.Fatal("notice not visible or sent a stop", v)
			}
			if len(m.state.ActiveTurns) == 0 {
				requireQuit(t, press(m, 'c', true))
			} else {
				m.gates.peer = nil
				if cmd := press(m, 'c', true); cmd != nil || !m.exit.failed || !strings.Contains(m.View().Content, exitNotice(m)) {
					t.Fatal("failed exit was hidden or handled by a modal")
				}
			}
			if m.input.text != "draft" || len(peer.decisions)+len(peer.answers) != 0 {
				t.Fatal("exit changed input or answered a card")
			}
		})
	}
}

func TestExitFrames(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		for _, scene := range []string{"idle", "running"} {
			m, _, _, _ := gateFixture(t, lang)
			t.Setenv("BIV_THEME", "dark")
			t.Setenv("NO_COLOR", "")
			m.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
			if scene == "running" {
				m.Update(view.State{ActiveTurns: map[p.TurnID]p.Turn{"t": {ID: "t", Thread: "thread"}}})
			}
			press(m, 'c', true)
			checkGolden(t, "exit-"+lang+"-"+scene+"-80x24", m.View().Content)
		}
	}
}

type stopCall struct {
	ctx   context.Context
	query p.TurnStopParams
	ack   chan error
}

type exitCleanupRecorder struct {
	*gateRecorder
	cleanup func(context.Context, p.ProcessCleanupParams) error
}

func (r exitCleanupRecorder) CleanupProcesses(ctx context.Context, q p.ProcessCleanupParams) (p.ProcessListResult, error) {
	return p.ProcessListResult{}, r.cleanup(ctx, q)
}

func TestExitCleanupFolder(t *testing.T) {
	for _, tc := range []struct{ name, thread, launch, want string }{
		{"no folder", "", "", ""},
		{"relative folder", "", "bookshop", ""},
		{"conversation record missing", "thread", "/launch", "/launch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, gates, _, _ := gateFixture(t, "en")
				m.options.Thread, m.options.Workspace = p.ThreadID(tc.thread), tc.launch
				m.Update(view.State{Threads: map[p.ThreadID]p.Thread{}})
				var got []string
				r := exitCleanupRecorder{gateRecorder: gates}
				r.cleanup = func(_ context.Context, q p.ProcessCleanupParams) error {
					got = append(got, q.Workspace)
					return nil
				}
				m.gates.peer = r
				press(m, 'c', true)
				cmd := press(m, 'c', true)
				if tc.want == "" {
					requireQuit(t, cmd)
					if len(got) != 0 {
						t.Fatalf("cleanup sent without a usable folder: %q", got)
					}
					return
				}
				batch := cmd().(tea.BatchMsg)
				results := make(chan tea.Msg, len(batch))
				for _, run := range batch {
					go func() { results <- run() }()
				}
				_, cmd = m.Update(<-results)
				synctest.Wait()
				requireQuit(t, cmd)
				if len(got) != 1 || got[0] != tc.want {
					t.Fatalf("cleanup folders: %q, want %q", got, tc.want)
				}
			})
		})
	}
}

func TestExitCleansUpAfterTurns(t *testing.T) {
	for _, scenario := range []string{"idle", "running", "refused", "deadline"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, gates, _, _ := gateFixture(t, "en")
				m.options.Thread, m.options.Workspace = "", "/launch"
				state := view.State{Threads: map[p.ThreadID]p.Thread{"thread": {Workspace: "/original"}}}
				if scenario == "running" {
					m.options.Thread = "thread"
					state.ActiveTurns = map[p.TurnID]p.Turn{"target": {Thread: "thread"}}
				}
				m.Update(state)
				r := exitCleanupRecorder{gateRecorder: gates}
				var calls int
				var turnCtx context.Context
				gates.stop = func(ctx context.Context, q p.TurnStopParams) error {
					turnCtx = ctx
					return nil
				}
				r.cleanup = func(ctx context.Context, q p.ProcessCleanupParams) error {
					calls++
					want := "/launch"
					if scenario == "running" {
						want = "/original"
						if ctx != turnCtx {
							t.Error("cleanup did not share the turn-stop context")
						}
					}
					if q.Workspace != want || q.RequestKey == "" {
						t.Errorf("cleanup request: %+v, want %s", q, want)
					}
					if scenario == "refused" {
						return errors.New("refused")
					}
					if scenario == "deadline" {
						<-ctx.Done()
						return ctx.Err()
					}
					return nil
				}
				m.gates.peer = r
				press(m, 'c', true)
				cmd := press(m, 'c', true)
				batch := cmd().(tea.BatchMsg)
				results := make(chan tea.Msg, len(batch))
				for _, run := range batch {
					go func() { results <- run() }()
				}
				if scenario == "running" {
					_, cmd = m.Update(<-results)
					if cmd != nil || turnCtx == nil || calls != 0 {
						t.Fatal("cleanup must wait for the acknowledged turn to end")
					}
					m.options.Thread = ""
					delete(state.ActiveTurns, "target")
					_, cmd = m.Update(state)
					if cmd == nil {
						t.Fatal("missing cleanup after end")
					}
					results <- cmd()
				}
				_, cmd = m.Update(<-results)
				synctest.Wait()
				if calls != 1 {
					t.Fatalf("cleanup called %d times", calls)
				}
				if scenario == "refused" || scenario == "deadline" {
					if cmd != nil || m.exit.wait != nil || !m.exit.failed || !strings.Contains(m.View().Content, m.frame.Copy.StopFailed) {
						t.Fatal("cleanup failure did not keep the screen open with its notice")
					}
				} else {
					requireQuit(t, cmd)
				}
			})
		})
	}
}

func TestExitWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name    string
		current p.ThreadID
		want    p.TurnID
	}{
		{"only foreign work", "current", ""},
		{"same folder other conversation", "current", "local"},
		{"current conversation without thread record", "missing", "own"},
		{"start screen uses launch folder", "", "foreign"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, peer, _, _ := gateFixture(t, "en")
				m.options.Thread, m.options.Workspace = tc.current, "/tmp/bookshop"
				if tc.current == "" || tc.current == "missing" {
					m.options.Workspace = "/private/tmp/music"
				}
				state := view.State{
					Threads: map[p.ThreadID]p.Thread{
						"current": {Workspace: "/private/tmp/bookshop"},
						"sibling": {Workspace: "/private/tmp/bookshop"},
						"away":    {Workspace: "/private/tmp/music"},
					},
					ActiveTurns: map[p.TurnID]p.Turn{
						"foreign": {Thread: "away"}, "unknown": {Thread: "unlisted"}, "orphan": {},
					},
				}
				if tc.want == "local" {
					state.ActiveTurns["local"] = p.Turn{}
					state.TurnThreads = map[p.TurnID]p.ThreadID{"local": "sibling"}
				}
				if tc.want == "own" {
					state.ActiveTurns["own"] = p.Turn{Thread: tc.current}
				}
				m.Update(state)
				press(m, 'c', true)
				if tc.want == "" {
					if !strings.Contains(m.View().Content, m.frame.Copy.Leave) {
						t.Fatal("foreign work changed the idle exit notice")
					}
					requireQuit(t, press(m, 'c', true))
					if len(peer.stops) != 0 {
						t.Fatal("stopped foreign work", peer.stops)
					}
					return
				}
				if !strings.Contains(m.View().Content, m.frame.Copy.StopAndLeave) {
					t.Fatal("missing stop warning for targeted turn")
				}
				calls := make(chan p.TurnID, len(state.ActiveTurns))
				peer.stop = func(_ context.Context, q p.TurnStopParams) error { calls <- q.Turn; return nil }
				batch := press(m, 'c', true)().(tea.BatchMsg)
				results := make(chan tea.Msg, len(batch))
				for _, run := range batch {
					go func() { results <- run() }()
				}
				synctest.Wait()
				if len(calls) != 1 {
					t.Fatalf("sent %d stops; want only %s", len(calls), tc.want)
				}
				if got := <-calls; got != tc.want {
					t.Fatalf("stopped %s; want %s", got, tc.want)
				}
				state.Threads = nil
				m.Update(state)
				if _, cmd := m.Update(<-results); cmd != nil {
					t.Fatal("left on acknowledgment while the target was still running")
				}
				delete(state.ActiveTurns, tc.want)
				_, cmd := m.Update(state)
				requireQuit(t, cmd)
			})
		})
	}
}

func TestExitWait(t *testing.T) {
	for _, outcome := range []string{"ends first", "acks first", "failed stop", "missing end", "missing ack"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, peer, _, _ := gateFixture(t, "en")
				typeKeys(m, "draft")
				state := view.State{ActiveTurns: map[p.TurnID]p.Turn{
					"a": {ID: "a", Thread: "thread"}, "b": {ID: "b", Thread: "other"},
				}, Threads: map[p.ThreadID]p.Thread{
					"thread": {Workspace: "bookshop"}, "other": {Workspace: "bookshop"},
				}}
				m.Update(state)
				calls := make(chan stopCall, 2)
				peer.stop = func(ctx context.Context, q p.TurnStopParams) error {
					c := stopCall{ctx, q, make(chan error, 1)}
					calls <- c
					select {
					case err := <-c.ack:
						return err
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				press(m, 'c', true)
				batch := press(m, 'c', true)().(tea.BatchMsg)
				results := make(chan tea.Msg, len(batch))
				for _, run := range batch {
					go func() { results <- run() }()
				}
				first, second := <-calls, <-calls
				if first.ctx != second.ctx || first.query.Turn == second.query.Turn ||
					state.ActiveTurns[first.query.Turn].ID == "" || state.ActiveTurns[second.query.Turn].ID == "" ||
					first.query.RequestKey == "" || second.query.RequestKey == "" || first.query.RequestKey == second.query.RequestKey {
					t.Fatalf("wrong stop calls: %+v, %+v", first, second)
				}
				deadline, ok := first.ctx.Deadline()
				if !ok || time.Until(deadline) != 5*time.Second {
					t.Fatal("stops do not share the exit deadline")
				}
				reply := func() tea.Cmd {
					_, cmd := m.Update(<-results)
					return cmd
				}
				end := func(id p.TurnID) tea.Cmd {
					delete(state.ActiveTurns, id)
					_, cmd := m.Update(state)
					return cmd
				}
				noExit := func(cmd tea.Cmd) {
					t.Helper()
					if cmd != nil || m.exit.wait == nil {
						t.Fatal("left before both turns ended and acknowledged")
					}
				}
				first.ack <- nil
				noExit(reply())
				noExit(end(first.query.Turn))
				switch outcome {
				case "ends first":
					noExit(end(second.query.Turn))
					second.ack <- nil
					requireQuit(t, reply())
				case "acks first":
					second.ack <- nil
					noExit(reply())
					requireQuit(t, end(second.query.Turn))
				case "failed stop", "missing end", "missing ack":
					switch outcome {
					case "failed stop":
						second.ack <- errors.New("stop refused")
					case "missing end":
						second.ack <- nil
						noExit(reply())
					case "missing ack":
						noExit(end(second.query.Turn))
					}
					if cmd := reply(); cmd != nil || m.exit.wait != nil || m.exit.armed || !m.exit.failed ||
						!strings.Contains(m.View().Content, exitNotice(m)) {
						t.Fatal("failed or expired stop did not stay with a visible error")
					}
				}
				if m.input.text != "draft" {
					t.Fatal("exit changed the draft")
				}
			})
		})
	}
}
