package screen

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/view"
)

type turnPeer interface {
	Initialized() p.InitializeResult
	UploadBlobChunk(context.Context, p.BlobUploadParams) (p.BlobUploadResult, error)
	StartTurn(context.Context, p.TurnStartParams) (p.TurnResult, error)
	SteerTurn(context.Context, p.TurnSteerParams) error
}

func uploadAvailable(c turnPeer) bool { return c != nil }

type attachment struct {
	key  string
	data []byte
	ref  p.BlobRef

	picturePathType string
}

func (a attachment) upload(ctx context.Context, c turnPeer, thread p.ThreadID) (p.BlobRef, error) {
	if a.ref != "" {
		return a.ref, nil
	}
	return conn.UploadImage(ctx, c, a.key, thread, cmp.Or(a.picturePathType, "image/png"), a.data)
}

type submitResult struct {
	upload      bool
	err         error
	start       *p.TurnStartParams
	result      p.TurnResult
	incarnation string
	notice      string

	steered bool
}

func (m *Model) submit(text string) tea.Cmd {
	thread, peer := m.options.Thread, m.peer
	if m.offline() || m.blockedKey != "" && m.blockedKey == m.submitKey {
		return nil
	}
	if m.reading || (strings.TrimSpace(text) == "" && len(m.images) == 0) {
		return nil
	}
	if cmd, asked := skillsAskSubmit(m, text); asked {
		return cmd
	}
	if peer == nil || thread == "" {
		m.notice = m.words("Not connected to a conversation yet.", "아직 대화에 연결되지 않았어요.")
		return nil
	}
	turn := m.activeTurn()
	if q := m.retryStart; q != nil && q.RequestKey == m.submitKey {
		if turn != nil || q.Thread != thread {
			return nil
		}
		m.sending = true
		m.waitingSince = new(m.now())
		m.notice = ""
		return startCommand(peer, *q, m.state.Incarnation)
	}
	if turn != nil && len(m.images) > 0 {
		m.notice = m.words("Send the image when this work finishes.", "작업이 끝나면 이미지를 보낼 수 있어요.")
		return nil
	}
	held := picturesLocalHold(m, text)
	if held != "" && strings.TrimSpace(text) == "" {
		m.notice = held
		return nil
	}
	if slices.ContainsFunc(m.images, func(a attachment) bool { return a.ref == "" }) && !uploadAvailable(peer) {
		m.notice = m.words("Can't send images on this connection.", "이 연결에서는 이미지를 보낼 수 없어요.")
		return nil
	}
	if m.submitKey == "" {
		m.submitKey = rand.Text()
	}
	key, images, incarnation := m.submitKey, slices.Clone(m.images), m.state.Incarnation
	source := p.InputPasted
	if text != "" && text == m.input.text && m.input.typed {
		source = p.InputTyped
	}
	m.sending = true
	var options *p.TurnOptions
	var startNotice string
	var only func(context.Context, *p.TurnOptions) (*p.TurnOptions, string)
	if turn == nil {
		m.waitingSince = new(m.now())
		options, startNotice, text = toolLimitOptions(m, text)
		startNotice = toolLimitJoin(startNotice, held)
		only = skillsOnlyFor(m, text)
		m.notice = startNotice
	} else {
		m.notice = m.words("Sending…", "보내는 중…")
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if turn != nil {
			return submitResult{steered: true, err: peer.SteerTurn(ctx, p.TurnSteerParams{RequestKey: key, Turn: turn.ID, Text: text, InputSource: source})}
		}
		request := p.TurnStartParams{RequestKey: key, Thread: thread, Text: text, InputSource: source, Options: options}
		notice := startNotice
		if only != nil {
			var said string
			request.Options, said = only(ctx, request.Options)
			notice = toolLimitJoin(notice, said)
		}
		for _, a := range images {
			ref, err := a.upload(ctx, peer, thread)
			if err != nil {
				return submitResult{upload: true, err: err}
			}
			request.Attachments = append(request.Attachments, ref)
		}
		sent := sendStart(ctx, peer, request, incarnation)
		sent.notice = notice
		return sent
	}
}

func startCommand(peer turnPeer, q p.TurnStartParams, incarnation string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		return sendStart(ctx, peer, q, incarnation)
	}
}

