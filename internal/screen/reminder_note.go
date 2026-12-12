package screen

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

type reminderNotePeer interface {
	ReminderNoteAvailable() bool
	ReadReminders(context.Context, p.ThreadRemindersParams) (p.ThreadRemindersResult, error)
}

type reminderNoteReply struct {
	thread     p.ThreadID
	mark       string
	unreadable bool
	read       bool
	result     p.ThreadRemindersResult
}

type reminderNoteSlot struct {
	thread p.ThreadID
	items  []parts.ReminderNoteItem
}

func reminderNoteRead(ctx context.Context, peer conversationPeer, dir string, thread p.ThreadID) reminderNoteReply {
	reader, ok := peer.(reminderNotePeer)
	if !ok || !reader.ReminderNoteAvailable() {
		return reminderNoteReply{}
	}
	file, err := draftFile(dir, thread)
	if err != nil {
		return reminderNoteReply{}
	}
	r := reminderNoteReply{thread: thread, mark: file + ".reminders"}
	q := p.ThreadRemindersParams{Thread: thread}
	data, err := os.ReadFile(r.mark)
	switch {
	case err == nil:
		since, err := time.Parse(time.RFC3339Nano, string(data))
		r.unreadable = err != nil
		if err == nil {
			q.Since = &since
		}
	case !errors.Is(err, fs.ErrNotExist):
		r.unreadable = true
	}
	r.result, err = reader.ReadReminders(ctx, q)
	r.read = err == nil
	return r
}

func reminderNoteSet(m *Model, r reminderNoteReply) {
	s := slot[reminderNoteSlot](m)
	*s = reminderNoteSlot{}
	if r.unreadable {
		seenReadFailed(m)
	}
	if !r.read || r.thread != m.options.Thread {
		return
	}
	if storeDraft(r.mark, r.result.Through.UTC().Format(time.RFC3339Nano)) != nil {
		seenSaveFailed(m)
	}
	seen := reminderNoteSeenTurns(m)
	for _, fired := range r.result.Fired {
		if item, ok := reminderNoteItem(fired); ok && (fired.Turn == "" || !seen[fired.Turn]) {
			s.items = append(s.items, item)
		}
	}
	s.thread = r.thread
}

func reminderNoteSeenTurns(m *Model) map[p.TurnID]bool {
	seen := map[p.TurnID]bool{}
	if m.lastSeen == nil || m.lastSeen.ID == "" {
		return seen
	}
	end := slices.Index(m.state.Order, m.lastSeen.ID)
	for _, id := range m.state.Order[:end+1] {
		seen[m.state.Items[id].Turn] = true
	}
	return seen
}

func reminderNoteItem(f p.ReminderFired) (parts.ReminderNoteItem, bool) {
	item := parts.ReminderNoteItem{Text: f.Text, Due: f.Due, Missed: f.Missed, Repeats: f.Repeats, RecoveredAfter: f.RecoveredAfter}
	switch f.Outcome {
	case p.ReminderHeld:
		item.Outcome = parts.ReminderHeld
	case p.ReminderLate:
		item.Outcome = parts.ReminderLate
	case p.ReminderRan:
		item.Outcome = parts.ReminderRan
	case p.ReminderNotRun:
		item.Outcome = parts.ReminderNotRun
	default:
		return item, false
	}
	if f.RunFailed && (item.Outcome == parts.ReminderRan || item.Outcome == parts.ReminderLate) {
		item.Outcome = parts.ReminderFailed
	}
	if item.Outcome == parts.ReminderNotRun || item.Outcome == parts.ReminderFailed {
		item.Reason = parts.ReminderReasonError
		switch f.Reason {
		case p.ReminderNotAllowed:
			item.Reason = parts.ReminderReasonNotAllowed
		case p.ReminderSignIn:
			item.Reason = parts.ReminderReasonSignIn
		}
	}
	return item, true
}

func reminderNoteRows(m *Model, width int) []string {
	s := slot[reminderNoteSlot](m)
	if len(s.items) == 0 || s.thread != m.options.Thread {
		return nil
	}
	f := m.frame
	f.Width = width
	rows := parts.ReminderNote(f, parts.ReminderNoteState{Items: s.items, Now: m.now().In(m.options.Zone)})
	for i, row := range rows {
		rows[i] = strings.TrimPrefix(row, "  ")
	}
	return rows
}

func reminderNoteClear(m *Model) {
	*slot[reminderNoteSlot](m) = reminderNoteSlot{}
}
