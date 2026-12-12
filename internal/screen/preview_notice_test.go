package screen

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestPreviewRefusalShowsServerDetail(t *testing.T) {
	m := New(Options{}, nil)
	id := p.ItemID("test:1")
	m.state.Items = map[p.ItemID]p.Item{id: {ID: id}}
	const path = "/fixture/entry.html"
	m.Update(conversationReply{preview: id, err: &p.Error{Data: &p.ErrorData{Kind: p.ErrRefused, Message: path}}})
	if m.notice != path || m.request != nil {
		t.Fatal(m.notice, m.request)
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	long := strings.Repeat("/folder", 24) + path
	m.Update(conversationReply{preview: id, err: &p.Error{Data: &p.ErrorData{Kind: p.ErrRefused, Message: long}}})
	if m.detail == nil || m.detail.previewFailure != long || !strings.Contains(strings.Join(m.detail.rows, ""), "entry.html") {
		t.Fatal(m.detail)
	}
}
