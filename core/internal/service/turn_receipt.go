package service

import (
	"context"
	"maps"
	"slices"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/tools/gate"
	p "github.com/bivlabs/biv/core/protocol"
)

type ReceiptReader struct{ *Threads }

func (s ReceiptReader) Read(ctx context.Context, who control.Principal, q p.TurnResumeParams) (p.TurnReceipt, error) {
	var out p.TurnReceipt
	if err := require(who, "read"); err != nil {
		return out, err
	}
	if connectionFor(ctx, who) == nil {
		return out, ErrAttendanceUnavailable
	}
	id := core.RunID(q.Turn)
	r, _, err := s.Engine.Status(id)
	if err != nil {
		return out, err
	}
	if !s.Checks.Run(who, r) || r.ParentRunID != "" || r.Attendance == "" || r.Request.Loop.Version != 1 {
		return out, control.ErrForbidden
	}
	out.Turn, out.Thread = q.Turn, p.ThreadID(r.SessionID)
	var resumed *p.ResumeReceipt
	switch q.Mode {
	case p.ResumeContinue:
		v, err := s.Resume(ctx, who, q)
		if err != nil {
			return out, err
		}
		resumed = v.Receipt
	case p.ResumeObserve:
		if q.RequestKey != "" {
			return out, core.ErrInvalid
		}
	default:
		return out, core.ErrInvalid
	}
	var hold core.Event
	var closed decisions.HoldTerminal
	var facts receiptEvidence
	var offer toolOffer
	paths := map[string]bool{}
	var pos, terminal uint64
	for {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		r, batch, changed, err := s.Engine.EventBatch(id, pos)
		if err != nil {
			return out, err
		}
		for _, ev := range batch {
			pos = ev.Sequence
			facts.observe(ev, paths)
			offer.observe(ev)
			if k := ev.PicturesKept; k != nil {
				out.PicturesKept += k.Count
			}
			if a := ev.Assumption; a != nil {
				out.Assumptions = append(out.Assumptions, p.ReceiptAssumption{Choice: a.ChoiceID, Option: a.OptionID})
			}
			if ev.Hold != nil {
				hold = ev
				out.Changes, out.Checks = slices.Sorted(maps.Keys(paths)), facts.currentChecks()
				if t := ev.Hold.Terminal; t.Kind != "" {
					closed = t
				}
			}
			if ev.Kind == "turn_continued" {
				hold = core.Event{}
			}
			if ev.Kind == "state" && ev.Run != nil && ev.Run.State != core.Running {
				terminal = pos
			}
		}
		if pos < r.Sequence {
			continue
		}
		out.Cut, out.ToolsNotOffered = pos, offer.notOffered(r.Request.ToolMask)
		switch r.State {
		case core.Completed, core.Failed, core.Cancelled, core.Interrupted:
			settled, err := FinalReceipt(ctx, s.Engine, id)
			if err != nil {
				return out, err
			}
			if settled == nil {
				tree, err := s.Engine.Tasks(id)
				if err != nil {
					return out, err
				}
				for _, task := range tree.Tasks {
					if task.ID == id {
						continue
					}
					child, changed, err := s.Engine.Status(task.ID)
					if err != nil {
						return out, err
					}
					switch child.State {
					case core.Completed, core.Cancelled, core.Interrupted, core.Failed:
						continue
					}
					select {
					case <-changed:
					case <-ctx.Done():
						return out, ctx.Err()
					}
				}
				continue
			}
			out.Cut, out.RunReceipt, out.Usage = terminal, settled.Receipt, &settled.Usage
			projectStop(&out, r, closed)
			routeWords(&out, r, routeZone(s.Threads))
			return out, nil
		}
		rec := hold.Hold
		if rec != nil {
			h := rec.Hold
			if h.Root != id || h.Thread != string(r.SessionID) {
				return out, core.ErrConflict
			}
			out.Cut = hold.Sequence
			switch {
			case resumed != nil:
				out.Outcome, out.Reason = resumed.Outcome, resumed.Reason
				if out.Reason == "continuation_unavailable" {
					out.NextChoices = []string{string(turnpolicy.Continue)}
				}
				describeReceipt(&out, r.DisplayLanguage)
				return out, nil
			case rec.Terminal.Kind == decisions.TerminalDenied || rec.Terminal.Kind == decisions.TerminalLimit:
				out.Outcome, out.Reason = p.RunOutcome(rec.Terminal.Kind), string(rec.Terminal.Reason)
				describeReceipt(&out, r.DisplayLanguage)
				return out, nil
			case rec.Decision.Outcome == decisions.HoldPending:
				if core.HoldDeadlinePassed(s.Engine, h) {
					out.Outcome, out.Reason = p.RunLimit, string(decisions.QuestionExpired)
					if h.Kind == decisions.ApprovalHold {
						out.Outcome, out.Reason = p.RunDenied, string(decisions.ApprovalExpired)
					}
					describeReceipt(&out, r.DisplayLanguage)
					return out, nil
				}
				switch h.Kind {
				case decisions.RequiredQuestion:
					out.Outcome = p.RunNeedsAnswer
					if hold.Question != nil {
						out.OpenQuestions = []p.ReceiptQuestion{{ID: h.ID, Text: hold.Question.Spec.Prompt}}
					}
				case decisions.ApprovalHold:
					if !core.IsProtectedApproval(h.ID) || hold.Approval == nil || hold.Approval.Danger == nil {
						return out, core.ErrConflict
					}
					if !gate.ReviewableFileEffect(hold.Approval.ToolCall.Name, hold.Approval.Danger.Class) {
						return out, control.ErrForbidden
					}
					out.Outcome = p.RunNeedsOwner
				default:
					return out, core.ErrConflict
				}
				out.Hold = &p.ResumeHold{ID: h.ID, Kind: string(h.Kind), Revision: h.Sequence, SHA256: h.SHA256,
					Deadline: h.Deadline, Disposition: string(rec.Decision.Outcome)}
				describeReceipt(&out, r.DisplayLanguage)
				return out, nil
			case r.State == core.AnswerReady:
				return out, core.ErrConflict
			}
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return out, ctx.Err()
		}
	}
}

