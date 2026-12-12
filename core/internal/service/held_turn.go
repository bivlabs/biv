package service

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

func (s *Threads) Resume(ctx context.Context, who control.Principal, q p.TurnResumeParams) (p.TurnResumeResult, error) {
	var out p.TurnResumeResult
	if err := require(who, "read"); err != nil {
		return out, err
	}
	c := connectionFor(ctx, who)
	if c == nil {
		return out, ErrAttendanceUnavailable
	}
	id := core.RunID(q.Turn)
	run, _, err := s.Engine.Status(id)
	if err != nil {
		return out, err
	}
	if err := resumable(s.Checks.Run(who, run), run, q.Mode); err != nil {
		return out, err
	}
	var mutation core.MutationRecord
	switch q.Mode {
	case p.ResumeObserve:
		if q.RequestKey != "" {
			return out, core.ErrInvalid
		}
	case p.ResumeContinue:
		if err := require(who, "control"); err != nil {
			return out, err
		}
		if access.Caller(who) != run.Request.ClientID {
			return out, control.ErrForbidden
		}
		if err := s.Execution(ctx, who, run.Request); err != nil {
			return out, err
		}
		var unlock func()
		mutation, unlock, err = s.mutation(who, p.TurnResumeMethod, q.RequestKey, q)
		if err != nil {
			return out, err
		}
		_, _, err = s.receipt(mutation)
		unlock()
		if err != nil {
			return out, err
		}
	default:
		return out, core.ErrInvalid
	}
	out = p.TurnResumeResult{Turn: q.Turn, Thread: p.ThreadID(run.SessionID), Replay: true}
	var hold core.Event
	var targets core.TreeStopTargets
	var pos, terminal uint64
	var followed, stopSeen bool
	for {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		run, batch, changed, err := s.Engine.EventBatch(id, pos)
		if err != nil {
			return out, err
		}
		for _, ev := range batch {
			pos = ev.Sequence
			if ev.Hold != nil {
				hold = ev
			}
			if ev.Kind == "turn_continued" {
				if ev.Mutation != nil && ev.Mutation.Key == mutation.Key {
					followed = true
				}
				hold = core.Event{}
			}
			if ev.Kind == "state" && ev.Run != nil && ev.Run.State != core.Running {
				terminal = pos
			}
			if ev.Kind == "stop_requested" && ev.Text != "" && !stopSeen {
				if err := json.Unmarshal([]byte(ev.Text), &targets); err != nil {
					return out, err
				}
				stopSeen = true
			}
		}
		if pos < run.Sequence {
			continue
		}
		out.Cut, out.State = pos, string(run.State)
		if terminal != 0 {
			if q.Mode == p.ResumeContinue {
				tree, err := s.Engine.Tasks(id)
				if err != nil {
					return out, err
				}
				for _, task := range tree.Tasks {
					if task.ID != id && task.State == core.Running {
						if _, err := s.Engine.TaskStatus(ctx, id, task.ID, true); err != nil {
							return out, err
						}
					}
				}
			}
			settled, err := FinalReceipt(ctx, s.Engine, id)
			if err != nil {
				return out, err
			}
			if settled != nil {
				stopped := p.ResumeReceipt{RunReceipt: settled.Receipt}
				if rec := hold.Hold; rec != nil && rec.Decision.Outcome == decisions.HoldExpired {
					stopped.Outcome, stopped.Reason = p.RunLimit, string(decisions.QuestionExpired)
					if rec.Hold.Kind == decisions.ApprovalHold {
						stopped.Outcome, stopped.Reason = p.RunDenied, string(decisions.ApprovalExpired)
					}
				}
				for _, tid := range targets.Turns {
					r, _, err := s.Engine.Status(tid)
					if err != nil {
						return out, err
					}
					if r.State == core.Cancelled {
						stopped.StoppedTurns = append(stopped.StoppedTurns, p.TurnID(tid))
					}
				}
				for _, pid := range targets.Processes {
					r, _, err := s.Engine.Processes.Status(pid)
					if err == nil && r.State == processes.Running {
						if q.Mode == p.ResumeObserve {
							return out, nil
						}
						r, err = awaitProcessEnd(ctx, s.Engine.Processes, pid)
					}
					if err != nil {
						return out, err
					}
					if r.State == processes.Cancelled {
						stopped.StoppedProcesses = append(stopped.StoppedProcesses, p.ProcessID(pid))
					}
				}
				out.Cut, out.Receipt = terminal, &stopped
				return out, nil
			}
		}
		if rec := hold.Hold; rec != nil {
			h := rec.Hold
			if h.Root != id || h.Thread != string(run.SessionID) {
				return out, core.ErrConflict
			}
			out.Hold = &p.ResumeHold{ID: h.ID, Kind: string(h.Kind), Revision: h.Sequence, SHA256: h.SHA256,
				Deadline: h.Deadline, Disposition: string(rec.Decision.Outcome)}
			out.Cut = hold.Sequence
			if h.Kind == decisions.RequiredQuestion && rec.Decision.Outcome == decisions.HoldAnswered && rec.Result.ID == "" {
				out.State = string(decisions.RecoveryUnknown)
				out.Receipt = &p.ResumeReceipt{RunReceipt: p.RunReceipt{Outcome: p.RunFailed, Reason: "continuation_unconfirmed"}}
				return out, nil
			}
			if h.Kind == decisions.ApprovalHold && rec.Decision.Outcome != decisions.HoldPending {
				followed = true
			}
			if rec.Decision.Outcome == decisions.HoldPending || h.Kind == decisions.RequiredQuestion && run.State == core.AnswerReady {
				if core.HoldDeadlinePassed(s.Engine, h) {
					out.State = string(decisions.HoldExpired)
					if rec.Decision.Outcome == decisions.HoldPending {
						out.Hold.Disposition = out.State
					}
					out.Receipt = &p.ResumeReceipt{RunReceipt: p.RunReceipt{Outcome: p.RunLimit, Reason: string(decisions.QuestionExpired)}}
					if h.Kind == decisions.ApprovalHold {
						out.Receipt.Outcome, out.Receipt.Reason = p.RunDenied, string(decisions.ApprovalExpired)
					} else if rec.Decision.Outcome == decisions.HoldAnswered {
						out.Receipt.Reason = "run_deadline"
					}
					return out, nil
				}
				if q.Mode == p.ResumeObserve || followed || rec.Decision.Outcome == decisions.HoldPending {
					return out, nil
				}
				m, unlock, err := s.mutation(who, p.TurnResumeMethod, q.RequestKey, q)
				if err != nil {
					return out, err
				}
				var claimed bool
				if _, exists, checkErr := s.receipt(m); checkErr != nil {
					err = checkErr
				} else if !exists {
					claimed, err = core.ContinueAnswer(core.WithMutation(ctx, m, who.Commit), s.Engine, id, access.Caller(who), hold)
				}
				unlock()
				if errors.Is(err, core.ErrContinuationUnavailable) {
					out.Receipt = &p.ResumeReceipt{RunReceipt: p.RunReceipt{Outcome: p.RunFailed, Reason: "continuation_unavailable"}}
					return out, nil
				}
				if err != nil {
					return out, err
				}
				out.Replay = !claimed
				followed = true
			}
		}
		if q.Mode == p.ResumeObserve {
			return out, nil
		}
		out.Hold = nil
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-changed:
		}
	}
}
