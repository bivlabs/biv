package core

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/agent"
	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/provider"
)

func uncertainLoopEffects(e *Engine, root RunID) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, active := range e.runs {
		j := active.journal
		j.mu.Lock()
		s := &j.index.loop.steps
		uncertain := taskRoot(j.run) == root && (j.index.recovery.unknown() || s.overflow ||
			slices.ContainsFunc(s.Effects, func(e looprules.Effect) bool { return e.Unknown }))
		j.mu.Unlock()
		if uncertain {
			return true
		}
	}
	return false
}

type StopProgress struct {
	Cut      string     `json:"cut"`
	Sequence uint64     `json:"sequence,omitempty"`
	Done     []string   `json:"completed_steps"`
	Checks   []CheckRef `json:"checks"`
	Rounds   int        `json:"rounds_used"`
}

type stopIndex struct {
	rounds      int
	page        RenderedPage
	checks      []CheckRef
	pending     map[string]bool
	unconfirmed bool
	checkCall   provider.ToolCall
	effectCall  string
	lastEffect  uint64
}

func (s *stopIndex) unknown() bool {
	return s.unconfirmed || len(s.pending) != 0 || s.effectCall != ""
}

func (s *stopIndex) observe(ev Event) {
	if d := ev.RoundDebit; d != nil {
		s.rounds = d.Used
	}
	checked := s.page.Observe(ev)
	if ev.Kind == "tool_started" && ev.ToolCall != nil && !checklistObservation(ev.ToolCall.Name) {
		s.effectCall = ev.ToolCall.ID
	}
	if ev.Message != nil && ev.Message.Role == provider.ToolRole && s.effectCall != "" && ev.Message.ToolCallID == s.effectCall {
		s.effectCall = ""
		s.lastEffect = ev.Sequence
		s.unconfirmed = s.unconfirmed || ev.Message.IsError
	}
	switch {
	case ev.Kind == "tool_started" && ev.ToolCall != nil && ev.ToolCall.Name == "run_command":
		s.checkCall = *ev.ToolCall
	case ev.Kind == "message" && ev.Message != nil && s.checkCall.ID != "" && s.checkCall.ID == ev.Message.ToolCallID:
		a := agent.NewCompletionEvidence()
		a.Observe("tool_started", false, nil, &s.checkCall)
		checked = a.Observe("message", false, ev.Message, nil)
		s.checkCall = provider.ToolCall{}
	case ev.Kind == "command_finished" && ev.Command != nil:
		r := ev.Command.Receipt
		checked = commandPassed(r) && IsCheckCommand(r.Argv)
		s.checkCall = provider.ToolCall{}
		if s.effectCall == r.ToolCallID {
			s.effectCall = ""
			s.lastEffect = ev.Sequence
		}
		delete(s.pending, r.ToolCallID)
		s.unconfirmed = s.unconfirmed || r.Outcome != "exited" || r.ExitCode == nil || *r.ExitCode != 0
	case ev.Kind == "command_started" && ev.Command != nil:
		s.start(ev.Command.Receipt.ToolCallID)
	case ev.File != nil && (ev.Kind == "file_write_started" || ev.Kind == "file_write_unobserved" && ev.File.StartedSequence == 0):
		s.start(ev.File.ToolCallID)
	case ev.File != nil && ev.File.StartedSequence != 0:
		delete(s.pending, ev.File.ToolCallID)
		if s.effectCall == ev.File.ToolCallID {
			s.effectCall = ""
		}
		s.unconfirmed = s.unconfirmed || ev.File.Outcome == "unknown"
		if ev.File.Outcome == "applied" {
			s.lastEffect = ev.Sequence
		}
	case ev.Recovery != nil && ev.Recovery.Impact == turnpolicy.Uncertain:
		s.unconfirmed = true
	}
	if checked {
		s.checks = append(s.checks, CheckRef{ev.RunID, ev.Sequence})
	}
}

func (s *stopIndex) start(id string) {
	if s.pending == nil {
		s.pending = make(map[string]bool)
	}
	s.pending[id] = true
}

