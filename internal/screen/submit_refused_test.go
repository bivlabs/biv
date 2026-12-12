package screen

import (
	"errors"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestSubmitAttendanceRefusal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	for lang, want := range map[string]string{
		"en": "This conversation can't continue here. Type /new to start a new one.",
		"ko": "이 대화는 여기서 이어 갈 수 없어요. /new 를 입력해 새 대화를 시작해 주세요.",
	} {
		var m Model
		m.options.Language = lang
		m.input = editor{text: "my request", typed: true}
		m.finishSubmit(submitResult{start: &p.TurnStartParams{}, err: &p.Error{Code: p.CodeBiv, Data: &p.ErrorData{
			Kind: p.ErrRefused, Message: "unattended starts are not available on this connection",
		}}})
		if m.notice != want || m.input.text != "my request" || !m.input.typed {
			t.Errorf("%s notice=%q input=%q typed=%t", lang, m.notice, m.input.text, m.input.typed)
		}
	}
}

func TestRefusedSendIsNotCalledUnconfirmed(t *testing.T) {
	start := &p.TurnStartParams{RequestKey: "key", Thread: "thread", Text: "print it"}

	refused := New(Options{}, nil)
	refused.finishSubmit(submitResult{start: start, err: &p.Error{Code: p.CodeBiv, Message: "fixture"}})
	if refused.notice != requestFailed(refused) || refused.blockedKey != "" {
		t.Fatalf("refused: notice %q, blocked key %q", refused.notice, refused.blockedKey)
	}

	lost := New(Options{}, nil)
	lost.finishSubmit(submitResult{start: start, err: errors.New("no reply")})
	if lost.notice == "" || lost.notice == requestFailed(lost) || lost.blockedKey != start.RequestKey {
		t.Fatalf("lost: notice %q, blocked key %q", lost.notice, lost.blockedKey)
	}

	steer := New(Options{}, nil)
	steer.finishSubmit(submitResult{err: &p.Error{Code: p.CodeBiv, Message: "fixture"}})
	if steer.notice != requestFailed(steer) {
		t.Fatalf("refused steer: notice %q", steer.notice)
	}
}
