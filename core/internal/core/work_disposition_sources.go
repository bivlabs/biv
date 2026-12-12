package core

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (e *Engine) workEventsLocked(id RunID) ([]Event, error) {
	active := e.runs[id]
	if active == nil || e.quarantinedRunLocked(id) {
		return nil, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.index.outputRedacted {
		return nil, ErrConflict
	}
	events := []Event{}
	totalBytes := 0
	err := j.scanLocked(0, j.run.Sequence, func(event Event) error {
		raw, err := json.Marshal(event)
		if err != nil {
			return err
		}
		type knownEvent Event
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(new(knownEvent)); err != nil {
			return ErrConflict
		}
		totalBytes += len(raw)
		if len(events) >= maxRecoveryEvents || totalBytes > maxRecoveryBytes || event.Redaction != nil {
			return ErrConflict
		}
		events = append(events, event)
		return nil
	})
	return events, err
}

func (e *Engine) workResultSourcesLocked(run Run, candidate *provider.WorkDisposition, result *WorkDisposition) bool {
	if len(candidate.Decisions) == 0 && len(candidate.Evidence) == 0 {
		return true
	}
	ids := map[RunID]map[string]bool{run.ID: {}}
	owners := false
	for _, selector := range candidate.Decisions {
		if selector.Source == "owner_input" {
			owners = true
		} else {
			ids[run.ID][selector.ToolCallID] = true
		}
	}
	for _, selector := range candidate.Evidence {
		id := RunID(selector.RunID)
		if id == "" {
			id = run.ID
		}
		if ids[id] == nil {
			ids[id] = map[string]bool{}
		}
		ids[id][selector.ToolCallID] = true
	}
	events, err := e.workSelectedEventsLocked(run.ID, ids[run.ID], owners)
	if err != nil {
		return false
	}
	for _, selector := range candidate.Decisions {
		decision, ok := workDecisionSource(events, selector)
		if !ok {
			return false
		}
		result.Decisions = append(result.Decisions, decision)
	}
	for _, selector := range candidate.Evidence {
		id := RunID(selector.RunID)
		if id == "" {
			id = run.ID
		}
		selected := events
		if id != run.ID {
			active := e.runs[id]
			if active == nil || !e.descendantLocked(id, run.ID) {
				return false
			}
			child, _ := active.journal.state()
			if child.Request.Workspace != run.Request.Workspace || child.State == Running {
				return false
			}
			selected, err = e.workSelectedEventsLocked(id, ids[id], false)
			if err != nil {
				return false
			}
		}
		evidence, ok := workEvidenceSource(selected, selector.ToolCallID)
		if !ok {
			return false
		}
		result.Evidence = append(result.Evidence, evidence)
	}
	return true
}

func workDecisionSource(events []Event, selector provider.WorkDecision) (WorkDecisionRef, bool) {
	var found []WorkDecisionRef
	for _, event := range events {
		text, field := "", "text"
		result := WorkDecisionRef{Source: selector.Source, Field: field}
		switch selector.Source {
		case "owner_input":
			if selector.ToolCallID != "" || selector.ChoiceID != "" || event.Owner == nil || event.TaskMessage != nil ||
				event.Message == nil || event.Message.Role != provider.User ||
				event.Kind != "message" && event.Kind != "instruction_applied" {
				continue
			}
			text, result.Provenance = event.Message.Content, "owner_screen_declaration"
		case "question_answer":
			answer := event.Answer
			if event.Kind != "question_answered" || answer == nil || answer.Skipped ||
				answer.RequestedSequence == 0 || answer.RequestedSequence >= event.Sequence {
				continue
			}
			question, found := workEventAt(events, answer.RequestedSequence)
			if !found || question.Question == nil || question.Kind != "question_requested" ||
				question.Question.ToolCallID != selector.ToolCallID || answer.QuestionID != question.Question.ID ||
				answer.SHA256 != question.Question.SHA256 || answer.Matches(question.Question.Spec) != nil {
				continue
			}
			delivered := false
			for _, reply := range events {
				var returned QuestionAnswer
				if reply.Sequence > event.Sequence && reply.Message != nil && reply.Message.Role == provider.ToolRole &&
					reply.Message.ToolCallID == selector.ToolCallID && !reply.Message.IsError &&
					json.Unmarshal([]byte(reply.Message.Content), &returned) == nil &&
					returned.RequestID == answer.RequestID && returned.QuestionID == answer.QuestionID &&
					returned.Text == answer.Text && slices.Equal(returned.Choices, answer.Choices) {
					delivered = true
				}
			}
			if !delivered {
				continue
			}
			text = answer.Text
			if selector.ChoiceID != "" {
				if !slices.Contains(answer.Choices, selector.ChoiceID) {
					continue
				}
				field = "choice_label"
				for _, option := range question.Question.Spec.Options {
					if option.ID == selector.ChoiceID {
						text = option.Label
					}
				}
			}
			ref, err := workEventReference(question)
			if err != nil {
				return WorkDecisionRef{}, false
			}
			result.Question, result.ToolCallID, result.ChoiceID = &ref, selector.ToolCallID, selector.ChoiceID
			result.Provenance, result.Field = "controlling_caller", field
		default:
			return WorkDecisionRef{}, false
		}
		span, ok := workSpan(text, selector.Quote, 16384)
		if !ok {
			continue
		}
		if event.Owner != nil {
			quoted := false
			for _, pasted := range event.Owner.Pasted {
				quoted = quoted || span.Start < pasted.End && pasted.Start < span.End
			}
			if quoted {
				continue
			}
		}
		ref, err := workEventReference(event)
		if err != nil {
			return WorkDecisionRef{}, false
		}
		result.Ref, result.Text, result.Start, result.End = ref, span.Text, span.Start, span.End
		found = append(found, result)
	}
	if len(found) != 1 {
		return WorkDecisionRef{}, false
	}
	return found[0], true
}
