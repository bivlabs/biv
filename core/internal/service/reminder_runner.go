package service

import (
	"context"
	"errors"
	"time"

	"github.com/bivlabs/biv/core/internal/goals/progress"
	"github.com/bivlabs/biv/core/internal/reminders"
)

type ReminderRunner struct {
	threads *Threads
	store   *reminders.Store
	clients ReminderClients
	now     func() time.Time
	report  func(error)
	after   func(time.Duration) (<-chan time.Time, func() bool)
	waits   map[string]time.Time
}

func StartReminders(ctx context.Context, threads *Threads, store *reminders.Store, clients ReminderClients,
	now func() time.Time, report func(error)) (stop func()) {
	return newReminderRunner(threads, store, clients, now, report).start(ctx)
}

func newReminderRunner(threads *Threads, store *reminders.Store, clients ReminderClients, now func() time.Time, report func(error)) *ReminderRunner {
	return &ReminderRunner{threads: threads, store: store, clients: clients, now: now, report: report,
		after: func(d time.Duration) (<-chan time.Time, func() bool) {
			t := time.NewTimer(d)
			return t.C, t.Stop
		}, waits: map[string]time.Time{}}
}

func (r *ReminderRunner) start(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.loop(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (r *ReminderRunner) loop(ctx context.Context) {
	for {
		changed := r.store.Changed()
		wake, busy, err := r.sweep(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			r.report(err)
			now := r.now()
			wake = now.Add(progress.PlanResetWait(nil, now))
		}
		var timer <-chan time.Time
		stopTimer := func() bool { return false }
		if !wake.IsZero() {
			timer, stopTimer = r.after(max(wake.Sub(r.now()), 0))
		}
		moved, stopBusy := reminderAnyClosed(busy)
		select {
		case <-ctx.Done():
		case <-changed:
		case <-timer:
		case <-moved:
		}
		stopTimer()
		stopBusy()
	}
}

func (r *ReminderRunner) sweep(ctx context.Context) (time.Time, []<-chan struct{}, error) {
	now := r.now()
	busy, err := reminderSettleAll(r.threads.Engine, r.store, now)
	if err != nil {
		return time.Time{}, nil, err
	}
	due, err := r.store.Due(now)
	if err != nil {
		return time.Time{}, nil, err
	}
	seen := map[string]bool{}
	for _, d := range due {
		id := d.Entry.ID
		seen[id] = true
		if at, waiting := r.waits[id]; waiting && now.Before(at) {
			continue
		}
		delete(r.waits, id)
		o, err := reminderStart(ctx, r.threads, r.clients, d, now)
		if err != nil {
			return time.Time{}, nil, err
		}
		switch {
		case o.wait:
			r.waits[id] = now.Add(progress.PlanResetWait(o.until, now))
		case o.busy != nil:
			busy = append(busy, o.busy)
		default:
			if _, err := reminderSettle(r.threads.Engine, r.store, d.Entry, now); err != nil {
				return time.Time{}, nil, err
			}
			_, err := r.store.Fired(d.Entry.Workspace, id, now, string(o.run), o.reason)
			if err != nil && !errors.Is(err, reminders.ErrState) && !errors.Is(err, reminders.ErrNotDue) {
				return time.Time{}, nil, err
			}
		}
	}
	var wake time.Time
	for id, at := range r.waits {
		if !seen[id] {
			delete(r.waits, id)
		} else if wake.IsZero() || at.Before(wake) {
			wake = at
		}
	}
	next, ok, err := r.store.NextAfter(now)
	if err != nil {
		return time.Time{}, nil, err
	}
	if ok && (wake.IsZero() || next.Before(wake)) {
		wake = next
	}
	return wake, busy, nil
}

func reminderAnyClosed(signals []<-chan struct{}) (<-chan struct{}, func()) {
	if len(signals) == 0 {
		return nil, func() {}
	}
	moved, quit := make(chan struct{}, 1), make(chan struct{})
	for _, signal := range signals {
		go func() {
			select {
			case <-signal:
				select {
				case moved <- struct{}{}:
				default:
				}
			case <-quit:
			}
		}()
	}
	return moved, func() { close(quit) }
}
