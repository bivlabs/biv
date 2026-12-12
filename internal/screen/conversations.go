package screen

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
)

type conversationPeer interface {
	ListThreads(context.Context, p.ThreadListParams) (p.ThreadListResult, error)
	ReadThread(context.Context, p.ThreadReadParams) (p.ThreadReadResult, error)
	StartThread(context.Context, p.ThreadStartParams) (p.ThreadResult, error)
	ForkThread(context.Context, p.ThreadForkParams) (p.ThreadResult, error)
	ExportThread(context.Context, p.ThreadExportParams) (p.ThreadExportResult, error)
	ReadBlob(context.Context, p.BlobRef, io.Writer) error
}

type conversations struct {
	threads        conversationPeer
	list           *conversationList
	request        *conversationRequest
	startKey       string
	folder         string
	live           view.State
	history        p.ThreadReadResult
	away           []string
	lastSeen       *seenItem
	historyBlocked bool
}

type conversationRequest struct {
	action string
	cancel context.CancelFunc
}

type conversationReply struct {
	owner   *conversationRequest
	preview p.ItemID
	rows    []p.Thread
	history p.ThreadReadResult
	note    reminderNoteReply
	file    string
	masked  *p.ExportMasked
	err     error
}

func historyReason(m *Model) string {
	switch {
	case m.frame.Size == parts.Tiny:
		return m.words("Enlarge the window to open history.", "창을 키우면 대화 목록을 열 수 있어요.")
	case m.help || m.detail != nil || m.accountModal() || openView(m) != nil:
		return m.words("Return to the conversation to open history.", "대화로 돌아가면 목록을 열 수 있어요.")
	case m.list != nil:
		return ""
	case m.offline() || m.threads == nil:
		return m.words("History needs a connection to Biv.", "Biv와 연결되면 대화 목록을 열 수 있어요.")
	case m.gates.front() != nil:
		return m.words("History is unavailable while this card is open.", "카드가 열려 있어 대화 목록을 열 수 없어요.")
	case m.request != nil || m.reading || m.sending || len(m.gates.settling) != 0:
		return m.words("Please wait for the current request before opening history.", "요청이 끝나면 대화 목록을 열 수 있어요.")
	case len(m.images) != 0:
		return m.words("Send or remove the attachment before opening history.", "첨부 파일을 보내거나 지우면 대화 목록을 열 수 있어요.")
	}
	return ""
}

func conversationKey(m *Model, k tea.KeyPressMsg) (bool, tea.Cmd) {
	key := k.String()
	l := m.list
	if key == "esc" {
		conversationSearchStop(l)
		if m.options.Resume && m.options.Thread == "" {
			cancelConversation(m)
			return true, tea.Quit
		}
		cancelConversation(m)
		m.list = nil
		return true, m.commitFinished()
	}
	switch key {
	case "ctrl+n":
		if !k.IsRepeat && (m.request == nil || m.request.action == "/resume") {
			cancelConversation(m)
			return true, conversationCall(m, "/new", "")
		}
	case "up":
		l.selected = max(0, l.selected-1)
	case "down":
		l.selected = max(0, min(len(l.matches())-1, l.selected+1))
	case "enter":
		rows := l.matches()
		if !k.IsRepeat && m.request == nil && l.selected < len(rows) {
			return true, conversationCall(m, movedAction(m, rows[l.selected]), rows[l.selected].ID)
		}
	case "/":
		if l.filter.text != "" {
			l.typeText("/")
		}
	default:
		if l.filter.edit(key) {
			l.selected = 0
		} else if k.Text != "" {
			l.typeText(k.Text)
		}
	}
	return true, conversationSearchAsk(m)
}

func openConversation(m *Model, action string) tea.Cmd {
	if m.threads == nil || m.request != nil || m.reading || m.sending || len(m.images) != 0 || len(m.gates.settling) > 0 {
		return nil
	}
	if action == "/resume" && m.options.Thread == "" && m.input.text != "" {
		m.notice = m.words("Start a conversation with Ctrl+N to keep this draft first.", "입력한 글을 보관하려면 먼저 Ctrl+N으로 새 대화를 시작해 주세요.")
		return nil
	}
	if g := m.gates.front(); g != nil {
		if g.sending {
			return nil
		}
		g.armed, g.shown = false, false
	}
	if action != "/export" {
		m.list = &conversationList{}
	}
	return conversationCall(m, action, m.options.Thread)
}

func cancelConversation(m *Model) {
	if m.request != nil {
		m.request.cancel()
		m.request = nil
	}
}

func conversationStatus(m *Model, text string) {
	if m.list != nil {
		m.list.status = text
	} else {
		m.notice = text
	}
}

