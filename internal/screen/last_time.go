package screen

import (
	"strings"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

const (
	lastTimeQuiet = time.Hour
	lastTimeStale = 14 * 24 * time.Hour
)

type lastTimeSlot struct {
	thread p.ThreadID
	did    string
	at     time.Time
	state  p.TurnState
	set    bool
}

func lastTimeSet(m *Model, h p.ThreadReadResult) {
	s := slot[lastTimeSlot](m)
	*s = lastTimeSlot{}
	if len(h.Turns) == 0 {
		return
	}
	turn := h.Turns[len(h.Turns)-1]
	switch turn.State {
	case p.TurnCompleted, p.TurnStopped, p.TurnFailed:
	default:
		return
	}
	at := turn.StartedAt
	if turn.EndedAt != nil {
		at = *turn.EndedAt
	}
	if age := m.now().Sub(at); age < lastTimeQuiet || age > lastTimeStale {
		return
	}
	*s = lastTimeSlot{thread: h.Thread.ID, at: at, state: turn.State, set: true}
	if asked := goBackRequests(m); len(asked) > 0 && asked[len(asked)-1].at.Equal(turn.StartedAt) {
		s.did = asked[len(asked)-1].text
	}
}

func lastTimeRows(m *Model, width int) []string {
	s := slot[lastTimeSlot](m)
	if !s.set || s.thread != m.options.Thread {
		return nil
	}
	var next string
	switch s.state {
	case p.TurnStopped:
		next = m.words("Pick up where it stopped", "멈춘 곳부터 이어서 하기")
	case p.TurnFailed:
		next = m.words("Try the part that failed again", "안 된 부분 다시 해 보기")
	}
	f := m.frame
	f.Width = width
	rows := parts.LastTimeNote(f, parts.LastTimeState{Did: s.did, Next: next, At: s.at, Now: m.now()})
	for i, row := range rows {
		rows[i] = strings.TrimPrefix(row, "  ")
	}
	return rows
}

func lastTimeClear(m *Model) {
	*slot[lastTimeSlot](m) = lastTimeSlot{}
}
