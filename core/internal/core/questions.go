package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

type QuestionOption = decisions.QuestionOption
type QuestionSpec = decisions.QuestionSpec
type QuestionRequest = decisions.QuestionRequest
type QuestionAnswer = decisions.QuestionAnswer

const BriefCheck = decisions.BriefCheck

type QuestionView struct {
	ID        string `json:"id"`
	RunID     RunID  `json:"run_id"`
	State     string `json:"state"`
	Requested Event  `json:"requested"`
	Answered  *Event `json:"answered,omitempty"`
}

func (e *Engine) Questions(id RunID) ([]QuestionView, error) {
	e.mu.Lock()
	active := e.runs[id]
	e.mu.Unlock()
	if active == nil {
		return nil, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	run := j.run
	list := make([]QuestionView, 0)
	indices := map[string]int{}
	for _, sequence := range j.index.selected["question"] {
		event, err := j.eventLocked(sequence)
		if err != nil {
			return nil, err
		}
		switch {
		case event.Kind == "question_requested" && event.Question != nil:
			state := "pending"
			if run.State != Running && !(event.Hold != nil && run.State == NeedsAnswer) {
				state = "expired"
			}
			indices[event.Question.ID] = len(list)
			list = append(list, QuestionView{ID: event.Question.ID, RunID: id, State: state, Requested: event})
		case event.Kind == "question_answered" && event.Answer != nil:
			if index, ok := indices[event.Answer.QuestionID]; ok {
				state := "answered"
				if event.Answer.Skipped {
					state = "skipped"
				}
				copy := event
				list[index].State, list[index].Answered = state, &copy
			}
		}
	}
	return list, nil
}

func (e *Engine) AnswerQuestion(ctx context.Context, id RunID, input QuestionAnswer) (Event, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	if err := input.Validate(); err != nil {
		return Event{}, err
	}
	input.Choices = append([]string(nil), input.Choices...)
	e.mu.Lock()
	active, found := e.runs[id]
	closed := e.closed
	e.mu.Unlock()
	if !found {
		return Event{}, ErrNotFound
	}
	if closed {
		return Event{}, ErrClosed
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.index.latest("hold", input.QuestionID) != 0 {
		return Event{}, ErrConflict
	}
	sequence := j.index.first("answer", input.RequestID)
	targetSequence := j.index.first("answer_target", input.QuestionID)
	if targetSequence != 0 && (sequence == 0 || targetSequence < sequence) {
		winner, err := j.eventLocked(targetSequence)
		if err != nil {
			return Event{}, err
		}
		return Event{}, &DecidedError{reason: "question already decided", Winner: winner}
	}
	if sequence != 0 {
		event, err := j.eventLocked(sequence)
		if err != nil {
			return Event{}, err
		}
		if !reflect.DeepEqual(*event.Answer, input) {
			return Event{}, fmt.Errorf("%w: answer ID reused with different input", ErrConflict)
		}
		return event, nil
	}
	if j.run.State != Running || active.ctx == nil || active.ctx.Err() != nil {
		if j.index.terminalSequence != 0 && j.index.first("question_request", input.QuestionID) == input.RequestedSequence {
			winner, err := j.eventLocked(j.index.terminalSequence)
			if err != nil {
				return Event{}, err
			}
			return Event{}, &DecidedError{reason: "question is no longer pending in a live run", Winner: winner}
		}
		return Event{}, fmt.Errorf("%w: question is no longer pending in a live run", ErrConflict)
	}
	if input.RequestedSequence > j.run.Sequence {
		return Event{}, ErrNotFound
	}
	request, err := j.eventLocked(input.RequestedSequence)
	if err != nil {
		return Event{}, err
	}
	if request.Kind != "question_requested" || request.Question == nil || request.Question.ID != input.QuestionID {
		return Event{}, ErrNotFound
	}
	if request.Question.SHA256 != input.SHA256 {
		return Event{}, fmt.Errorf("%w: answer digest differs from requested question", ErrConflict)
	}
	match := input.Matches
	if j.run.Request.Loop.Version == 1 && request.Question.ChoiceID != "" && request.Computer == nil && request.Extension == nil {
		match = input.MatchesInterview
	}
	if err := match(request.Question.Spec); err != nil {
		return Event{}, err
	}
	hand, err := privateAnswer(ctx, active, request.Question, input)
	if err != nil {
		return Event{}, err
	}
	answered, err := permitFrom(ctx).appendLocked(j, Event{Kind: "question_answered", Answer: &input})
	if err == nil {
		hand()
	}
	return answered, err
}

type questionHoldStore struct {
	j      *journal
	event  Event
	stored Event
}

func (s *questionHoldStore) Transact(ctx context.Context, id string, change func(decisions.HoldRecord) (*decisions.HoldRecord, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var old decisions.HoldRecord
	if seq := s.j.index.latest("hold", id); seq != 0 {
		last, err := s.j.eventLocked(seq)
		if err != nil {
			return err
		}
		old = *last.Hold
	}
	next, err := change(old)
	if err != nil || next == nil {
		return err
	}
	ev := s.event
	ev.Hold = next
	if next.Decision.Outcome == decisions.HoldExpired {
		run := s.j.run
		run.State = Interrupted
		ev = Event{Kind: "state", Run: &run, Hold: next}
	}
	s.stored, err = s.j.appendLocked(ev)
	return err
}

func openInterviewHold(ctx context.Context, j *journal, q QuestionRequest, call provider.ToolCall) error {
	if err := j.flushLocked(); err != nil {
		return err
	}
	run := j.run
	run.State = NeedsAnswer
	q.SHA256 = fmt.Sprintf("%x", sha256.Sum256(call.Arguments))
	store := questionHoldStore{j: j, event: Event{Kind: "question_requested", Run: &run, Question: &q}}
	h := decisions.Hold{HoldRef: decisions.HoldRef{ID: q.ID, Sequence: run.Sequence + 1, SHA256: q.SHA256},
		Kind: decisions.RequiredQuestion, Root: taskRoot(run), Thread: string(run.SessionID), CallID: call.ID,
		Deadline: *run.DeadlineAt, Cursor: run.Sequence, Pairing: run.Request.ClientID}
	if err := (decisions.HoldReducer{Store: &store}).Open(ctx, h); err != nil {
		return err
	}
	return nil
}

func waitForAnswerContinuation(ctx context.Context, j *journal, id string, after uint64) (string, error) {
	var result string
	for {
		_, batch, changed, err := j.batch(after)
		if err != nil {
			return "", err
		}
		for _, ev := range batch {
			after = ev.Sequence
			if ev.Hold != nil && ev.Hold.Hold.ID == id && ev.Hold.Result.ID != "" && ev.Message != nil {
				result = ev.Message.Content
			}
			if ev.Kind == "turn_continued" && ev.Text == id && result != "" {
				return result, nil
			}
			if ev.Kind == "stop_requested" || ev.Kind == "state" && ev.Run != nil && ev.Run.State != Running {
				return "", ErrConflict
			}
		}
		if len(batch) != 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-changed:
		}
	}
}

var ErrContinuationUnavailable = errors.New("no worker owns this continuation")

func ContinueAnswer(ctx context.Context, e *Engine, id RunID, subject string, expected Event) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.runs[id]
	if a == nil || e.closed || e.quarantinedRunLocked(id) {
		return false, ErrNotFound
	}
	j := a.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	h := expected.Hold
	if h == nil || h.Hold.Kind != decisions.RequiredQuestion || subject == "" || j.run.Request.ClientID != subject || h.Hold.Root != id ||
		h.Hold.Thread != string(j.run.SessionID) {
		return false, ErrConflict
	}
	if j.index.latest("continued", h.Hold.ID) != 0 || j.index.latest("hold", h.Hold.ID) != expected.Sequence {
		return false, nil
	}
	if j.run.State != AnswerReady || h.Hold.Pairing != subject || h.Decision.Outcome != decisions.HoldAnswered ||
		h.Result.ID == "" || expected.Message == nil || expected.Message.ToolCallID != h.Hold.CallID {
		return false, ErrConflict
	}
	p := permitFrom(ctx)
	switch {
	case a.ctx != nil && a.ctx.Err() != nil:
		return false, ErrContinuationUnavailable
	case p == nil:
		return false, ErrConflict
	case a.ctx == nil:
		err := p.commit(func() error { return endRestartedLocked(j, p.record) })
		return err == nil, err
	}
	err := p.commit(func() error {
		if !e.now().Before(h.Hold.Deadline) {
			return ErrConflict
		}
		run := j.run
		run.State = Running
		_, err := j.appendLocked(Event{Kind: "turn_continued", Text: h.Hold.ID, Run: &run, Mutation: &p.record})
		return err
	})
	return err == nil, err
}

func endRestartedLocked(j *journal, m MutationRecord) error {
	cut, err := checklistAt(j)
	uncertain := err != nil || cut != nil && (len(cut.Held) != 0 || slices.ContainsFunc(cut.Effects, func(e looprules.Effect) bool { return e.Unknown }))
	impact, next := turnpolicy.Recovery("stop", turnpolicy.Restarted, false, false, uncertain, cut != nil && len(cut.Remaining) != 0)
	run := j.run
	run.State = Cancelled
	run.Failure = &RunFailure{Category: turnpolicy.Restarted, Effects: j.index.effects, Impact: impact, NextChoices: next}
	_, err = j.appendLocked(Event{Kind: "state", Run: &run, Mutation: &m})
	return err
}

type confirmPurposeKey struct{}

func confirmPurpose(ctx context.Context) string {
	purpose, _ := ctx.Value(confirmPurposeKey{}).(string)
	return purpose
}

func confirmWork(ctx context.Context, r runTools, call provider.ToolCall, grant registry.Grant) error {
	if grant == registry.NoGrant && !lookupTool(call) || call.Name == "undo_changes" || r.run.ParentRunID != "" ||
		r.run.Request.unattended() || requiresOwnerPairing(r.run) && !runPaired(ctx, r.run) {
		return nil
	}
	j, err := r.activeJournal()
	if err != nil {
		return err
	}
	j.mu.Lock()
	l := &j.index.loop
	b := l.briefInput.Brief
	key := looprules.ConfirmKey(b)
	unasked := slices.ContainsFunc(slices.Collect(maps.Keys(l.open)), func(id string) bool { return !l.confirmAsked[id] })
	due := l.brief != 0 && l.offered && looprules.ConfirmsFirst(b) && !l.confirmed[key]
	full := j.index.questionCount >= decisions.MaxQuestions
	j.mu.Unlock()
	switch {
	case !due || unasked && grant == registry.NoGrant:
		return nil
	case unasked:
		return fmt.Errorf("%w: ask the open choices with ask_user first; then Biv shows the person what you understood, before the first change", tools.ErrPermission)
	}
	if earlier, err := confirmedEarlier(r.engine, r.run, key); err != nil {
		return err
	} else if earlier {
		return confirmRecord(j, key)
	}
	if full {
		return fmt.Errorf("%w: this turn has used all its questions, so Biv cannot show the person what you understood before the work starts. Nothing ran; tell the person, and the work can go on in their next turn", tools.ErrPermission)
	}
	spec, err := json.Marshal(confirmSpec(b))
	if err != nil {
		return err
	}
	out, err := r.askQuestion(context.WithValue(ctx, confirmPurposeKey{}, decisions.BriefCheck),
		provider.ToolCall{ID: call.ID, Name: "ask_user", Arguments: spec}, false)
	if err != nil {
		return err
	}
	var a QuestionAnswer
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		return err
	}
	if a.Skipped || a.Text != "" || !slices.Equal(a.Choices, []string{protocol.BriefConfirmChoice}) {
		return fmt.Errorf("%w: the person says this is not quite what they want: %q. Nothing ran. Record the corrected brief with set_brief; Biv shows it to them again before the work starts", tools.ErrPermission, a.Text)
	}
	return confirmRecord(j, key)
}