func conversationCall(m *Model, action string, thread p.ThreadID) tea.Cmd {
	peer := m.threads
	if peer == nil || action == "/export" && thread == "" {
		conversationStatus(m, m.words("Not connected to a conversation yet.", "아직 대화에 연결되지 않았어요."))
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	req := &conversationRequest{action, cancel}
	m.request = req
	if action == "/new" && m.startKey == "" {
		m.startKey = rand.Text()
	}
	folder, key, drafts := m.folder, m.startKey, m.options.DraftDir
	if action != "refresh" {
		conversationStatus(m, m.words("Please wait…", "잠시 기다려 주세요…"))
	}
	return func() tea.Msg {
		defer cancel()
		r := conversationReply{owner: req}
		switch action {
		case "/resume":
			r.rows, r.err = listConversations(ctx, peer)
		case "open", "refresh", "continue":
			r.history, r.err = movedRead(ctx, peer, action, thread, folder)
			if action == "open" && r.err == nil {
				r.note = reminderNoteRead(ctx, peer, drafts, thread)
			}
		case "/new":
			var res p.ThreadResult
			res, r.err = peer.StartThread(ctx, p.ThreadStartParams{RequestKey: key, Workspace: folder})
			r.history.Thread = res.Thread
		case "/export":
			r.file, r.masked, r.err = exportConversation(ctx, peer, thread, folder)
		}
		return r
	}
}

func requestFailed(m *Model) string {
	return m.words("Couldn't finish that request. Please try again.", "요청을 마치지 못했어요. 다시 시도해 주세요.")
}

func acceptConversation(m *Model, r conversationReply) {
	if r.preview != "" {
		if _, ok := m.state.Items[r.preview]; ok && m.request == nil {
			previewReply(m, r.preview, r.err)
		}
		return
	}
	if r.owner != m.request {
		return
	}
	cancelConversation(m)
	if r.err != nil {
		conversationStatus(m, requestFailed(m))
		return
	}
	switch r.owner.action {
	case "/resume":
		m.list.populate(r.rows)
	case "/export":
		m.notice = exportNotice(m, r.file, r.masked)
	case "refresh":
		if r.history.Thread.ID == m.options.Thread {
			m.history = r.history
			m.state = project(m, m.live)
		}
	default:
		if r.history.Thread.ID == "" {
			conversationStatus(m, m.words("Couldn't open the conversation.", "대화를 열지 못했어요."))
			return
		}
		m.startKey = ""
		firstDraft := m.input
		carry := r.owner.action == "/new" && m.options.Thread == "" && firstDraft.text != ""
		attachHistory(m, r.history)
		reminderNoteSet(m, r.note)
		if carry {
			m.input = firstDraft
			m.changed()
		}
	}
}

func exportNotice(m *Model, file string, masked *p.ExportMasked) string {
	notice := m.words("Saved to ", "저장한 파일: ") + file
	if masked == nil {
		return notice
	}
	secrets := masked.Secrets
	plural := "s"
	if secrets == 1 {
		plural = ""
	}
	switch {
	case secrets > 0 && masked.HomePaths > 0:
		return notice + m.words(fmt.Sprintf(" · hid %d secret%s and shortened your home folder path", secrets, plural),
			fmt.Sprintf(" · 비밀값 %d개를 가리고 집 폴더 경로를 줄였어요", secrets))
	case secrets > 0:
		return notice + m.words(fmt.Sprintf(" · hid %d secret%s", secrets, plural), fmt.Sprintf(" · 비밀값 %d개를 가렸어요", secrets))
	case masked.HomePaths > 0:
		return notice + m.words(" · shortened your home folder path", " · 집 폴더 경로를 줄였어요")
	}
	return notice
}

var errPage = errors.New("inconsistent conversation page")

func listConversations(ctx context.Context, peer conversationPeer) ([]p.Thread, error) {
	return listWorkspace(ctx, peer, "")
}

func listWorkspace(ctx context.Context, peer conversationPeer, workspace string) ([]p.Thread, error) {
	var rows []p.Thread
	visited := map[string]bool{}
	for cursor := ""; !visited[cursor]; {
		visited[cursor] = true
		page, err := peer.ListThreads(ctx, p.ThreadListParams{Workspace: workspace, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, thread := range page.Threads {
			if thread.LastState == "" && thread.Turns > 0 {
				last, err := peer.ReadThread(ctx, p.ThreadReadParams{Thread: thread.ID, Limit: 1})
				if err == nil && last.Thread.ID == thread.ID && len(last.Turns) > 0 {
					thread.LastState = last.Turns[0].State
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			rows = append(rows, thread)
		}
		cursor = page.Next
		if cursor == "" {
			return rows, nil
		}
	}
	return nil, errPage
}

func readConversation(ctx context.Context, peer conversationPeer, id p.ThreadID) (p.ThreadReadResult, error) {
	var result p.ThreadReadResult
	visited := map[string]bool{}
	for cursor := ""; !visited[cursor]; {
		visited[cursor] = true
		page, err := peer.ReadThread(ctx, p.ThreadReadParams{Thread: id, Cursor: cursor})
		if err != nil {
			return result, err
		}
		if page.Thread.ID != id {
			return result, errPage
		}
		if cursor == "" {
			result.Thread = page.Thread
		}
		result.Turns = append(result.Turns, page.Turns...)
		cursor = page.Next
		if cursor == "" {
			slices.Reverse(result.Turns)
			return result, nil
		}
	}
	return result, errPage
}
