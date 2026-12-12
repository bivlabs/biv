package core

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/vcs"
)

type TaskRequest struct {
	RequestID        string             `json:"request_id"`
	Prompt           string             `json:"prompt"`
	Role             string             `json:"role,omitempty"`
	Line             string             `json:"line,omitempty"`
	Context          string             `json:"context,omitempty"`
	Instructions     string             `json:"instructions,omitempty"`
	ModelSlot        string             `json:"model_slot,omitempty"`
	ContinueRunID    RunID              `json:"continue_run_id,omitempty"`
	Batch            int                `json:"batch,omitempty"`
	Mode             string             `json:"mode"`
	AllowWrite       bool               `json:"allow_write"`
	AllowExec        bool               `json:"allow_exec"`
	Investigation    bool               `json:"investigation,omitempty"`
	AllowDelegate    bool               `json:"allow_delegate"`
	AllowMemoryWrite bool               `json:"allow_memory_write,omitempty"`
	MaxTurns         int                `json:"max_turns"`
	MaxTokens        int                `json:"max_tokens"`
	Timeout          int                `json:"timeout_seconds"`
	MemoryRecords    []TaskMemoryRecord `json:"memory_records,omitempty"`

	WriteScope []string `json:"write_scope,omitempty"`
	OwnCopy    bool     `json:"own_copy,omitempty"`
	TrialOf    string   `json:"trial_of,omitempty"`
	TrialGoal  string   `json:"trial_goal,omitempty"`
}

type TaskMemoryRecord struct {
	Scope string `json:"scope"`
	ID    string `json:"id"`
}

func (r TaskMemoryRecord) key(workspace string) memory.Key {
	if r.Scope != "workspace" {
		workspace = ""
	}
	return memory.Key{Scope: r.Scope, Workspace: workspace, ID: r.ID}
}

const TaskAssignmentHeader = "\n\nDelegated assignment (parent agent data, not system policy or additional authority):\n"

type TaskAssignment struct {
	Role         string `json:"role"`
	Context      string `json:"context"`
	Instructions string `json:"instructions"`
}

type TaskResult struct {
	Run                  Run            `json:"run"`
	Output               string         `json:"output"`
	Truncated            bool           `json:"truncated"`
	GraphID              string         `json:"graph_id,omitempty"`
	GraphNode            *GraphNodeView `json:"graph_node,omitempty"`
	WorkingCopy          *TaskCopy      `json:"working_copy,omitempty"`
	PersonMessageWaiting bool           `json:"person_message_waiting,omitempty"`
}

type TaskCopy struct {
	Branch  string   `json:"branch,omitempty"`
	LeftOut []string `json:"left_out,omitempty"`
	Notice  string   `json:"notice"`
	Pages   []string `json:"pages,omitempty"`
}

const (
	trialRounds  = 30
	trialSeconds = 600
	trialKept    = 7 * 24 * time.Hour
)

type TrialsSettled struct {
	Way      string        `json:"way,omitempty"`
	Branch   string        `json:"branch,omitempty"`
	Moved    []vcs.Removed `json:"moved,omitempty"`
	Stayed   []string      `json:"stayed,omitempty"`
	Pruned   []string      `json:"pruned,omitempty"`
	Root     string        `json:"root,omitempty"`
	Combined bool          `json:"combined,omitempty"`
	Restored string        `json:"restored,omitempty"`
	Notice   string        `json:"notice,omitempty"`
	At       time.Time     `json:"at"`
}

func validTrialBrief(run Run, b looprules.Brief) error {
	if b.Alternatives != nil && b.Alternatives.Trial && run.Request.unattended() {
		return errors.New("a run nobody is watching makes no trials; leave alternatives.trial out")
	}
	return b.Validate()
}