func confirmRecord(j *journal, key string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.run.State != Running {
		return ErrConflict
	}
	_, err := j.appendLocked(Event{Kind: "brief_confirmed", Text: key})
	return err
}

func confirmedEarlier(e *Engine, run Run, key string) (bool, error) {
	if run.SessionIndex < 2 {
		return false, nil
	}
	e.mu.Lock()
	prior, _, err := sessionHistoryLocked(e.runs, run)
	e.mu.Unlock()
	if err != nil {
		return false, err
	}
	for _, h := range prior {
		h.journal.mu.Lock()
		found := h.journal.index.loop.confirmed[key]
		h.journal.mu.Unlock()
		if found {
			return true, nil
		}
	}
	return false, nil
}

func confirmSpec(b looprules.Brief) QuestionSpec {
	lines := []string{"What I'll make: " + b.Goal, "Who it's for: " + b.ForWhom, "Done when: " + strings.Join(b.DoneWhen, " · ")}
	if len(b.Later) != 0 {
		lines = append(lines, "Left for later: "+strings.Join(b.Later, " · "))
	}
	if len(b.Assumptions) != 0 {
		lines = append(lines, "What I decided: "+strings.Join(b.Assumptions, " · "))
	}
	prompt := strings.Join(lines, "\n")
	if len(prompt) > 8192 {
		prompt = strings.ToValidUTF8(prompt[:8189], "") + "…"
	}
	return QuestionSpec{Title: "Did I get this right?", Prompt: prompt, Required: true,
		Options: []QuestionOption{{ID: protocol.BriefConfirmChoice, Label: "Yes, go ahead"}}}
}

