package screen

import (
	"context"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

type fitFakeEngine struct {
	hello   p.InitializeResult
	calls   chan p.ProcessFitParams
	release chan struct{}
}

func (f *fitFakeEngine) Initialized() p.InitializeResult { return f.hello }

func (f *fitFakeEngine) FitProcesses(ctx context.Context, q p.ProcessFitParams) error {
	f.calls <- q
	select {
	case <-f.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func fitScreen(t *testing.T) (*Model, *fitFakeEngine) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	engine := &fitFakeEngine{hello: p.InitializeResult{Incarnation: "boot"},
		calls: make(chan p.ProcessFitParams, 1), release: make(chan struct{})}
	m := New(Options{Thread: "conversation", DraftDir: t.TempDir()}, nil)
	slot[fitState](m).peer = engine
	return m, engine
}

func fitRound(t *testing.T, m *Model, engine *fitFakeEngine, cmd tea.Cmd) p.ProcessFitParams {
	t.Helper()
	if cmd == nil {
		t.Fatal("no process/fit was sent")
	}
	replies := make(chan tea.Msg, 1)
	go func() { replies <- cmd() }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var sent p.ProcessFitParams
	select {
	case sent = <-engine.calls:
	case <-ctx.Done():
		t.Fatal("process/fit did not reach the engine")
	}
	engine.release <- struct{}{}
	select {
	case reply := <-replies:
		if handled, next := fitMessage(m, reply); !handled || next != nil {
			t.Fatalf("reply handled %t, sent again %t", handled, next != nil)
		}
	case <-ctx.Done():
		t.Fatal("process/fit did not finish")
	}
	return sent
}

func TestFitSendsTheOutputRoomOneRequestAtATime(t *testing.T) {
	m, engine := fitScreen(t)
	if fitSend(m) != nil {
		t.Fatal("sent a size before the window had one")
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	s := slot[fitState](m)
	if want := (p.ProcessFitParams{Thread: "conversation", Cols: 94, Rows: 40}); !s.pending || s.sent != want {
		t.Fatalf("a resize did not send the detail width: pending %t sent %+v", s.pending, s.sent)
	}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 300})
	if s.sent.Cols != 94 {
		t.Fatalf("a drag sent while a request was in flight: %+v", s.sent)
	}
	handled, latest := fitMessage(m, fitReply{})
	if !handled {
		t.Fatal("the reply was not handled")
	}
	if got := fitRound(t, m, engine, latest); got != (p.ProcessFitParams{Thread: "conversation", Cols: 86, Rows: 200}) {
		t.Fatalf("the drag's last size: %+v", got)
	}
	if fitSend(m) != nil {
		t.Fatal("an unchanged size was sent again")
	}
	engine.hello.Incarnation = "restarted"
	if got := fitRound(t, m, engine, fitSend(m)); got.Cols != 86 || got.Rows != 200 {
		t.Fatalf("a restarted engine did not hear the size again: %+v", got)
	}
}
