package screen

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

const conversationSearchMin = 2

type conversationSearchPeer interface {
	ThreadSearchAvailable() bool
	SearchThreads(context.Context, p.ThreadSearchParams) (p.ThreadSearchResult, error)
}

type conversationSearchState struct {
	asked  string
	cancel context.CancelFunc
	query  string
	hits   map[p.ThreadID]p.ThreadMatch
}

type conversationSearchReply struct {
	list   *conversationList
	query  string
	result p.ThreadSearchResult
	err    error
}

func init() {
	register(feature{name: "conversation-search", rank: 30, message: conversationSearchMessage})
}

func conversationSearchOn(m *Model) bool {
	peer, ok := m.threads.(conversationSearchPeer)
	return ok && peer.ThreadSearchAvailable()
}

func conversationSearchAsk(m *Model) tea.Cmd {
	l := m.list
	if l == nil || l.filter.text == l.conversationSearch.asked {
		return nil
	}
	text := l.filter.text
	conversationSearchStop(l)
	l.conversationSearch.asked = text
	query := strings.TrimSpace(text)
	if !conversationSearchOn(m) || utf8.RuneCountInString(query) < conversationSearchMin || len(query) > 512 {
		return nil
	}
	peer := m.threads.(conversationSearchPeer)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	l.conversationSearch.cancel = cancel
	return func() tea.Msg {
		defer cancel()
		r, err := peer.SearchThreads(ctx, p.ThreadSearchParams{Query: query, Limit: p.ThreadSearchLimit})
		return conversationSearchReply{list: l, query: text, result: r, err: err}
	}
}

func conversationSearchStop(l *conversationList) {
	if l.conversationSearch.cancel != nil {
		l.conversationSearch.cancel()
		l.conversationSearch.cancel = nil
	}
}

func conversationSearchMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	r, ok := msg.(conversationSearchReply)
	if !ok {
		return false, nil
	}
	l := m.list
	if l == nil || l != r.list || r.query != l.filter.text || r.err != nil {
		return true, nil
	}
	hits := map[p.ThreadID]p.ThreadMatch{}
	for _, match := range r.result.Matches {
		if _, seen := hits[match.Thread]; !seen {
			hits[match.Thread] = match
		}
	}
	l.conversationSearch.query, l.conversationSearch.hits = r.query, hits
	return true, nil
}

func conversationSearchFound(l *conversationList, t p.Thread) (p.ThreadMatch, bool) {
	s := l.conversationSearch
	if s.query != l.filter.text || strings.Contains(strings.ToLower(t.Title), strings.ToLower(l.filter.text)) {
		return p.ThreadMatch{}, false
	}
	match, ok := s.hits[t.ID]
	return match, ok
}
