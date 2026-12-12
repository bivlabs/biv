package screen

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

const (
	mentionRows  = 6
	mentionLimit = mentionRows + 4
)

type mentionPeer interface {
	ThreadPaths(context.Context, p.ThreadPathsParams) (p.ThreadPathsResult, error)
}

type mentionWord struct {
	thread p.ThreadID
	at     int
	query  string
}

type mentionSlot struct {
	peer    mentionPeer
	missing bool
	word    mentionWord
	asked   bool
	failed  bool
	shut    mentionWord
	state   parts.MentionState
}

type mentionReply struct {
	word  mentionWord
	paths []p.ThreadPath
	err   error
}

func init() {
	register(feature{name: "mention", rank: 20, claim: mentionClaim, message: mentionMessage})
}

func mentionState(m *Model) *mentionSlot {
	s := slot[mentionSlot](m)
	if s.peer == nil && m.options.Connection != nil {
		s.peer = m.options.Connection
	}
	return s
}

func mentionCurrent(m *Model) (mentionWord, bool) {
	text, pos := m.input.text, m.input.pos
	at := strings.LastIndexFunc(text[:pos], unicode.IsSpace) + 1
	if at == pos || text[at] != '@' {
		return mentionWord{}, false
	}
	end := len(text)
	if i := strings.IndexFunc(text[pos:], unicode.IsSpace); i >= 0 {
		end = pos + i
	}
	return mentionWord{thread: m.options.Thread, at: at, query: text[at+1 : end]}, true
}

func mentionReady(m *Model) bool {
	s := mentionState(m)
	return s.peer != nil && !s.missing && m.options.Thread != "" && !m.options.RedirectedFromHome && !m.offline() &&
		m.composerFocused() && openView(m) == nil && m.list == nil && !m.accountModal() &&
		m.gates.front() == nil && m.gates.stop == "" && !m.sending && !m.reading
}

func mentionShown(m *Model) (*mentionSlot, bool) {
	s := mentionState(m)
	w, ok := mentionCurrent(m)
	return s, ok && mentionReady(m) && s.asked && !s.failed && w == s.word && w != s.shut
}

func mentionAsk(m *Model) tea.Cmd {
	s := mentionState(m)
	w, ok := mentionCurrent(m)
	if w != s.shut {
		s.shut = mentionWord{}
	}
	if !ok || !mentionReady(m) || s.asked && w == s.word {
		return nil
	}
	if w.thread != s.word.thread || w.at != s.word.at || s.failed {
		s.state.Items = nil
	}
	s.word, s.asked, s.failed = w, true, false
	s.state.Selected, s.state.Top = 0, 0
	if len(s.state.Items) == 0 {
		s.state = parts.MentionState{Query: w.query, Loading: true}
	}
	peer, q := s.peer, p.ThreadPathsParams{Thread: w.thread, Query: w.query, Limit: mentionLimit}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r, err := peer.ThreadPaths(ctx, q)
		return mentionReply{word: w, paths: r.Paths, err: err}
	}
}

func mentionMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	r, ok := msg.(mentionReply)
	if !ok {
		return false, nil
	}
	s := mentionState(m)
	var fault *p.Error
	if errors.As(r.err, &fault) && fault.Code == p.CodeMethodNotFound {
		s.missing = true
	}
	if w, ok := mentionCurrent(m); !ok || r.word != w || r.word != s.word {
		return true, nil
	}
	if r.err != nil {
		s.failed, s.state = true, parts.MentionState{}
		return true, nil
	}
	items := make([]parts.MentionItem, len(r.paths))
	for i, path := range r.paths {
		start, end := mentionMatch(path.Path, r.word.query)
		items[i] = parts.MentionItem{Path: path.Path, Folder: path.Dir, Start: start, End: end}
	}
	s.state = parts.MentionState{Query: r.word.query, Items: items, Total: len(items)}
	return true, nil
}

func mentionMatch(path, query string) (start, end int) {
	if query == "" {
		return 0, 0
	}
	for i := range path {
		j, rest := i, query
		for rest != "" && j < len(path) {
			a, n := utf8.DecodeRuneInString(path[j:])
			b, k := utf8.DecodeRuneInString(rest)
			if !strings.EqualFold(string(a), string(b)) {
				break
			}
			j, rest = j+n, rest[k:]
		}
		if rest == "" {
			return i, j
		}
	}
	return 0, 0
}

func mentionClaim(m *Model, k tea.KeyPressMsg) (bool, tea.Cmd) {
	s, open := mentionShown(m)
	key := k.String()
	if !open {
		w, ok := mentionCurrent(m)
		return key == "esc" && k.IsRepeat && ok && w == s.shut, nil
	}
	if key == "esc" {
		s.shut = s.word
		return true, nil
	}
	n := len(s.state.Items)
	if n == 0 {
		return false, nil
	}
	switch key {
	case "up", "down":
		if key == "up" {
			s.state.Selected = max(0, s.state.Selected-1)
		} else {
			s.state.Selected = min(n-1, s.state.Selected+1)
		}
		s.state.Top, _ = parts.MentionVisible(m.frame, s.state, mentionRows)
		return true, nil
	case "enter", "tab":
		if k.IsRepeat {
			return true, nil
		}
		return true, mentionPick(m, s)
	}
	return false, nil
}

func mentionPick(m *Model, s *mentionSlot) tea.Cmd {
	defer undoWatch(m, undoSingle)()
	item := s.state.Items[min(s.state.Selected, len(s.state.Items)-1)]
	w := s.word
	text := m.input.text
	rest := text[w.at+1+len(w.query):]
	word := "@" + inputText(item.Path)
	if item.Folder {
		word = strings.TrimSuffix(word, "/") + "/"
	} else if !strings.HasPrefix(rest, " ") {
		word += " "
	} else {
		word, rest = word+" ", rest[1:]
	}
	m.input.text = text[:w.at] + word + rest
	m.input.pos = w.at + len(word)
	m.changed()
	return mentionAsk(m)
}

func mentionAbove(m *Model, f parts.Frame, next []string) []string {
	s, open := mentionShown(m)
	if !open {
		return next
	}
	if len(next) > 0 && f.Size != parts.Tiny {
		next = append(next, "")
	}
	return append(next, parts.MentionRows(f, s.state, mentionRows)...)
}

func mentionHint(m *Model, f parts.Frame, next string) string {
	if s, open := mentionShown(m); open {
		return parts.MentionHint(f, s.state)
	}
	return next
}