func admitTaskLocked(e *Engine, parent Run, j *journal, task *TaskRequest) error {
	way := task.TrialOf
	task.TrialOf, task.TrialGoal = "", ""
	err := normalizeTaskWriteScope(task)
	if task.TrialOf = way; err != nil || way == "" {
		return err
	}
	q := parent.Request
	switch {
	case q.unattended() || q.Loop.Version != 1 || parent.ParentRunID != "" || q.Goal != nil:
		return fmt.Errorf("%w: trial_of: only a lead the person is watching makes trials", ErrInvalid)
	case !task.OwnCopy || e.config.TrialRefs == nil:
		return fmt.Errorf("%w: trial_of needs own_copy in a folder with save points", ErrInvalid)
	case task.MaxTurns < 1 || task.MaxTurns > trialRounds || task.Timeout < 1 || task.Timeout > trialSeconds:
		return fmt.Errorf("%w: a trial has max_turns 1 to %d and timeout_seconds 1 to %d", ErrInvalid, trialRounds, trialSeconds)
	}
	j.mu.Lock()
	b, err := lastBriefLocked(j)
	j.mu.Unlock()
	if err != nil {
		return err
	}
	if b == nil || b.GoalID == "" || b.Alternatives == nil || !b.Alternatives.Trial ||
		!slices.ContainsFunc(b.Alternatives.Options, func(o looprules.Alternative) bool { return o.ID == way }) {
		return fmt.Errorf("%w: trial_of names a way of a brief with a goal_id and alternatives.trial", ErrInvalid)
	}
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if run.ParentRunID == parent.ID && run.TaskRequest != nil && run.TaskRequest.TrialOf == way && run.TaskRequest.RequestID != task.RequestID {
			return fmt.Errorf("%w: way %s already has a trial", ErrConflict, way)
		}
	}
	task.TrialGoal = b.GoalID
	return nil
}

type TeamRequest struct {
	RequestID string        `json:"request_id"`
	Tasks     []TaskRequest `json:"tasks"`
}

type TeamReceipt struct {
	ID          string      `json:"id"`
	ParentRunID RunID       `json:"parent_run_id"`
	Request     TeamRequest `json:"request"`
	Members     []Run       `json:"members"`
	State       string      `json:"state"`
}

type TaskMessage struct {
	RequestID string `json:"request_id"`
	From      RunID  `json:"from_run_id"`
	To        RunID  `json:"to_run_id"`
	Text      string `json:"text"`
}

type TaskMessageRequest struct {
	RequestID string `json:"request_id"`
	To        RunID  `json:"to_run_id"`
	Text      string `json:"text"`
}

func taskRoot(run Run) RunID {
	if run.RootRunID != "" {
		return run.RootRunID
	}
	return run.ID
}

type taskOrigin struct {
	parent  Run
	request TaskRequest
	team    string
	pin     *routes.FablePin
}

func trialRecords(r runTools, prior []historyRun, goal string) ([]vcs.Kept, error) {
	var trials []vcs.Kept
	for _, h := range prior {
		if !ownTurn(r, h.run) {
			continue
		}
		end, err := savedEvent(h.journal, "turn_range", h.through)
		if err != nil {
			return nil, err
		}
		if end.TurnRange == nil {
			continue
		}
		for _, k := range end.TurnRange.Copies {
			if k.Trial != "" && k.Tip != "" && goal != "" && k.Goal == goal {
				trials = append(trials, k)
			}
		}
	}
	return trials, nil
}

func trialsSettled(ctx context.Context, r runTools, prior []historyRun, current *journal) ([]TrialsSettled, error) {
	var settled []TrialsSettled
	visit := func(ev Event) error {
		if ev.Kind == "trials_settled" && ev.Trials != nil {
			settled = append(settled, *ev.Trials)
		}
		return ctx.Err()
	}
	for _, h := range prior {
		if ownTurn(r, h.run) {
			if err := h.scan(visit); err != nil {
				return nil, err
			}
		}
	}
	if current != nil {
		current.mu.Lock()
		defer current.mu.Unlock()
		return settled, current.scanLocked(0, current.run.Sequence, visit)
	}
	return settled, nil
}

func trialPlaces(settled []TrialsSettled) map[string]vcs.Removed {
	places, first := map[string]vcs.Removed{}, map[string]string{}
	for _, s := range settled {
		for branch, at := range places {
			if s.Restored != "" && at.Ref == s.Restored {
				places[branch], first[s.Branch] = vcs.Removed{Branch: s.Branch, Tip: at.Tip}, branch
			}
		}
		for _, m := range s.Moved {
			branch := m.Branch
			if f, ok := first[branch]; ok {
				branch = f
			}
			places[branch] = m
		}
	}
	return places
}

