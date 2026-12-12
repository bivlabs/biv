package screen

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

func Open(ctx context.Context, opts Options) (*Model, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	m := New(opts, nil)
	if err := selectConversation(ctx, m); err != nil {
		return nil, err
	}
	return m, nil
}

func selectConversation(ctx context.Context, m *Model) error {
	opts, peer := m.options, m.threads
	id := opts.Thread
	if id == "" {
		rows, err := listWorkspace(ctx, peer, opts.Workspace)
		if err != nil {
			return err
		}
		list := &conversationList{}
		list.populate(rows)
		movedStart(m, rows)
		if opts.Resume {
			m.list = list
			return nil
		}
		if len(list.threads) > 0 {
			id = list.threads[0].ID
		}
	}
	var h p.ThreadReadResult
	if id != "" {
		var err error
		h, err = readConversation(ctx, peer, id)
		if err != nil {
			return err
		}
	} else {
		res, err := peer.StartThread(ctx, p.ThreadStartParams{RequestKey: rand.Text(), Workspace: opts.Workspace})
		if err != nil {
			return err
		}
		h.Thread = res.Thread
	}
	if h.Thread.ID == "" || h.Thread.Workspace != opts.Workspace {
		return errors.New("conversation does not belong to this workspace")
	}
	attachHistory(m, h)
	if id != "" {
		reminderNoteSet(m, reminderNoteRead(ctx, peer, opts.DraftDir, id))
	}
	if opts.Thread == "" {
		lastTimeSet(m, h)
	}
	return nil
}

func Run(ctx context.Context, opts Options, in io.Reader, out io.Writer) error {
	m, err := Open(ctx, opts)
	if err != nil {
		return err
	}
	_, err = tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out)).Run()
	memoryLearnQuit(m)
	leaveQuit(m)
	return err
}
