package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

const (
	ReminderClientGone         = "client_gone"
	ReminderConversationGone   = "conversation_gone"
	ReminderConversationLegacy = "conversation_legacy"
	ReminderSignInRequired     = "sign_in_required"
	ReminderRefused            = "refused"
)

type ReminderClients interface {
	Client(id string) (control.Principal, error)
}

type reminderOutcome struct {
	run    core.RunID
	reason string
	wait   bool
	until  *time.Time
	busy   <-chan struct{}
}

func reminderMutation(e reminders.Entry) core.MutationRecord {
	identity, _ := json.Marshal([3]string{"reminder", e.ID, e.Next.UTC().Format(time.RFC3339Nano)})
	return core.MutationRecord{Key: hash(identity), Digest: hash(identity)}
}

func reminderStart(ctx context.Context, s *Threads, clients ReminderClients, d reminders.Due, now time.Time) (reminderOutcome, error) {
	m := reminderMutation(d.Entry)
	if e, found, err := s.receipt(m); err != nil || found {
		return reminderOutcome{run: e.RunID}, err
	}
	thread := p.ThreadID(d.Entry.Conversation)
	if core.ThreadAttendance(core.SessionID(thread)) == "" {
		return reminderOutcome{reason: ReminderConversationLegacy}, nil
	}
	cat := s.catalog()
	own := cat.groups[thread]
	if len(own) == 0 {
		return reminderOutcome{reason: ReminderConversationGone}, nil
	}
	last := own[len(own)-1]
	if busy, err := reminderBusy(s.Engine, last.ID); err != nil || busy != nil {
		return reminderOutcome{busy: busy}, err
	}
	who, err := clients.Client(last.Request.ClientID)
	if errors.Is(err, control.ErrClosed) {
		return reminderOutcome{}, err
	}
	if err != nil || require(who, "submit") != nil {
		return reminderOutcome{reason: ReminderClientGone}, nil
	}
	runs, err := s.lineage(ctx, who, cat, thread)
	if err != nil || runs[len(runs)-1].Request.Workspace != d.Entry.Workspace {
		return reminderOutcome{reason: ReminderConversationGone}, nil
	}
	req := core.Request{RequestID: m.Key, SessionID: core.SessionID(thread), Workspace: d.Entry.Workspace,
		Prompt: d.Entry.Words, Mode: "work", AllowWrite: access.Grant(who, "write"), AllowExec: access.Grant(who, "exec"),
		ApprovalPolicy: "guarded"}
	if err := turnPolicy(s, who, &req, false, p.LoopRequest{}); err != nil || req.Loop.Version != 1 {
		return reminderOutcome{reason: ReminderRefused}, nil
	}
	req.Unattended = true
	if err := selectTurnRoute(ctx, s, &req, thread, runs, p.LoopRequest{}); err != nil {
		return reminderRefusal(err)
	}
	if err := core.PinUnattendedSubscription(ctx, s.Engine, &req); err != nil {
		return reminderRefusal(err)
	}
	if until, spent := reminderPlanSpent(s.Engine, req, now); spent {
		return reminderOutcome{wait: true, until: until}, nil
	}
	applyLoopOffers(ctx, s.Engine, &req, nil)
	req.Instructions += reminderNote(d, now)
	if err := s.Input(ctx, who, "", true, &req); err != nil {
		return reminderRefusal(err)
	}
	if err := access.StampRequest(who, &req); err != nil {
		return reminderRefusal(err)
	}
	if req, err = core.ParseRequest(req); err != nil {
		return reminderRefusal(err)
	}
	req.Reminder = &core.ReminderOrigin{ID: d.Entry.ID, Due: d.Entry.Next, Missed: d.Missed}
	release, err := AdmitClient(s.Engine, who, req, func() bool { return false })
	if err != nil {
		return reminderRefusal(err)
	}
	defer release()
	run, err := s.Engine.SubmitWithWorkAccess(core.WithMutation(ctx, m, who.Commit), req, s.WorkAccess(who))
	if err != nil {
		if busy, busyErr := reminderBusy(s.Engine, last.ID); busyErr != nil || busy != nil {
			return reminderOutcome{busy: busy}, busyErr
		}
		return reminderRefusal(err)
	}
	return reminderOutcome{run: run.ID}, nil
}

func reminderPlanSpent(e *core.Engine, req core.Request, now time.Time) (*time.Time, bool) {
	statuses, err := e.Quota.Routing()
	if err != nil {
		return nil, false
	}
	w := quota.LimitingWindow(statuses, string(req.Provider), string(req.Auth), req.AuthBindingID, req.Model, now)
	if w == nil || w.UsedPercent < 100 {
		return nil, false
	}
	return w.ResetAt, true
}

func reminderBusy(e *core.Engine, id core.RunID) (<-chan struct{}, error) {
	run, changed, err := e.Status(id)
	if err != nil {
		return nil, err
	}
	switch run.State {
	case core.Running, core.NeedsAnswer, core.AnswerReady:
		return changed, nil
	}
	return nil, nil
}

func reminderRefusal(err error) (reminderOutcome, error) {
	var plan *core.PlanLimitStopError
	var limit *LimitError
	var signIn *core.SignInRequiredError
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return reminderOutcome{}, err
	case errors.As(err, &plan):
		return reminderOutcome{wait: true, until: plan.Until}, nil
	case errors.As(err, &limit):
		return reminderOutcome{wait: true}, nil
	case errors.As(err, &signIn):
		return reminderOutcome{reason: ReminderSignInRequired}, nil
	}
	return reminderOutcome{reason: ReminderRefused}, nil
}

const reminderClock = "2006-01-02 15:04 Mon"

func reminderNote(d reminders.Due, now time.Time) string {
	loc, err := time.LoadLocation(d.Entry.Zone)
	if err != nil {
		loc = time.UTC
	}
	note := fmt.Sprintf("\n\nReminder: the person set this in this conversation for %s (%s). It starts now, at %s, and nobody is watching.",
		d.Entry.Next.In(loc).Format(reminderClock), d.Entry.Zone, now.In(loc).Format(reminderClock))
	if d.Missed > 1 {
		note += fmt.Sprintf(" Biv was not running at %d of its due times; this one turn stands for all of them.", d.Missed)
	}
	if now.Sub(d.Entry.Next) >= time.Minute {
		note += " Say plainly that this comes late."
	}
	return note + " Do what the words ask as you would with the person here; anything that needs their yes waits until they are back."
}
