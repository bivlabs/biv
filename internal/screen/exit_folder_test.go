package screen

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
)

type folderExitPeer struct {
	*gateRecorder
	stopFolder func(p.FolderStopParams) (p.FolderStopResult, error)
}

func (r folderExitPeer) StopFolder(_ context.Context, q p.FolderStopParams) (p.FolderStopResult, error) {
	return r.stopFolder(q)
}

func TestFolderExitConfirmation(t *testing.T) {
	for _, tc := range []string{"receipt", "idle-receipt", "forbidden"} {
		t.Run(tc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, gates, _, _ := gateFixture(t, "ko")
				m.options.Thread, m.options.Workspace = "", "/fixture"
				state := view.State{Threads: map[p.ThreadID]p.Thread{"mine": {Workspace: "/fixture"}},
					ActiveTurns: map[p.TurnID]p.Turn{"visible": {Thread: "mine"}}}
				if tc == "idle-receipt" {
					state.ActiveTurns = nil
				}
				m.Update(state)
				attempts, visible := 0, 0
				m.gates.peer = folderExitPeer{gates, func(q p.FolderStopParams) (p.FolderStopResult, error) {
					attempts++
					if q.Workspace != "/fixture" || q.RequestKey == "" {
						t.Error(q)
					}
					switch tc {
					case "forbidden":
						return p.FolderStopResult{}, &p.Error{Code: p.CodeBiv}
					}
					return p.FolderStopResult{Cancelled: []p.TurnID{"visible", "hidden"}, StoppedCount: 2}, nil
				}}
				gates.stop = func(_ context.Context, q p.TurnStopParams) error {
					visible++
					if q.Turn != "visible" {
						t.Error(q)
					}
					return nil
				}
				press(m, 'c', true)
				if _, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl, IsRepeat: true}); cmd != nil || !m.exit.armed {
					t.Fatal("key repeat submitted a stop")
				}
				batch, ok := press(m, 'c', true)().(tea.BatchMsg)
				if !ok || m.exit.wait == nil {
					t.Fatal("left without asking the server")
				}
				defer m.exit.wait.cancel()
				replies := make(chan tea.Msg, len(batch))
				for _, cmd := range batch {
					go func() { replies <- cmd() }()
				}
				_, cmd := m.Update(<-replies)
				if attempts != 1 || visible != 0 {
					t.Fatalf("folder calls %d, visible calls %d", attempts, visible)
				}
				switch tc {
				case "forbidden":
					if cmd != nil || !m.exit.failed {
						t.Fatal("refusal treated as success or fallback")
					}
				default:
					requireQuit(t, cmd)
					if m.exit.receipt == nil || m.exit.receipt.StoppedCount != 2 || m.frame.Full ||
						exitNotice(m) == "" || !strings.Contains(m.View().Content, exitNotice(m)) {
						t.Fatal("authoritative receipt not shown in the final frame")
					}
				}
			})
		})
	}
}