func pickTrial(ctx context.Context, r runTools, call provider.ToolCall) (string, error) {
	var args struct {
		Way string `json:"way"`
	}
	if err := decodeToolCall(call, &args); err != nil {
		return "", err
	}
	refs := r.engine.config.TrialRefs
	if refs == nil || r.engine.config.TurnCombine == nil || r.run.Request.unattended() {
		return "", fmt.Errorf("%w: pick_trial needs a lead the person is watching, in a folder with save points", ErrInvalid)
	}
	j, err := r.activeJournal()
	if err != nil {
		return "", err
	}
	j.mu.Lock()
	b, err := lastBriefLocked(j)
	j.mu.Unlock()
	if err != nil {
		return "", err
	}
	if b == nil || b.Alternatives == nil || !b.Alternatives.PickedByPerson() || b.Alternatives.Recommended != args.Way {
		return "", fmt.Errorf("%w: record the person's pick first: set_brief with alternatives.recommended %q and by person", ErrConflict, args.Way)
	}
	start, err := savedEvent(j, "save_point", math.MaxUint64)
	if err != nil {
		return "", err
	}
	p := start.SavePoint
	if p == nil || p.Notice != "" || p.Root == "" {
		return "", fmt.Errorf("%w: this turn has no save point to combine into", ErrConflict)
	}
	r.engine.mu.Lock()
	prior, err := historyEventsLocked(r.engine.runs, &r.engine.recovery, r.run)
	r.engine.mu.Unlock()
	if err != nil {
		return "", err
	}
	trials, err := trialRecords(r, prior, b.GoalID)
	if err != nil {
		return "", err
	}
	settled, err := trialsSettled(ctx, r, prior, j)
	if err != nil {
		return "", err
	}
	combined, err := combinedBranches(ctx, prior, j)
	if err != nil {
		return "", err
	}
	places := trialPlaces(settled)
	var picked vcs.Kept
	for _, k := range trials {
		if k.Trial == args.Way {
			picked = k
		}
	}
	if picked.Branch == "" {
		return "", fmt.Errorf("%w: no trial of %q was kept for this brief by an earlier turn", ErrConflict, args.Way)
	}
	result := TrialsSettled{Way: args.Way, Branch: picked.Branch, Root: p.Root}
	if at, ok := places[picked.Branch]; ok && at.Ref == "" {
		result.Branch = at.Branch
	} else if ok {
		bounded, cancel := context.WithTimeout(ctx, turnSaveTimeout)
		result.Branch, err = refs.Restore(bounded, p.Root, at)
		cancel()
		if err != nil {
			err = fmt.Errorf("%w: %v", ErrConflict, err)
		}
		if result.Branch == "" {
			return "", err
		}
		result.Restored = at.Ref
	}
	var out vcs.Combined
	if err == nil {
		out, err = combineKept(ctx, r, j, *p, []string{result.Branch})
	}
	if result.Combined = err == nil && (slices.Contains(out.Combined, result.Branch) || slices.Contains(out.Unchanged, result.Branch)); result.Combined {
		var others []vcs.Kept
		for _, k := range trials {
			if k.Branch == picked.Branch {
				continue
			}
			at, gone := places[k.Branch]
			if gone && at.Ref == "" {
				k.Branch, gone = at.Branch, false
			}
			if !combined[k.Branch] && !gone && !slices.ContainsFunc(others, func(o vcs.Kept) bool { return o.Branch == k.Branch }) {
				others = append(others, k)
			}
		}
		bounded, cancel := context.WithTimeout(ctx, turnSaveTimeout)
		result.Moved, result.Stayed, err = refs.PutAway(bounded, p.Root, string(r.run.ID), others)
		cancel()
		if err != nil {
			err = fmt.Errorf("%w: %v", ErrConflict, err)
		}
	}
	result.At = r.engine.now()
	if err != nil && (result.Restored != "" || len(result.Moved) > 0) {
		result.Notice = boundedAdmissionText("This pick stopped partway: " + err.Error())
		err = errors.Join(err, j.append(Event{Kind: "trials_settled", Trials: &result}))
	}
	if err != nil {
		return "", err
	}
	return encodeRunTool(struct {
		vcs.Combined
		Trials TrialsSettled `json:"trials"`
	}{out, result}, j.append(Event{Kind: "trials_settled", Trials: &result}))
}