func treeStopProgress(e *Engine, run Run) *StopProgress {
	if run.Request.Loop.Version != 1 || run.ParentRunID != "" {
		return nil
	}
	p := &StopProgress{Cut: "unknown", Done: []string{}, Checks: []CheckRef{}}
	safe := true
	e.mu.Lock()
	defer e.mu.Unlock()
	root := e.runs[run.ID].journal
	root.mu.Lock()
	adopted := maps.Clone(root.index.adopted)
	root.mu.Unlock()
	for _, active := range e.runs {
		j := active.journal
		j.mu.Lock()
		if taskRoot(j.run) == run.ID {
			index := &j.index.recovery
			p.Checks = append(p.Checks, index.checks...)
			safe = safe && !index.unknown() && j.index.heldCall == "" && j.index.loop.steps.hosted == nil && j.index.loop.steps.active == 0
			if j.run.ID == run.ID {
				p.Rounds = index.rounds
				cut, err := checklistAt(j)
				if err == nil && cut != nil {
					p.Done = append(p.Done, cut.Done...)
					p.Sequence = cut.TodoSequence
					safe = safe && len(cut.Held) == 0 && !slices.ContainsFunc(cut.Effects, func(e looprules.Effect) bool { return e.Unknown })
				} else if err != nil {
					safe = false
				}
				if n := len(index.checks); n > 0 {
					p.Sequence = max(p.Sequence, index.checks[n-1].Sequence)
				}
				safe = safe && p.Sequence >= index.lastEffect
			} else if (j.run.State == Running || j.run.State == Interrupted || index.lastEffect > adopted[j.run.ID]) && (j.run.Request.AllowWrite || j.run.Request.AllowExec || j.run.Request.AllowMemoryWrite) {
				safe = false
			}
		}
		j.mu.Unlock()
	}
	slices.SortFunc(p.Checks, func(a, b CheckRef) int {
		return cmp.Or(cmp.Compare(a.RunID, b.RunID), cmp.Compare(a.Sequence, b.Sequence))
	})
	if safe && p.Sequence != 0 {
		p.Cut = "confirmed"
	} else {
		p.Sequence = 0
	}
	return p
}

type RunFailure struct {
	Category      string                  `json:"category"`
	Action        string                  `json:"action,omitempty"`
	Turn          int                     `json:"turn,omitempty"`
	Attempt       int                     `json:"attempt,omitempty"`
	Status        int                     `json:"http_status,omitempty"`
	Effects       RunEffects              `json:"effects"`
	RetrySafe     bool                    `json:"retry_safe"`
	Transient     bool                    `json:"transient"`
	Limit         *RunLimit               `json:"limit,omitempty"`
	RetryAfterMS  int64                   `json:"retry_after_ms,omitempty"`
	Reason        string                  `json:"reason,omitempty"`
	ResetAt       *time.Time              `json:"reset_at,omitempty"`
	FailureReason string                  `json:"failure_reason,omitempty"`
	FailureAction string                  `json:"failure_action,omitempty"`
	Outcome       string                  `json:"outcome,omitempty"`
	Impact        turnpolicy.Impact       `json:"impact,omitempty"`
	NextChoices   []turnpolicy.NextChoice `json:"next_choices,omitempty"`
}

type RunEffects struct {
	Writes   int `json:"writes"`
	Commands int `json:"commands"`
	Tasks    int `json:"tasks"`
}

type RunLimit struct {
	Name  string `json:"name"`
	Value int64  `json:"value"`
}

func (effects *RunEffects) count(tool string) {
	switch tool {
	case "write_file", "edit_file", "append_file":
		effects.Writes++
	case "run_command", "process_start":
		effects.Commands++
	case "task_spawn", "task_team", "task_graph":
		effects.Tasks++
	}
}

type turnFailure struct {
	decision  RecoveryDecision
	maxTokens int
	err       error
}

func stoppedByPlan(err error) bool {
	var f *turnFailure
	return errors.As(err, &f) && f.decision.FailureReason == "plan_window_used"
}

func (f *turnFailure) Error() string { return f.err.Error() }
func (f *turnFailure) Unwrap() error { return f.err }

func classifyRunEnd(ctx context.Context, e *Engine, j *journal, run *Run, err error) {
	b := budgetFrom(ctx)
	shared := b != nil && errors.Is(context.Cause(ctx), ErrTurnLimit)
	deadline := errors.Is(ctx.Err(), context.DeadlineExceeded)
	switch {
	case b != nil && run.Attendance == "unattended" && stoppedByPlan(context.Cause(ctx)):
		err = context.Cause(ctx)
		run.State, run.Error = Failed, err.Error()
	case shared:
		run.State, run.Error, err = Failed, ErrTurnLimit.Error(), ErrTurnLimit
	case errors.Is(ctx.Err(), context.Canceled):
		run.State, run.Error = Cancelled, "run cancelled"
	case deadline:
		run.State, run.Error = Failed, "run deadline exceeded"
	case err != nil:
		run.State, run.Error = Failed, err.Error()
	default:
		run.State = Completed
	}
	if run.State == Failed {
		turns := run.Request.MaxTurns
		if shared {
			turns = b.limit
		}
		run.Failure = j.runFailure(*run, err, deadline, b != nil, turns)
	}
	if run.State == Failed || run.State == Cancelled {
		run.Progress = treeStopProgress(e, *run)
	}
}

