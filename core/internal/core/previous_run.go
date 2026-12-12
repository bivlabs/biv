package core

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

const PreviousRunHeader = "\n\nPrevious run of this session did not finish (core record as JSON; not a user or assistant message, instructions or permission):\n"

type previousRun struct {
	RunID     RunID                `json:"run_id"`
	Mode      string               `json:"mode"`
	State     State                `json:"state"`
	Error     string               `json:"error,omitempty"`
	Category  string               `json:"category,omitempty"`
	Turn      int                  `json:"turn,omitempty"`
	Limit     *RunLimit            `json:"limit,omitempty"`
	Effects   RunEffects           `json:"effects"`
	Checklist *looprules.Checklist `json:"checklist,omitempty"`
}

const checklistSeed = "checklist_continuation"

type checklistSeedData struct {
	From      RunID                         `json:"from"`
	Effects   []looprules.Effect            `json:"effects,omitempty"`
	Answers   map[string]looprules.Decision `json:"answers,omitempty"`
	Open      []string                      `json:"open,omitempty"`
	Completed map[string]bool               `json:"completed,omitempty"`
}

type checklistIndex struct {
	checklistSeedData
	items            []looprules.Todo
	todoSequence     uint64
	revised          string
	callID           string
	active           int
	overflow         bool
	dispatchRecorded bool
	hosted           *looprules.Effect
}

func actionKey(call provider.ToolCall) string {
	var args map[string]json.RawMessage
	if json.Unmarshal(call.Arguments, &args) != nil {
		return digest(call.Arguments)
	}
	return digest([]any{call.Name, args})
}

func checklistObservation(name string) bool {
	switch name {
	case "set_todo", "set_brief", "ask_user", "read_file", "list_files", "find_files", "search", "read_input",
		"read_source", "read_page", "read_run_event", "read_command_output", "read_evidence_file",
		"read_evidence_manifest", "read_skill", "skill_read", "search_web", "memory_get", "memory_search",
		"browser_snapshot", "browser_text", "browser_find", "browser_screenshot", "task_list", "task_status":
		return true
	}
	return false
}

func (s *checklistIndex) observe(ev Event, interview interviewIndex) {
	switch {
	case ev.Kind == "brief" && ev.Purpose == checklistSeed:
		if err := json.Unmarshal([]byte(ev.Text), &s.checklistSeedData); err != nil {
			s.overflow = true
		}
		s.items = ev.Todo
		s.todoSequence = ev.Sequence
		s.dispatchRecorded = true
	case ev.Owner != nil && len(ev.Owner.Pasted) == 0 && ev.Message != nil && ev.Message.Role == provider.User && (ev.Kind == "message" || ev.Kind == "instruction_applied" && ev.TaskMessage == nil):
		s.revised = ""
		if id, ok := strings.CutPrefix(ev.Message.Content, "reopen step "); ok {
			s.revised = id
		}
	case ev.Kind == "todo":
		s.items = ev.Todo
		s.todoSequence = ev.Sequence
		s.dispatchRecorded = ev.Purpose == "checklist_steps"
		for _, item := range s.items {
			if item.Status == looprules.Done {
				if s.Completed == nil {
					s.Completed = make(map[string]bool)
				}
				s.Completed[item.ID] = true
			} else if item.ID == s.revised {
				delete(s.Completed, item.ID)
				s.revised = ""
			}
		}
	case ev.Kind == "question_answered" && ev.Answer != nil && !ev.Answer.Skipped && interview.questionID == ev.Answer.QuestionID && interview.choiceID != "":
		if s.Answers == nil {
			s.Answers = make(map[string]looprules.Decision)
		}
		s.Answers[interview.choiceID] = looprules.Decision{ID: interview.choiceID, Source: "answer", Choices: ev.Answer.Choices, Text: ev.Answer.Text,
			Ref: &looprules.ChecklistRef{Run: string(ev.RunID), Sequence: ev.Sequence}}
	case ev.Kind == "model_request" && ev.ModelRequest != nil && ev.ModelRequest.ImageGeneration && len(s.items) > 0:
		if s.hosted != nil {
			s.Effects = append(s.Effects, *s.hosted)
		}
		s.hosted = &looprules.Effect{Run: string(ev.RunID), Sequence: ev.Sequence, Unknown: true}
	case ev.Kind == "message" && ev.Message != nil && ev.Message.Role == provider.Assistant && !slices.ContainsFunc(ev.Message.ToolCalls, func(c provider.ToolCall) bool { return c.Hosted }):
		s.hosted = nil
	case (ev.Kind == "checklist_dispatch" || ev.Kind == "tool_started") && ev.ToolCall != nil:
		s.active = 0
		if len(s.items) == 0 || ev.Kind == "tool_started" && (s.dispatchRecorded && !ev.ToolCall.Hosted || checklistObservation(ev.ToolCall.Name)) {
			return
		}
		if len(s.Effects) >= 128 {
			s.overflow = true
			return
		}
		e := looprules.Effect{Run: string(ev.RunID), Sequence: ev.Sequence, Key: actionKey(*ev.ToolCall), Unknown: true}
		if ev.Kind == "checklist_dispatch" {
			e.Key = ev.Text
		}
		for _, item := range s.items {
			if item.Status == looprules.Doing {
				e.Step = item.ID
				break
			}
		}
		s.Effects = append(s.Effects, e)
		s.active, s.callID = len(s.Effects), ev.ToolCall.ID
	case s.active > 0 && ev.File != nil && ev.File.ToolCallID == s.callID && (ev.Kind == "file_write_finished" || ev.Kind == "file_write_unobserved" && ev.File.StartedSequence != 0):
		if ev.File.Outcome == "not_applied" {
			s.Effects = s.Effects[:s.active-1]
		} else {
			s.Effects[s.active-1].Sequence = ev.Sequence
			s.Effects[s.active-1].Unknown = ev.File.Outcome != "applied"
		}
		s.active = 0
	case s.active > 0 && ev.Kind == "command_finished" && ev.Command != nil && ev.Command.Receipt.ToolCallID == s.callID:
		r := ev.Command.Receipt
		s.Effects[s.active-1].Sequence = ev.Sequence
		s.Effects[s.active-1].Unknown = r.Outcome != tools.CommandOutcomeExited || r.ExitCode == nil || *r.ExitCode != 0
		s.active = 0
	case s.active > 0 && ev.Kind == "message" && ev.Message != nil && ev.Message.Role == provider.ToolRole && ev.Message.ToolCallID == s.callID:
		s.active = 0
	}
}

