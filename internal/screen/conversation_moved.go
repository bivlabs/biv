package screen

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

type movedPeer interface {
	ThreadMovedAvailable() bool
	MovedThreads(context.Context, p.ThreadMovedParams) (p.ThreadMovedResult, error)
}

type movedState struct {
	asked   bool
	threads []p.Thread
	err     error
	fresh   bool
}

type movedReply struct {
	folder string
	result p.ThreadMovedResult
	err    error
}

func init() {
	register(feature{name: "moved", rank: 31, synced: movedAsk, message: movedMessage})
}

func movedAsk(m *Model) tea.Cmd {
	s := slot[movedState](m)
	peer, ok := m.threads.(movedPeer)
	if s.asked || !ok || !peer.ThreadMovedAvailable() {
		return nil
	}
	s.asked = true
	folder := m.folder
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		result, err := peer.MovedThreads(ctx, p.ThreadMovedParams{Workspace: folder})
		return movedReply{folder, result, err}
	}
}

func movedMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	r, ok := msg.(movedReply)
	if !ok {
		return false, nil
	}
	if s := slot[movedState](m); r.folder == m.folder {
		s.threads, s.err = r.result.Threads, r.err
	}
	return true, nil
}

func movedStart(m *Model, rows []p.Thread) {
	slot[movedState](m).fresh = !slices.ContainsFunc(rows, func(t p.Thread) bool { return t.Turns > 0 })
}

func movedNoteRows(m *Model, width int) []string {
	s := slot[movedState](m)
	if !s.fresh || len(s.threads) == 0 || len(m.history.Turns) != 0 {
		return nil
	}
	var note parts.MovedFolderState
	for _, t := range s.threads {
		if len(note.Conversations) < 3 {
			note.Conversations = append(note.Conversations, parts.MovedConversation{Title: t.Title, OldFolder: t.Workspace})
		} else {
			note.More++
		}
	}
	f := m.frame
	f.Width = width
	rows := parts.MovedFolderNote(f, note)
	for i, row := range rows {
		rows[i] = strings.TrimPrefix(row, "  ")
	}
	return rows
}

func movedNoteClear(m *Model) {
	slot[movedState](m).fresh = false
}

func movedRowLine(m *Model, t p.Thread) string {
	if movedAction(m, t) != "continue" {
		return ""
	}
	return parts.MovedFolderRowLine(m.frame, t.Workspace)
}

func movedAction(m *Model, t p.Thread) string {
	for _, moved := range slot[movedState](m).threads {
		if moved.ID == t.ID && t.Workspace != m.folder {
			return "continue"
		}
	}
	return "open"
}

func movedRead(ctx context.Context, peer conversationPeer, action string, thread p.ThreadID, folder string) (p.ThreadReadResult, error) {
	if action != "continue" {
		return readConversation(ctx, peer, thread)
	}
	last, err := peer.ReadThread(ctx, p.ThreadReadParams{Thread: thread, Limit: 1})
	if err != nil {
		return p.ThreadReadResult{}, err
	}
	if last.Thread.ID != thread || len(last.Turns) == 0 {
		return p.ThreadReadResult{}, errPage
	}
	fork, err := peer.ForkThread(ctx, p.ThreadForkParams{RequestKey: rand.Text(), Thread: thread, AfterTurn: last.Turns[0].ID, Workspace: folder})
	if err != nil {
		return p.ThreadReadResult{}, err
	}
	return readConversation(ctx, peer, fork.Thread.ID)
}