func (j *journal) runFailure(run Run, err error, deadline, loopTree bool, turns int) *RunFailure {
	j.mu.Lock()
	effects := j.index.effects
	imageStarted := j.index.imageStarted
	approvalDeadline := len(j.index.approvals) != 0 || j.index.approvalExpired
	j.mu.Unlock()
	classified := provider.Classify(err)
	failure := &RunFailure{Category: classified.Category, Status: classified.Status, Effects: effects,
		RetrySafe: effects == (RunEffects{}) && !imageStarted, Transient: classified.Retryable}
	if classified.HasDelay {
		failure.RetryAfterMS = classified.Delay.Milliseconds()
	}
	failure.Reason = classified.Code
	if !classified.ResetAt.IsZero() {
		failure.ResetAt = &classified.ResetAt
	}
	var stopped *turnFailure
	if errors.As(err, &stopped) {
		failure.Action, failure.Turn, failure.Attempt = stopped.decision.Action, stopped.decision.Turn, stopped.decision.Attempt
	}
	if stopped != nil && stopped.decision.FailureReason != "" {
		failure.FailureReason, failure.FailureAction = stopped.decision.FailureReason, stopped.decision.FailureAction
		failure.Outcome = stopped.decision.Outcome
		if stopped.decision.Impact == turnpolicy.Partial || stopped.decision.Impact == turnpolicy.Uncertain {
			failure.RetrySafe = false
		}
	} else if classified.Reason != "" {
		failure.FailureReason, failure.FailureAction, failure.Outcome = classified.Reason, "stop_owner", "stopped"
	}
	switch {
	case loopTree && run.Attendance == "unattended" && failure.FailureReason == "plan_window_used":
		failure.Outcome, failure.Transient = "limit", false
		if stopped != nil {
			failure.ResetAt = stopped.decision.ResetAt
		}
	case errors.Is(err, errAdmissionNoProgress):
		failure.Category, failure.Action, failure.Outcome = GoalStopNoProgress, "revise_request", "stopped"
		failure.RetrySafe, failure.Transient = false, false
		failure.FailureReason, failure.FailureAction = "", ""
	case deadline && loopTree && approvalDeadline:
		failure.Category, failure.Outcome = "approval_expired", "denied"
	case deadline:
		failure.Category = "deadline"
		failure.Limit = &RunLimit{Name: "timeout_seconds", Value: int64(run.Request.TimeoutSeconds())}
		if loopTree {
			failure.Outcome = "limit"
		}
	case errors.Is(err, ErrTurnLimit):
		failure.Category, failure.Turn = "turn_limit", turns
		failure.Limit = &RunLimit{Name: "max_turns", Value: int64(turns)}
		failure.FailureReason, failure.FailureAction, failure.Outcome = "", "", ""
		if loopTree {
			failure.Outcome = "limit"
		}
	case errors.Is(err, ErrContextLimit):
		failure.Category = "context_limit"
		failure.FailureReason, failure.FailureAction, failure.Outcome = "context_overflow", "stop_owner", "stopped"
	case errors.Is(err, ErrGoalBudget):
		failure.Category = "goal_budget"
		failure.FailureReason, failure.FailureAction, failure.Outcome = "", "", ""
	case failure.Category == "output_limit" && stopped != nil && stopped.maxTokens > 0:
		failure.Limit = &RunLimit{Name: "max_tokens", Value: int64(stopped.maxTokens)}
	case failure.Category == "unknown" && errors.Is(err, ErrInvalid):
		failure.Category, failure.FailureReason = "invalid_input", "bad_request"
	}
	if loopTree && failure.FailureReason != "" {
		if stopped != nil && stopped.decision.Impact != "" {
			failure.Impact, failure.NextChoices = stopped.decision.Impact, slices.Clone(stopped.decision.NextChoices)
		} else {
			failure.Impact, failure.NextChoices = turnpolicy.Recovery("stop", failure.FailureReason, failure.Transient, false, !failure.RetrySafe, false)
		}
	}
	return failure
}
