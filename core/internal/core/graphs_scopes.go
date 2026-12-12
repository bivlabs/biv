package core

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/vcs"
)

const DefaultGraphWrites = 2

const (
	CheckTreeUnchanged   = "unchanged"
	CheckTreeUndecidable = "undecidable"
)

type CheckTree struct {
	Before  evidence.Observation `json:"before"`
	After   evidence.Observation `json:"after"`
	Verdict string               `json:"verdict"`
}

func normalizeGraphScopes(input *GraphRequest) error {
	after := make(map[string][]string, len(input.Nodes))
	for i := range input.Nodes {
		task := &input.Nodes[i].Task
		after[task.RequestID] = input.Nodes[i].After
		if err := normalizeTaskWriteScope(task); err != nil {
			return err
		}
	}
	var reaches func(from, to string) bool
	reaches = func(from, to string) bool {
		for _, dependency := range after[from] {
			if dependency == to || reaches(dependency, to) {
				return true
			}
		}
		return false
	}
	for i, a := range input.Nodes {
		for _, b := range input.Nodes[i+1:] {
			x, y := a.Task.RequestID, b.Task.RequestID
			if a.Task.WriteScope != nil && b.Task.WriteScope != nil && !a.Task.OwnCopy && !b.Task.OwnCopy &&
				tools.WriteScopesOverlap(a.Task.WriteScope, b.Task.WriteScope) && !reaches(x, y) && !reaches(y, x) {
				return fmt.Errorf("%w: nodes %s and %s have overlapping write scopes and neither depends on the other", ErrInvalid, x, y)
			}
		}
	}
	return nil
}

func normalizeTaskWriteScope(task *TaskRequest) error {
	if task.TrialOf != "" {
		return fmt.Errorf("%w: node %s: only task_spawn makes a trial", ErrInvalid, task.RequestID)
	}
	if task.OwnCopy && (!task.AllowWrite && !task.AllowExec || task.AllowDelegate) {
		return fmt.Errorf("%w: node %s: own_copy needs allow_write or allow_exec and no allow_delegate", ErrInvalid, task.RequestID)
	}
	if task.WriteScope == nil {
		return nil
	}
	scope, err := tools.NormalizeWriteScope(task.WriteScope)
	if err != nil {
		return fmt.Errorf("%w: node %s write_scope: %v", ErrInvalid, task.RequestID, err)
	}
	if !task.AllowWrite || task.AllowDelegate {
		return fmt.Errorf("%w: node %s: a write_scope needs allow_write and no allow_delegate", ErrInvalid, task.RequestID)
	}
	task.WriteScope = scope
	return nil
}

func taskWriteScope(run Run) []string {
	if run.TaskRequest == nil {
		return nil
	}
	return run.TaskRequest.WriteScope
}

func writersDisjoint(a, b Run) bool {
	scoped := func(run Run) bool {
		return taskWriteScope(run) != nil && run.Request.AllowWrite && !run.Request.AllowExec
	}
	return copiedRun(a) || copiedRun(b) || scoped(a) && scoped(b) && !tools.WriteScopesOverlap(taskWriteScope(a), taskWriteScope(b))
}

func copiedRun(run Run) bool {
	return run.TaskRequest != nil && run.TaskRequest.OwnCopy
}

const copyNotice = "This helper worked in its own working copy, which holds only the files Git tracks: ignored files such as installed dependencies, local settings and .env secrets were not in it, so it had to install anything it needed inside the copy. " +
	"Its changes are kept on branch, and reach the folder only when the person asks to combine them with combine_work. Its commands were not sandboxed and could reach outside the copy."

func startRunSave(ctx context.Context, e *Engine, j *journal, run Run) (*turnSave, error) {
	if copiedRun(run) {
		return nil, makeWorkingCopy(ctx, e, j, run)
	}
	s, err := startTurnSave(ctx, e.config, j, run)
	if err != nil || s == nil {
		return s, err
	}
	return s, pruneTrials(ctx, e, j, run, s.point)
}

