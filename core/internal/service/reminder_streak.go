package service

import (
	"errors"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/reminders"
	p "github.com/bivlabs/biv/core/protocol"
)

const ReminderRunFailed = "failed"

func reminderSettleAll(e *core.Engine, store *reminders.Store, now time.Time) ([]<-chan struct{}, error) {
	open, err := store.Unsettled()
	if err != nil {
		return nil, err
	}
	var going []<-chan struct{}
	for _, entry := range open {
		changed, err := reminderSettle(e, store, entry, now)
		if err != nil {
			return nil, err
		}
		if changed != nil {
			going = append(going, changed)
		}
	}
	return going, nil
}

func reminderSettle(e *core.Engine, store *reminders.Store, entry reminders.Entry, now time.Time) (<-chan struct{}, error) {
	last := entry.Last
	if last == nil || last.Run == "" || last.Ended {
		return nil, nil
	}
	end, failed := reminders.RunStopped, ""
	run, changed, err := e.Status(core.RunID(last.Run))
	switch {
	case errors.Is(err, core.ErrNotFound) || errors.Is(err, core.ErrQuarantined):
	case err != nil:
		return nil, err
	case run.State == core.Completed:
		end = reminders.RunSucceeded
	case run.State == core.Failed:
		end, failed = reminders.RunFailed, reminderFailureKey(run)
	case run.State != core.Cancelled && run.State != core.Interrupted:
		return changed, nil
	}
	_, err = store.Settled(entry.Workspace, entry.ID, last.Run, end, failed, now)
	if errors.Is(err, reminders.ErrState) {
		return nil, nil
	}
	return nil, err
}

func reminderFailureKey(run core.Run) string {
	if f := run.Failure; f != nil && slices.Contains(provider.Reasons, f.FailureReason) {
		return f.FailureReason
	}
	return ReminderRunFailed
}

func reminderFailedReason(run core.Run) p.ReminderReason {
	switch reminderFailureKey(run) {
	case "auth_expired", "auth_revoked":
		return p.ReminderSignIn
	}
	return p.ReminderError
}

func reminderNoteCount(fired *p.ReminderFired, last *reminders.Firing) {
	if last.Repeats >= 2 {
		fired.Repeats = last.Repeats
	}
	fired.RecoveredAfter = last.RecoveredAfter
}

func reminderNoteFold(fired []p.ReminderFired) []p.ReminderFired {
	counted := make([]bool, len(fired))
	for i, f := range fired {
		n := max(f.Repeats-1, f.RecoveredAfter)
		for j := i - 1; j >= 0 && n > 0; j-- {
			if fired[j].Reminder != f.Reminder {
				continue
			}
			if fired[j].Outcome != p.ReminderNotRun && !fired[j].RunFailed {
				break
			}
			counted[j], n = true, n-1
		}
	}
	out := fired[:0:0]
	for i, f := range fired {
		if !counted[i] {
			out = append(out, f)
		}
	}
	return out
}
