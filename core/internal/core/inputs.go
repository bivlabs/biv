package core

import (
	"sort"
	"strings"
	"time"
)

type PastInput struct {
	Text      string    `json:"text"`
	Kind      string    `json:"kind"`
	Time      time.Time `json:"time"`
	Workspace string    `json:"workspace"`
	SessionID SessionID `json:"session_id"`
	RunID     RunID     `json:"run_id"`
}

const (
	DefaultPastInputs = 1000
	MaxPastInputs     = 10000
)

func (e *Engine) PastInputs(allowed func(Run) bool, limit int) ([]PastInput, error) {
	if limit <= 0 || limit > MaxPastInputs {
		limit = DefaultPastInputs
	}
	type source struct {
		run     Run
		journal *journal
	}
	e.mu.Lock()
	sources := make([]source, 0, len(e.runs))
	for _, active := range e.runs {
		if run, _ := active.journal.state(); run.ParentRunID == "" {
			sources = append(sources, source{run, active.journal})
		}
	}
	e.mu.Unlock()
	var inputs []PastInput
	for _, s := range sources {
		if !allowed(s.run) {
			continue
		}
		r := s.run.Request
		if text := strings.TrimSpace(r.Prompt); text != "" && r.SourceRunID == "" && r.Goal == nil && r.ReviewReference == nil {
			inputs = append(inputs, PastInput{text, "prompt", s.run.CreatedAt, r.Workspace, s.run.SessionID, s.run.ID})
		}
		steers, err := s.journal.typedInstructions()
		if err != nil {
			return nil, err
		}
		for _, event := range steers {
			if text := strings.TrimSpace(event.Instruction.Text); text != "" {
				inputs = append(inputs, PastInput{text, "steer", event.Time, r.Workspace, s.run.SessionID, s.run.ID})
			}
		}
	}
	sort.SliceStable(inputs, func(a, b int) bool { return inputs[a].Time.After(inputs[b].Time) })
	seen := make(map[string]bool)
	out := make([]PastInput, 0, min(limit, len(inputs)))
	for _, input := range inputs {
		if !seen[input.Text] && len(out) < limit {
			seen[input.Text] = true
			out = append(out, input)
		}
	}
	return out, nil
}

func (j *journal) typedInstructions() ([]Event, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var events []Event
	for _, sequences := range j.index.receipts["instruction"] {
		for _, sequence := range sequences {
			event, err := j.eventLocked(sequence)
			if err != nil {
				return nil, err
			}
			if event.Kind == "instruction_queued" && event.Instruction != nil && event.TaskMessage == nil {
				events = append(events, event)
			}
		}
	}
	return events, nil
}