func makeWorkingCopy(ctx context.Context, e *Engine, j *journal, run Run) error {
	if c, err := workingCopyOf(j); c != nil || err != nil {
		return err
	}
	e.mu.Lock()
	root, ok := e.runs[run.RootRunID]
	var ended []*journal
	for _, active := range e.runs {
		other, _ := active.journal.state()
		if other.RootRunID == run.RootRunID && other.ID != run.RootRunID && other.State != Running && !copiedRun(other) {
			ended = append(ended, active.journal)
		}
	}
	e.mu.Unlock()
	if !ok || e.config.TurnCopy == nil {
		return fmt.Errorf("%w: own_copy needs a turn with save points", ErrConflict)
	}
	lead, _ := root.journal.state()
	start, err := savedEvent(root.journal, "save_point", math.MaxUint64)
	if err != nil {
		return err
	}
	p := start.SavePoint
	if p == nil || p.Notice != "" || p.Root == "" {
		return fmt.Errorf("%w: own_copy needs a turn with a save point in a Git repository", ErrConflict)
	}
	_, written, err := turnSaveInputs(ctx, append([]*journal{root.journal}, ended...))
	if err != nil {
		return err
	}
	bounded, cancel := context.WithTimeout(ctx, turnSaveTimeout)
	defer cancel()
	c, err := e.config.TurnCopy(bounded, lead, *p, run.ID, run.TaskRequest.RequestID, written)
	if err != nil {
		return fmt.Errorf("%w: no working copy: %v", ErrConflict, err)
	}
	if err := j.append(Event{Kind: "working_copy", WorkingCopy: &c}); err != nil {
		_, ended := e.config.CopyEnd(bounded, lead, *p, c, "")
		return errors.Join(err, ended)
	}
	return nil
}

func workingCopyOf(j *journal) (*vcs.WorkCopy, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return workingCopyLocked(j)
}

func workingCopyLocked(j *journal) (c *vcs.WorkCopy, err error) {
	if !copiedRun(j.run) {
		return nil, nil
	}
	err = j.scanLocked(0, j.run.Sequence, func(ev Event) error {
		if ev.Kind == "working_copy" && ev.WorkingCopy != nil {
			c = ev.WorkingCopy
		}
		return nil
	})
	return c, err
}

func copiedWorkspace(j *journal, run Run, workspace string) string {
	if !copiedRun(run) {
		return workspace
	}
	if c, err := workingCopyOf(j); err == nil && c != nil {
		return c.Workspace
	}
	return filepath.Join(os.DevNull, "no-working-copy")
}

func taskCopyLocked(j *journal) *TaskCopy {
	if !copiedRun(j.run) {
		return nil
	}
	c, err := workingCopyLocked(j)
	switch {
	case err != nil:
		return &TaskCopy{Notice: boundedAdmissionText("Working copy unavailable: " + err.Error())}
	case c == nil:
		return &TaskCopy{Notice: "This helper has no working copy, so it changed nothing."}
	}
	view := &TaskCopy{Branch: c.Branch, LeftOut: c.LeftOut, Notice: copyNotice}
	if j.run.TaskRequest.TrialOf != "" {
		if view.Pages, err = trialPagesLocked(j, c); err != nil {
			view.Notice = boundedAdmissionText("This trial's pages are unavailable: " + err.Error())
		} else if len(view.Pages) == 0 {
			view.Notice = trialNoPage
		}
	}
	return view
}

func endTurnAndCopies(ctx context.Context, e *Engine, run Run, p SavePoint, goal string, paths vcs.Writes, children []*journal) (TurnRange, error) {
	r, err := e.config.TurnEnd(ctx, run, p, goal, paths)
	for _, child := range children {
		c, readErr := workingCopyOf(child)
		if readErr == nil && (c == nil || e.config.CopyEnd == nil) {
			continue
		}
		var k vcs.Kept
		if readErr == nil {
			helper, _ := child.state()
			k, readErr = e.config.CopyEnd(ctx, run, p, *c, helper.TaskRequest.Prompt)
			k.Trial, k.Goal = helper.TaskRequest.TrialOf, helper.TaskRequest.TrialGoal
		}
		if readErr != nil {
			k.Problem = boundedAdmissionText("This helper's working copy could not be saved: " + readErr.Error())
			if c != nil {
				k.Branch = c.Branch
			}
		}
		if k.Branch != "" || k.Problem != "" {
			r.Copies = append(r.Copies, k)
		}
	}
	return r, err
}