func confirmAnswer(j *journal, questionID string) (bool, error) {
	sequence := j.index.first("question_request", questionID)
	if sequence == 0 {
		return false, nil
	}
	ev, err := j.eventLocked(sequence)
	return err == nil && ev.Question != nil && ev.Question.Purpose == decisions.BriefCheck, err
}

func HoldDeadlinePassed(e *Engine, h decisions.Hold) bool {
	return !e.now().Before(h.Deadline)
}

func AnswerHeldQuestion(ctx context.Context, e *Engine, target Event, a QuestionAnswer, registration string) (Event, error) {
	if err := a.Validate(); err != nil {
		return Event{}, err
	}
	if err := a.Matches(target.Question.Spec); err != nil {
		return Event{}, err
	}
	p := permitFrom(ctx)
	if p == nil || registration == "" {
		return Event{}, ErrConflict
	}
	e.mu.Lock()
	active := e.runs[target.RunID]
	closed := e.closed
	e.mu.Unlock()
	if active == nil || closed {
		return Event{}, ErrClosed
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	var receipt Event
	err := p.commit(func() error {
		store := questionHoldStore{j: j, event: Event{Kind: "question_answered", Answer: &a, Mutation: &p.record}}
		r := decisions.HoldReducer{Store: &store, Now: e.now}
		if j.run.State != NeedsAnswer && j.index.first("answer_target", a.QuestionID) == 0 {
			return ErrConflict
		}
		check := func(context.Context, decisions.Hold) (string, error) { return registration, nil }
		ref := decisions.HoldRef{ID: a.QuestionID, Sequence: a.RequestedSequence, SHA256: a.SHA256}
		content, err := json.Marshal(protocol.Answer{Choices: a.Choices, Text: a.Text})
		if err != nil {
			return err
		}
		d := decisions.HoldDecision{HoldRef: ref, Key: p.record.Key, Outcome: decisions.HoldAnswered, Content: string(content)}
		read, err := r.Decide(ctx, d, check)
		if err != nil {
			return err
		}
		if read.Replay {
			receipt, err = j.eventLocked(j.index.first("answer_target", a.QuestionID))
			return err
		}
		receipt = store.stored
		store.event = Event{Kind: "question_continuing"}
		intent, err := r.Begin(ctx, ref, check)
		if err != nil {
			return err
		}
		out, err := json.Marshal(a)
		if err != nil {
			return err
		}
		store.event = Event{Kind: "message", Message: &provider.Message{
			Role: provider.ToolRole, ToolCallID: target.Question.ToolCallID, Content: string(out)}}
		_, err = r.Recover(ctx, ref.ID, &decisions.HoldEffectReceipt{Intent: intent, ID: a.RequestID})
		return err
	})
	if errors.Is(err, decisions.ErrHoldConflict) {
		err = ErrConflict
	}
	return receipt, err
}