func sendStart(ctx context.Context, peer turnPeer, q p.TurnStartParams, incarnation string) submitResult {
	r, err := peer.StartTurn(ctx, q)
	return submitResult{err: err, start: &q, result: r, incarnation: incarnation}
}

func (m *Model) finishSubmit(r submitResult) {
	m.sending = false
	if r.err != nil {
		m.waitingSince = nil
		var fault *p.Error
		if q := r.start; q != nil {
			m.retryStart = nil
			if !errors.As(r.err, &fault) {
				m.blockedKey = q.RequestKey
			}
			if errors.As(r.err, &fault) && fault.Code == p.CodeInternal && q.RequestKey != "" && r.incarnation == m.state.Incarnation && !m.offline() && m.activeTurn() == nil {
				m.blockedKey, m.retryStart = "", q
				m.notice = m.words("Couldn't start your request. Press Enter to try again.", "요청을 시작하지 못했어요. Enter로 다시 시도해 주세요.")
				return
			}
		}
		if errors.As(r.err, &fault) && fault.Data != nil && steerLine(m, fault.Data.Delivery) != "" {
			m.notice = steerLine(m, fault.Data.Delivery)
		} else if r.upload {
			m.notice = m.words("Couldn't upload the image. Your request wasn't sent.", "이미지를 올리지 못해 요청을 보내지 않았어요.")
		} else if errors.As(r.err, &fault) && fault.Data != nil && fault.Data.Kind == p.ErrSignedOut {
			m.notice = m.words("Connect an account first: type /login.", "먼저 계정을 연결해 주세요. /login 을 입력하면 돼요.")
		} else if errors.As(r.err, &fault) && fault.Data != nil && fault.Data.Kind == p.ErrRefused {
			m.notice = m.words("This conversation can't continue here. Type /new to start a new one.", "이 대화는 여기서 이어 갈 수 없어요. /new 를 입력해 새 대화를 시작해 주세요.")
		} else if errors.As(r.err, &fault) && fault.Data != nil && fault.Data.Message != "" {
			m.notice = gateText(fault.Data.Message)
		} else if fault != nil {
			m.notice = requestFailed(m)
		} else {
			m.notice = m.words("Delivery is unconfirmed. Check what changed before sending new directions.", "전달됐는지 알 수 없어요. 새 지시를 보내기 전에 바뀐 내용을 확인해 주세요.")
		}
		return
	}
	m.input, m.images = editor{}, nil
	m.changed()
	m.notice = r.notice
	if r.steered {
		m.notice = steerLine(m, p.SteerDelivered)
	}
}

func picturesLocalOn(m *Model) bool {
	if on := m.state.PicturesLocal; on != nil {
		return *on
	}
	return m.peer != nil && m.peer.Initialized().PicturesLocal
}

func picturesLocalSeed(m *Model, s *view.State) {
	if m.peer != nil {
		s.PicturesLocal = new(m.peer.Initialized().PicturesLocal)
	}
}

func picturesLocalPaste(m *Model, text string) {
	if text != "" {
		m.insert(text)
	}
	m.notice = m.frame.Copy.Pictures.PasteWithheld
}

func picturesLocalPath(m *Model, paste string) tea.Cmd {
	m.insert(paste)
	m.notice = m.frame.Copy.Pictures.DropAsText
	return nil
}

func picturesLocalHold(m *Model, text string) string {
	if len(m.images) == 0 || !picturesLocalOn(m) {
		return ""
	}
	m.images = nil
	if strings.TrimSpace(text) == "" {
		return m.frame.Copy.Pictures.NothingSent
	}
	return m.frame.Copy.Pictures.SentTextOnly
}

func steerLine(m *Model, d p.SteerDelivery) string {
	switch d {
	case p.SteerDelivered:
		return m.words("Biv has it and will read it at the next step.", "Biv가 받았어요. 다음 단계에서 읽어요.")
	case p.SteerNotTaken:
		return m.words("The work already ended. Your message is still in the box.", "작업이 이미 끝나서 받지 않았어요. 입력창에 그대로 있어요.")
	case p.SteerNotNow:
		return m.words("Biv can't take a message right now. It's still in the box.", "지금은 메시지를 받을 수 없어요. 입력창에 그대로 있어요.")
	}
	return ""
}
