package service

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type AlreadyDecided struct {
	Approval *p.Approval
	Question *p.Question
}

func (*AlreadyDecided) Error() string { return "This request has already been decided." }
func (s *Threads) gate(ctx context.Context, who control.Principal, id string, question bool) (core.Event, error) {
	if err := require(who, "control"); err != nil {
		return core.Event{}, err
	}

	target, ok, err := core.LookupGate(s.Engine, id, question)
	if err != nil {
		return core.Event{}, err
	}
	if !ok {
		return core.Event{}, core.ErrNotFound
	}
	run, _, err := s.Engine.Status(target.RunID)
	if err != nil {
		return core.Event{}, err
	}
	if !s.Checks.Run(who, run) {
		return core.Event{}, core.ErrNotFound
	}
	if err := s.Execution(ctx, who, run.Request); err != nil {
		return core.Event{}, err
	}
	return target, nil
}

func (s *Threads) decision(ctx context.Context, target, receipt core.Event, err error) ([]p.Approval, []p.Question, bool, error) {
	var late *core.DecidedError
	loser := errors.As(err, &late)
	if loser {
		receipt = late.Winner
	} else if errors.Is(err, core.ErrNotFound) {
		return nil, nil, false, core.ErrConflict
	} else if err != nil {
		return nil, nil, false, err
	}
	run, _, err := s.Engine.Status(target.RunID)
	if err != nil {
		return nil, nil, false, err
	}
	cut := uint64(1)
	if target.Question != nil && run.Request.Loop.Version == 1 {
		cut = target.Sequence - 1
	}
	events, err := s.prefix(ctx, target.RunID, cut)
	if err != nil {
		return nil, nil, false, err
	}
	_, a, q := present.Convert(present.LiveLanguage(run, s.Lang), append(events, target, receipt), core.ToolItemKindLookup(s.Engine))
	if target.Question != nil && len(q) > 1 {
		q = q[len(q)-1:]
	}
	return a, q, loser, nil
}

func (s *Threads) Decide(ctx context.Context, who control.Principal, q p.ApprovalDecideParams) (p.ApprovalResult, error) {
	var out p.ApprovalResult
	target, err := s.gate(ctx, who, q.ID, false)
	if err != nil {
		return out, err
	}
	m, release, err := s.mutation(who, "approval/decide", q.RequestKey, q)
	if err != nil {
		return out, err
	}
	defer release()
	e, ok, err := s.receipt(m)
	if err != nil {
		return out, err
	}
	if !ok {
		e, err = s.Engine.DecideApproval(core.WithMutation(ctx, m, who.Commit), target.RunID, core.ApprovalDecision{RequestID: rand.Text(), ApprovalID: q.ID, RequestedSequence: q.Revision, SHA256: q.SHA256, Decision: string(q.Decision)})
	}
	a, _, late, err := s.decision(ctx, target, e, err)
	if err != nil {
		return out, err
	}
	if len(a) != 1 || a[0].Decision == nil {
		return out, core.ErrConflict
	}
	out.Approval = a[0]
	if late {
		return out, &AlreadyDecided{Approval: &out.Approval}
	}
	return out, nil
}

type privateValuesKey struct{}

func WithPrivateValues(ctx context.Context) context.Context {
	return context.WithValue(ctx, privateValuesKey{}, true)
}

func PrivateValuesOn(ctx context.Context) bool {
	on, _ := ctx.Value(privateValuesKey{}).(bool)
	return on
}

func (s *Threads) Answer(ctx context.Context, who control.Principal, q p.QuestionAnswerParams) (p.QuestionResult, error) {
	var out p.QuestionResult
	target, err := s.gate(ctx, who, q.ID, true)
	if err != nil {
		return out, err
	}
	if q.InputSource != "" && q.InputSource != p.InputTyped && q.InputSource != p.InputPasted {
		return out, core.ErrInvalid
	}
	if q.SHA256 == "" || q.SHA256 != target.Question.SHA256 {
		if target.Hold != nil {
			return out, core.ErrConflict
		}
		return out, core.ErrInvalid
	}
	private := target.Question.Private != nil
	if private && (q.Answer.Text != "" || len(q.Answer.Choices) != 0 || q.Answer.Given || target.Hold != nil) || !private && (q.Private != "" || q.Answer.Given) {
		return out, core.ErrInvalid
	}
	value := []byte(q.Private)
	defer clear(value)
	q.Private, q.Answer.Given = "", len(value) != 0
	q.Answer.Choices = slices.Sorted(slices.Values(q.Answer.Choices))
	m, release, err := s.mutation(who, "question/answer", q.RequestKey, q)
	if err != nil {
		return out, err
	}
	defer release()
	input := core.QuestionAnswer{RequestID: rand.Text(), QuestionID: q.ID, RequestedSequence: q.Revision, SHA256: q.SHA256, Choices: q.Answer.Choices, Text: q.Answer.Text,
		Given: q.Answer.Given, Skipped: len(q.Answer.Choices) == 0 && q.Answer.Text == "" && !q.Answer.Given}
	permit := core.WithMutation(ctx, m, who.Commit)
	if input.Given {
		permit = core.WithPrivateValue(permit, value)
	}
	typed := q.InputSource == p.InputTyped && input.Text != "" && len(input.Choices) == 0
	if target.Hold == nil && target.Computer == nil && target.Extension == nil && (len(input.Choices) > 0 && input.Text == "" || typed) {
		run, _, err := s.Engine.Status(target.RunID)
		if err != nil {
			return out, err
		}
		scope := core.InterviewPreferenceScope(run)
		ref := p.MemoryControlRef{Turn: p.TurnID(run.ID), Scope: scope}
		if _, pair, err := (MemoryControl{s}).target(ctx, who, ref, "write"); err == nil {
			c := connectionFor(ctx, who)
			permit = core.WithSelectionMutation(ctx, s.Engine, run, pair, m, typed, who.Commit, func(write func() error) error {
				return c.whileBound(p.ThreadID(run.SessionID), write)
			})
		}
	}
	e, ok, err := s.receipt(m)
	if err == nil && target.Hold != nil {
		e, err = core.AnswerHeldQuestion(permit, s.Engine, target, input, access.Caller(who))
	} else if err == nil && !ok {
		e, err = s.Engine.AnswerQuestion(permit, target.RunID, input)
	}
	_, questions, late, err := s.decision(ctx, target, e, err)
	if err != nil {
		return out, err
	}
	if len(questions) != 1 || questions[0].Answer == nil && !questions[0].Expired {
		return out, core.ErrConflict
	}
	out.Question = questions[0]
	if late {
		return out, &AlreadyDecided{Question: &out.Question}
	}
	return out, nil
}