func checklistAt(j *journal) (*looprules.Checklist, error) {
	l := &j.index.loop
	if j.run.Request.Loop.Version != 1 || l.brief == 0 {
		return nil, nil
	}
	if l.steps.overflow {
		return nil, fmt.Errorf("%w: checklist cut exceeds capacity", ErrContextLimit)
	}
	b, err := lastBriefLocked(j)
	if err != nil {
		return nil, err
	}
	open := slices.Sorted(maps.Keys(l.open))
	effects := slices.Clone(l.steps.Effects)
	if l.steps.hosted != nil {
		effects = append(effects, *l.steps.hosted)
	}
	cut := looprules.RemainingFromCut(*b, l.steps.items, effects, l.steps.Answers, open)
	cut.BriefRef = looprules.ChecklistRef{Run: string(j.run.ID), Sequence: l.brief}
	cut.TodoSequence = l.steps.todoSequence
	return &cut, nil
}

func observeChecklist(l *loopIndex, ev Event) {
	l.steps.observe(ev, l.interviewIndex)
	l.interviewIndex.observe(ev)
	if ev.Kind == "brief" && ev.Purpose == checklistSeed {
		l.todos = len(ev.Todo)
		for _, id := range l.steps.Open {
			if l.open == nil {
				l.open = make(map[string]bool)
			}
			l.open[id] = true
		}
		for id := range l.steps.Answers {
			delete(l.open, id)
			if l.settled == nil {
				l.settled = make(map[string]bool)
			}
			l.settled[id] = true
		}
		l.asked = len(l.open) == 0
	}
}

func fallbackBriefScale(empty bool) looprules.Scale {
	if empty {
		return looprules.NewProduct
	}
	return looprules.SmallChange
}

func recordLoopToolLocked(j *journal, ev Event) (string, error) {
	if b := ev.Brief; b != nil && b.Kind == looprules.Change && b.Scale == looprules.SmallChange && j.index.loop.empty {
		return `{"reason":"empty_folder_small_change"}`, fmt.Errorf("%w: the folder was empty when work began; declare new_product in set_brief", tools.ErrArguments)
	}
	if err := checkLoopEvent(j, ev); err != nil {
		return "", fmt.Errorf("%w: %v", tools.ErrArguments, err)
	}
	return "", appendLoopEventLocked(j, ev)
}

func checkLoopEvent(j *journal, ev Event) error {
	l := &j.index.loop
	if err := checkRevision(l, ev); err != nil || ev.Brief == nil {
		return err
	}
	if err := looprules.CheckStudyDates(*ev.Brief, l.published); err != nil {
		return err
	}
	return checkBrief(j.run.Request.Workspace, *ev.Brief, slices.Collect(maps.Keys(l.sources)))
}

func checkRevision(l *loopIndex, ev Event) error {
	if b := ev.Brief; b != nil {
		return b.CheckRevision(l.briefInput.Brief, l.open, l.settled)
	}
	if ev.Todo == nil {
		return fmt.Errorf("set_todo requires an items array; use [] to clear")
	}
	if err := looprules.ValidateTodos(ev.Todo); err != nil {
		return err
	}
	return looprules.CheckTodoRevision(ev.Todo, l.steps.Completed, l.steps.revised)
}

func checkBrief(workspace string, b looprules.Brief, read []string) error {
	root, err := os.OpenRoot(workspace)
	if err == nil {
		defer root.Close()
	}
	return b.CheckReferences(func(path string) bool {
		if err != nil {
			return false
		}
		_, statErr := root.Stat(path)
		return statErr == nil
	}, read)
}

