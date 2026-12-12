package screen

import (
	"context"
	"crypto/rand"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/charmbracelet/x/ansi"
)

type exitExpired uint64

type exitState struct {
	generation exitExpired
	armed      bool
	failed     bool
	wait       *exitWait
	receipt    *p.FolderStopResult
}

type exitWait struct {
	ctx            context.Context
	cancel         context.CancelFunc
	incarnation    string
	targets        []p.TurnID
	unacknowledged int
	cleanup        tea.Cmd
	folder         chan *p.FolderStopResult
	peer           gatePeer
}

type exitFolderPeer interface {
	StopFolder(context.Context, p.FolderStopParams) (p.FolderStopResult, error)
}

type exitCleanupPeer interface {
	CleanupProcesses(context.Context, p.ProcessCleanupParams) (p.ProcessListResult, error)
}

type exitReply struct {
	wait *exitWait
	err  error
}

func exitWorkspace(m *Model) string {
	if m.options.Thread == "" {
		return m.options.Workspace
	}
	return m.state.Threads[m.options.Thread].Workspace
}

func exitTargets(m *Model) []p.TurnID {
	if w := m.exit.wait; w != nil {
		return w.targets
	}
	current, folder := m.options.Thread, exitWorkspace(m)
	var targets []p.TurnID
	for id, turn := range m.state.ActiveTurns {
		thread := m.state.TurnThreads[id]
		if thread == "" {
			thread = turn.Thread
		}
		if thread != "" && (thread == current || folder != "" && m.state.Threads[thread].Workspace == folder) {
			targets = append(targets, id)
		}
	}
	return targets
}

func interrupt(m *Model) tea.Cmd {
	x := &m.exit
	if x.wait != nil {
		return nil
	}
	x.failed = false
	if !x.armed {
		x.armed = true
		x.generation++
		id := x.generation
		return tea.Tick(3*time.Second, func(time.Time) tea.Msg { return id })
	}
	x.armed = false
	turns, peer := exitTargets(m), m.gates.peer
	folder := exitWorkspace(m)
	if folder == "" {
		folder = m.options.Workspace
	}
	cleaner, ok := peer.(exitCleanupPeer)
	cleanup := ok && filepath.IsAbs(folder)
	stopper, supported := peer.(exitFolderPeer)
	stopFolder := supported && filepath.IsAbs(folder)
	if len(turns) == 0 && !cleanup && !stopFolder {
		return tea.Quit
	}
	if peer == nil {
		x.failed = true
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	w := &exitWait{ctx: ctx, cancel: cancel, incarnation: m.state.Incarnation, targets: turns, peer: peer}
	x.wait = w
	if cleanup {
		q := p.ProcessCleanupParams{Workspace: folder, RequestKey: rand.Text()}
		w.cleanup = func() tea.Msg {
			_, err := cleaner.CleanupProcesses(ctx, q)
			return exitReply{w, err}
		}
	}
	deadline := func() tea.Msg {
		<-ctx.Done()
		return exitReply{w, ctx.Err()}
	}
	if stopFolder {
		results := make(chan *p.FolderStopResult, 1)
		w.folder, w.unacknowledged = results, 1
		return tea.Batch(deadline, func() tea.Msg {
			r, err := stopper.StopFolder(ctx, p.FolderStopParams{Workspace: folder, RequestKey: rand.Text()})
			results <- &r
			return exitReply{w, err}
		})
	}
	return tea.Batch(append(exitByTurns(m, w), deadline)...)
}

func exitByTurns(m *Model, w *exitWait) []tea.Cmd {
	w.unacknowledged = len(w.targets)
	var calls []tea.Cmd
	for _, id := range w.targets {
		calls = append(calls, func() tea.Msg {
			return exitReply{w, requestStop(w.ctx, w.peer, id)}
		})
	}
	if len(w.targets) == 0 {
		calls = append(calls, finishExit(m))
	}
	return calls
}

func finishExit(m *Model) tea.Cmd {
	observeStop(m)
	w := m.exit.wait
	if w == nil {
		return nil
	}
	if w.ctx.Err() != nil || w.incarnation != m.state.Incarnation {
		endExit(m, true)
	} else if w.unacknowledged == 0 {
		if w.folder != nil {
			m.exit.receipt = <-w.folder
			w.folder = nil
			m.help, m.detail, m.list = false, nil, nil
			closeViews(m)
			m.accounts.phase, m.historyBlocked = noSignIn, false
			m.frame.Full = false
			endExit(m, false)
			return tea.Quit
		}
		for _, id := range exitTargets(m) {
			if _, running := m.state.ActiveTurns[id]; running {
				return nil
			}
		}
		if cleanup := w.cleanup; cleanup != nil {
			w.cleanup = nil
			w.unacknowledged++
			return cleanup
		}
		endExit(m, false)
		return tea.Quit
	}
	return nil
}

func endExit(m *Model, failed bool) {
	m.exit.wait.cancel()
	m.exit.wait, m.exit.failed = nil, failed
}

func exitNotice(m *Model) string {
	f := m.frame
	mark, text := f.Theme.Info, f.Theme.Dim
	var prefix, label string
	switch {
	case m.exit.receipt != nil:
		r := m.exit.receipt
		prefix, label = "· ", f.Copy.Exit.Receipt(r.StoppedCount, r.PausedCount, r.FinishedCount)
	case m.action == detached:
		prefix, label = "· ", f.Copy.Exit.Detached
	case m.exit.failed:
		prefix, label = "· ", f.Copy.StopFailed
	case !m.exit.armed:
		return ""
	case len(exitTargets(m)) == 0 && !mightStopFolder(m):
		prefix, label = "· ", f.Copy.Leave
	default:
		mark, text = f.Theme.Warn, f.Theme.Ink
		prefix, label = "! ", f.Copy.StopAndLeave
	}
	return ansi.Truncate("  "+mark.Render(prefix)+text.Render(label), f.Width, "…")
}

func mightStopFolder(m *Model) bool {
	_, ok := m.gates.peer.(exitFolderPeer)
	folder := exitWorkspace(m)
	if folder == "" {
		folder = m.options.Workspace
	}
	return ok && filepath.IsAbs(folder)
}

func withExitNotice(m *Model, bottom []string) []string {
	if row := exitNotice(m); row != "" {
		return append([]string{row}, bottom...)
	}
	return bottom
}