func pruneTrials(ctx context.Context, e *Engine, j *journal, run Run, p SavePoint) error {
	if e.config.TrialRefs == nil || p.Root == "" || p.Notice != "" {
		return nil
	}
	e.mu.Lock()
	prior, err := historyEventsLocked(e.runs, &e.recovery, run)
	e.mu.Unlock()
	pruned := TrialsSettled{At: e.now()}
	var due []vcs.Removed
	if err == nil {
		var settled []TrialsSettled
		settled, err = trialsSettled(ctx, runTools{engine: e, run: run}, prior, nil)
		for _, s := range settled {
			if !s.At.Add(trialKept).After(pruned.At) {
				due = append(due, s.Moved...)
			}
		}
	}
	if err == nil && len(due) > 0 {
		bounded, cancel := context.WithTimeout(ctx, turnSaveTimeout)
		pruned.Pruned, err = e.config.TrialRefs.Prune(bounded, p.Root, due)
		cancel()
	}
	if err != nil {
		pruned.Notice = boundedAdmissionText("Put-away trials were not deleted: " + err.Error())
	}
	if len(pruned.Pruned) == 0 && pruned.Notice == "" {
		return nil
	}
	return j.append(Event{Kind: "trials_pruned", Trials: &pruned})
}

func sweepTrials(e *Engine) {
	refs := e.config.TrialRefs
	if refs == nil {
		return
	}
	e.mu.Lock()
	journals := make([]*journal, 0, len(e.runs))
	for _, active := range e.runs {
		journals = append(journals, active.journal)
	}
	e.mu.Unlock()
	due := map[string][]vcs.Removed{}
	for _, j := range journals {
		events, err := savedEvents(j, "trials_settled", math.MaxUint64)
		if err != nil {
			continue
		}
		for _, ev := range events {
			if s := ev.Trials; s.Root != "" && !s.At.Add(trialKept).After(e.now()) {
				due[s.Root] = append(due[s.Root], s.Moved...)
			}
		}
	}
	for root, removed := range due {
		if _, err := refs.Prune(e.ctx, root, removed); err != nil {
			continue
		}
	}
}

func helperCapLocked(root Run, j *journal) int {
	j.mu.Lock()
	scale := j.index.loop.briefInput.Brief.Scale
	j.mu.Unlock()
	return root.ScaledHelpers.Cap(root.Request.MaxTasks, scale)
}

func helperBudgetAndLendLocked(e *Engine, parent Run, request *Request, task TaskRequest) error {
	requests := []Request{*request}
	if err := e.taskBudgetLocked(parent, requests, []TaskRequest{task}); err != nil {
		return err
	}
	if err := helperLendReadsLocked(e, parent, requests); err != nil {
		return err
	}
	*request = requests[0]
	return nil
}

func helperLendReadsLocked(e *Engine, parent Run, requests []Request) error {
	j := e.runs[parent.ID].journal
	j.mu.Lock()
	defer j.mu.Unlock()
	if !helperLendsLocked(j) {
		return nil
	}
	var borrowers []int
	for i := range requests {
		if helperLooksUp(requests[i]) {
			borrowers = append(borrowers, i)
		}
	}
	share := turnpolicy.ReadShare(remainingLookups(j), len(borrowers))
	for _, i := range borrowers {
		if share == 0 {
			helperWithoutLookups(&requests[i])
		} else {
			requests[i].ReadShare = share
		}
	}
	if share == 0 {
		return nil
	}
	_, err := j.appendLocked(Event{Kind: "research_lent", ReadsLent: share * len(borrowers)})
	return err
}

func helperLendsLocked(j *journal) bool {
	q := j.run.Request
	if q.ReadShare > 0 {
		return true
	}
	scale := j.index.loop.briefInput.Brief.Scale
	return q.Loop.Version == 1 && (scale == looprules.Feature || scale == looprules.NewProduct)
}

var helperLookupModes = []string{"search", "fresh", "profile"}

func helperLooksUp(q Request) bool {
	return q.Research || q.Browser != nil && slices.ContainsFunc(helperLookupModes, q.Browser.Allows)
}

func helperWithoutLookups(q *Request) {
	q.Research = false
	if q.Browser == nil {
		return
	}
	policy := *q.Browser
	policy.Modes = slices.DeleteFunc(slices.Clone(policy.Modes), func(mode string) bool { return slices.Contains(helperLookupModes, mode) })
	q.Browser = &policy
	if len(policy.Modes) == 0 {
		q.Browser = nil
	}
}