func projectStop(out *p.TurnReceipt, r core.Run, closed decisions.HoldTerminal) {
	if f := r.Failure; f != nil {
		if f.FailureReason != "" && (out.Outcome == p.RunFailed || f.FailureReason == "plan_window_used" && out.Outcome == p.RunLimit) {
			out.Reason = f.FailureReason
		}
		out.Impact = string(f.Impact)
		choices := f.NextChoices
		if out.Impact == "" && out.Outcome == p.RunFailed {
			impact, next := turnpolicy.Recovery("stop", out.Reason, f.Transient, false, !f.RetrySafe, false)
			out.Impact, choices = string(impact), next
		}
		for _, choice := range choices {
			out.NextChoices = append(out.NextChoices, string(choice))
		}
	}
	if v := r.Progress; v != nil {
		out.Progress = &p.ReceiptProgress{Cut: v.Cut, Sequence: v.Sequence, CompletedSteps: v.Done, Rounds: &v.Rounds}
		for _, ref := range v.Checks {
			out.Progress.CheckRefs = append(out.Progress.CheckRefs, p.ReceiptCheckRef{Turn: p.TurnID(ref.RunID), Sequence: ref.Sequence})
		}
	}
	if closed.Kind == decisions.TerminalDenied && (r.State == core.Completed || out.Outcome == p.RunDenied || r.State == core.Cancelled && closed.Reason == decisions.ApprovalExpired) {
		out.Outcome, out.Reason, out.Report = p.RunDenied, string(closed.Reason), ""
	}
	if closed.Kind == decisions.TerminalLimit && out.Outcome == p.RunLimit {
		out.Reason = string(closed.Reason)
	}
	if r.State == core.Interrupted {
		out.Outcome, out.Reason, out.Report = p.RunFailed, string(core.Interrupted), ""
	}
	describeReceipt(out, r.DisplayLanguage)
}