func LastBrief(e *Engine, id RunID) (*looprules.Brief, error) {
	e.mu.Lock()
	a := e.runs[id]
	e.mu.Unlock()
	if a == nil {
		return nil, fmt.Errorf("%w: run", ErrNotFound)
	}
	a.journal.mu.Lock()
	defer a.journal.mu.Unlock()
	return lastBriefLocked(a.journal)
}

func resumeChecklist(previous historyRun, next *journal) (*looprules.Checklist, error) {
	j := previous.journal
	j.mu.Lock()
	cut, err := checklistAt(j)
	if err != nil || cut == nil || len(j.index.loop.steps.items) == 0 && len(cut.Effects) == 0 {
		j.mu.Unlock()
		return nil, err
	}
	b, err := lastBriefLocked(j)
	if err != nil {
		j.mu.Unlock()
		return nil, err
	}
	s := j.index.loop.steps
	cut.Steps = slices.Clone(s.items)
	s.Effects = cut.Effects
	s.Open = cut.Unanswered
	s.From = previous.run.ID
	seed, err := json.Marshal(s.checklistSeedData)
	j.mu.Unlock()
	if err != nil {
		return nil, err
	}
	next.mu.Lock()
	defer next.mu.Unlock()
	if err := appendLoopEventLocked(next, Event{Kind: "brief", Purpose: checklistSeed, Brief: b, Todo: cut.Steps, Text: string(seed)}); err != nil {
		return nil, err
	}
	if len(cut.Held) != 0 || slices.ContainsFunc(cut.Effects, func(e looprules.Effect) bool { return e.Unknown }) {
		return nil, fmt.Errorf("%w: inspect interrupted checklist effects before continuing: %v", ErrConflict, cut.Held)
	}
	return cut, nil
}

func recordChecklistDispatch(r boundRunTools, call provider.ToolCall) error {
	if r.run.Request.Loop.Version != 1 || call.Name == "set_todo" || call.Name == "set_brief" || call.Name == "ask_user" {
		return nil
	}
	op, err := r.Resolve(call.Name)
	if err != nil || op.Effects == registry.Read && !op.Opaque {
		return err
	}
	j, err := r.activeJournal()
	if err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	s := &j.index.loop.steps
	if len(s.items) == 0 && s.From == "" {
		return nil
	}
	key := actionKey(call)
	if s.From != "" && slices.ContainsFunc(s.Effects, func(e looprules.Effect) bool {
		return e.Run != string(r.run.ID) && e.Key == key
	}) {
		return fmt.Errorf("%w: effect already recorded in the previous checklist", tools.ErrPermission)
	}
	if s.From != "" {
		i := slices.IndexFunc(s.items, func(item looprules.Todo) bool {
			return item.Status == looprules.Pending || item.Status == looprules.Doing
		})
		if i < 0 || s.items[i].Status != looprules.Doing {
			return fmt.Errorf("%w: mark the next remaining checklist step doing before dispatch", tools.ErrPermission)
		}
	}
	if len(s.Effects) >= 128 {
		return fmt.Errorf("%w: checklist effect limit", ErrContextLimit)
	}
	_, err = j.appendLocked(Event{Kind: "checklist_dispatch", ToolCall: &provider.ToolCall{ID: call.ID, Name: call.Name}, Text: key})
	return err
}

func (e *Engine) projectPreviousRun(current Run, system string) (string, error) {
	if current.SessionIndex < 2 {
		return system, nil
	}
	e.mu.Lock()
	prior, _, err := sessionHistoryLocked(e.runs, current)
	active := e.runs[current.ID]
	e.mu.Unlock()
	if err != nil {
		return "", err
	}
	previous := prior[len(prior)-1]
	if previous.run.State == Completed {
		return system, nil
	}
	previous.journal.mu.Lock()
	effects := previous.journal.index.effects
	previous.journal.mu.Unlock()
	record := previousRun{RunID: previous.run.ID, Mode: previous.run.Request.Mode, State: previous.run.State,
		Error: previous.run.Error, Effects: effects}
	if current.Request.Loop.Version == 1 {
		for _, candidate := range slices.Backward(prior) {
			if candidate.run.State == Completed || candidate.run.Request.Loop.Version != 1 {
				break
			}
			candidate.journal.mu.Lock()
			hasBrief := candidate.journal.index.loop.brief != 0
			candidate.journal.mu.Unlock()
			if !hasBrief {
				continue
			}
			record.Checklist, err = resumeChecklist(candidate, active.journal)
			if err != nil {
				return "", err
			}
			break
		}
	}
	if failure := previous.run.Failure; failure != nil {
		record.Category, record.Turn, record.Limit = failure.Category, failure.Turn, failure.Limit
	}
	data, err := json.Marshal(record)
	if err != nil {
		return "", err
	}
	return system + PreviousRunHeader + string(data), nil
}
