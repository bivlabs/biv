package service

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/reminders"
	p "github.com/bivlabs/biv/core/protocol"
)

type ThreadReminders struct {
	Threads *Threads
	Now     func() time.Time
}

func (s ThreadReminders) Read(ctx context.Context, who control.Principal, q p.ThreadRemindersParams) (p.ThreadRemindersResult, error) {
	out := p.ThreadRemindersResult{Fired: []p.ReminderFired{}}
	cut, err := s.Threads.Cut(ctx, who, q.Thread)
	if err != nil {
		return out, err
	}
	if err := readableCut(s.Threads, who, q.Thread, cut); err != nil {
		return out, err
	}
	out.Through = s.Now().UTC()
	entries, err := s.Threads.Reminders.Conversation(cut.Workspace, string(q.Thread))
	if err != nil {
		return out, err
	}
	byID := map[string]reminders.Entry{}
	for _, e := range entries {
		byID[e.ID] = e
	}
	after := reminderNoteCutoff(cut.Runs, q, out.Through)
	for _, run := range cut.Runs {
		origin := run.Request.Reminder
		if origin == nil || run.SessionID != core.SessionID(q.Thread) {
			continue
		}
		started := run.CreatedAt
		last := byID[origin.ID].Last
		if last != nil && last.Run == string(run.ID) {
			started = last.At
		}
		if !started.After(after) {
			continue
		}
		outcome, err := reminderRunOutcome(s.Threads.Engine, run, started)
		if err != nil {
			return out, err
		}
		fired := p.ReminderFired{Reminder: origin.ID, Text: byID[origin.ID].Words, Due: origin.Due,
			Missed: origin.Missed, Outcome: outcome, Turn: p.TurnID(run.ID)}
		if run.State == core.Failed {
			fired.RunFailed, fired.Reason = true, reminderFailedReason(run)
		}
		if last != nil && last.Run == string(run.ID) {
			reminderNoteCount(&fired, last)
		}
		out.Fired = append(out.Fired, fired)
	}
	for _, e := range entries {
		if last := e.Last; last != nil && last.Reason != "" && last.At.After(after) {
			fired := p.ReminderFired{Reminder: e.ID, Text: e.Words, Due: last.Due, Missed: last.Missed,
				Outcome: p.ReminderNotRun, Reason: reminderNotRunReason(last.Reason)}
			reminderNoteCount(&fired, last)
			out.Fired = append(out.Fired, fired)
		}
	}
	slices.SortStableFunc(out.Fired, func(a, b p.ReminderFired) int {
		return cmp.Or(a.Due.Compare(b.Due), cmp.Compare(a.Reminder, b.Reminder))
	})
	out.Fired = reminderNoteFold(out.Fired)
	return out, nil
}

func reminderNoteCutoff(runs []core.Run, q p.ThreadRemindersParams, now time.Time) time.Time {
	var after time.Time
	if q.Since != nil {
		after = *q.Since
	}
	for _, run := range runs {
		if run.Request.Reminder != nil || run.ParentRunID != "" {
			continue
		}
		end := run.UpdatedAt
		switch run.State {
		case core.Running, core.NeedsAnswer, core.AnswerReady:
			end = now
		}
		if end.After(after) {
			after = end
		}
	}
	return after
}

func reminderRunOutcome(e *core.Engine, run core.Run, started time.Time) (p.ReminderOutcome, error) {
	origin := run.Request.Reminder
	held := run.State == core.NeedsAnswer || run.State == core.AnswerReady
	if run.State == core.Running {
		approvals, err := e.Approvals(run.ID)
		if err != nil {
			return "", err
		}
		held = slices.ContainsFunc(approvals, func(a core.ApprovalView) bool { return a.State == "pending" })
	}
	switch {
	case held:
		return p.ReminderHeld, nil
	case origin.Missed > 1 || started.Sub(origin.Due) >= time.Minute:
		return p.ReminderLate, nil
	}
	return p.ReminderRan, nil
}

func reminderNotRunReason(reason string) p.ReminderReason {
	switch reason {
	case ReminderClientGone:
		return p.ReminderNotAllowed
	case ReminderSignInRequired:
		return p.ReminderSignIn
	}
	return p.ReminderError
}
