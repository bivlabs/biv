package screen

import (
	"slices"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

const undoLimit = 100

const (
	undoNone   = ""
	undoTyping = "typing"
	undoBack   = "backspace"
	undoDelete = "delete"
	undoSingle = "single"
)

type undoState struct {
	input  editor
	images []attachment
}

type undoSlot struct {
	started bool
	thread  p.ThreadID
	steps   []undoState
	seen    undoState
	run     string
	depth   int
}

func init() {
	register(feature{name: "undo", rank: 90, claim: undoClaim})
}

func undoOf(m *Model) *undoSlot {
	s := slot[undoSlot](m)
	if !s.started {
		s.started = true
		undoRestart(m, s)
	}
	return s
}

func undoNow(m *Model) undoState {
	return undoState{input: m.input, images: slices.Clone(m.images)}
}

func undoRestart(m *Model, s *undoSlot) {
	s.thread, s.steps, s.run, s.seen = m.options.Thread, nil, undoNone, undoNow(m)
}

func undoSame(a, b undoState) bool {
	return a.input.text == b.input.text && slices.EqualFunc(a.images, b.images, func(x, y attachment) bool {
		return x.key == y.key && x.ref == y.ref
	})
}

func undoKind(k tea.KeyPressMsg) string {
	switch k.String() {
	case "backspace":
		return undoBack
	case "delete":
		return undoDelete
	case "ctrl+w", "alt+backspace", "ctrl+u", "ctrl+k", "shift+enter", "alt+enter", "ctrl+j", "esc":
		return undoSingle
	case "tab", "enter":
		return undoNone
	}
	if k.Text != "" {
		return undoTyping
	}
	return undoNone
}

func undoWatch(m *Model, kind string) func() {
	s := undoOf(m)
	s.depth++
	before := undoNow(m)
	return func() {
		s.depth--
		if s.depth == 0 && !undoSame(before, undoNow(m)) {
			undoRecord(m, s, before, kind)
		}
	}
}

func undoRecord(m *Model, s *undoSlot, before undoState, kind string) {
	if kind == undoNone || s.thread != m.options.Thread {
		undoRestart(m, s)
		return
	}
	if !undoSame(before, s.seen) {
		s.steps, s.run = nil, undoNone
	}
	after := undoNow(m)
	grows := kind == s.run && before.input.pos == s.seen.input.pos &&
		(kind != undoTyping || !undoNewWord(before.input, after.input))
	if !grows {
		s.steps = append(s.steps, before)
		if extra := len(s.steps) - undoLimit; extra > 0 {
			s.steps = slices.Delete(s.steps, 0, extra)
		}
	}
	s.run, s.seen = kind, after
	if kind == undoSingle {
		s.run = undoNone
	}
}

func undoNewWord(before, after editor) bool {
	prev, _ := utf8.DecodeLastRuneInString(before.text[:before.pos])
	next, _ := utf8.DecodeRuneInString(after.text[before.pos:])
	return unicode.IsSpace(prev) && !unicode.IsSpace(next)
}

func undoClaim(m *Model, k tea.KeyPressMsg) (bool, tea.Cmd) {
	s := undoOf(m)
	if s.thread != m.options.Thread || !undoSame(undoNow(m), s.seen) {
		undoRestart(m, s)
	}
	if k.String() != "ctrl+z" || !m.composerFocused() {
		return false, nil
	}
	if m.sending || len(s.steps) == 0 {
		return true, nil
	}
	last := s.steps[len(s.steps)-1]
	s.steps = s.steps[:len(s.steps)-1]
	m.input, m.images = last.input, last.images
	m.changed()
	s.run, s.seen = undoNone, undoNow(m)
	return true, nil
}