func (e *Engine) graphWritesLimitLocked(run Run) int {
	if run.Request.Goal != nil {
		if journal, ok := e.goals[run.Request.Goal.ID]; ok && journal.goal.Limits.GraphWrites > 0 {
			return journal.goal.Limits.GraphWrites
		}
	}
	return DefaultGraphWrites
}

func scopedGraph(request GraphRequest) bool {
	writers := 0
	for _, node := range request.Nodes {
		if node.Task.WriteScope != nil && node.Task.AllowWrite && !node.Task.AllowExec {
			writers++
		}
	}
	return writers >= 2
}

func (e *Engine) scopedGraphOfLocked(id RunID) *graphRun {
	for _, graph := range e.graphs {
		for _, node := range graph.nodes {
			if node.RunID == id && scopedGraph(graph.receipt.Graph.Request) {
				return graph
			}
		}
	}
	return nil
}

func (e *Engine) checkOutcome(id RunID, result *GoalOperationResult) error {
	e.mu.Lock()
	active := e.runs[id]
	e.mu.Unlock()
	if active == nil {
		return ErrNotFound
	}
	tree, err := checkTreeOf(active.journal)
	if err == nil && tree != nil && tree.Verdict != CheckTreeUnchanged {
		result.Outcome = CheckTreeUndecidable
	}
	return err
}

func checkTreeOf(j *journal) (*CheckTree, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for sequence := j.run.Sequence; sequence > 0; sequence-- {
		event, err := j.eventLocked(sequence)
		if err != nil {
			return nil, err
		}
		switch event.Kind {
		case "check_tree":
			return event.CheckTree, nil
		case "command_finished":
			return nil, nil
		}
	}
	return nil, nil
}

const trialNoPage = "This trial wrote no page file (.html), so the person cannot see it without a running program. Do not show it; tell the person in one line of your reply that this way cannot be shown as a quick trial."

func trialPagesLocked(j *journal, c *vcs.WorkCopy) ([]string, error) {
	var pages []string
	err := j.scanLocked(0, j.run.Sequence, func(ev Event) error {
		if f := ev.File; ev.Kind == "file_write_finished" && f != nil && f.Outcome == "applied" && strings.EqualFold(filepath.Ext(f.Path), ".html") {
			page := f.Path
			if !filepath.IsAbs(page) {
				page = filepath.Join(c.Workspace, page)
			}
			if !slices.Contains(pages, page) {
				pages = append(pages, page)
			}
		}
		return nil
	})
	slices.Sort(pages)
	return pages, err
}

func shownTrialPages(r runTools) (ways, copies map[string]string, err error) {
	r.engine.mu.Lock()
	var trials []*journal
	for _, active := range r.engine.runs {
		if run, _ := active.journal.state(); run.ParentRunID == r.run.ID && run.State != Running && run.TaskRequest != nil && run.TaskRequest.TrialOf != "" {
			trials = append(trials, active.journal)
		}
	}
	r.engine.mu.Unlock()
	ways, copies = map[string]string{}, map[string]string{}
	for _, j := range trials {
		j.mu.Lock()
		c, err := workingCopyLocked(j)
		var found []string
		if err == nil && c != nil {
			found, err = trialPagesLocked(j, c)
		}
		way := j.run.TaskRequest.TrialOf
		j.mu.Unlock()
		if err != nil {
			return nil, nil, err
		}
		for _, page := range found {
			ways[page], copies[page] = way, c.Dir
		}
	}
	return ways, copies, nil
}

func trialOpened(r runTools, pages map[string]string, opened string) error {
	for page, way := range pages {
		if real, err := filepath.EvalSymlinks(page); err == nil && (&url.URL{Scheme: "file", Path: real}).String() == opened {
			j, err := r.activeJournal()
			if err != nil {
				return err
			}
			return j.append(Event{Kind: "trial_opened", Text: way})
		}
	}
	return nil
}
