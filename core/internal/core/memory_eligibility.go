package core

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/memory/rules"
)

func (e *Engine) MemorySourceEligibility(ctx context.Context, input MemoryEligibilityRequest) (MemoryEligibility, error) {
	if err := input.Validate(); err != nil {
		return MemoryEligibility{}, err
	}
	key := memory.ControlKey{Workspace: input.Workspace, SessionID: string(input.SessionID)}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.memoryEligibilityLocked(ctx, key, input.Sources)
}

func (e *Engine) memoryEligibilityLocked(ctx context.Context, key memory.ControlKey, sources []MemoryEventReference) (MemoryEligibility, error) {
	if err := ctx.Err(); err != nil {
		return MemoryEligibility{}, err
	}
	head, runs, err := memoryControlSessionLocked(e.runs, e.closed, key)
	if err != nil {
		return MemoryEligibility{}, err
	}
	control, err := e.Memory.Control(key)
	if err != nil {
		return MemoryEligibility{}, err
	}
	allowed := make(map[RunID]uint64, len(runs))
	for _, active := range runs {
		run, _ := active.journal.state()
		allowed[run.ID] = 0
	}
	history, err := historyEventsLocked(e.runs, &e.recovery, head)
	if err != nil {
		return MemoryEligibility{}, err
	}
	for _, prior := range history {
		if _, exists := allowed[prior.run.ID]; !exists {
			allowed[prior.run.ID] = prior.through
		}
	}
	result := MemoryEligibility{Workspace: key.Workspace, SessionID: SessionID(key.SessionID),
		Mode: control.Receipt.Mode, ControlRevision: control.Receipt.Revision,
		Sources: make([]MemorySourceEligibility, 0, len(sources))}
	walk := e.memoryLineageLocked().walk(ctx, e.Memory)
	for _, reference := range sources {
		if err := ctx.Err(); err != nil {
			return MemoryEligibility{}, err
		}
		through, exists := allowed[reference.RunID]
		if !exists || through != 0 && reference.Sequence > through {
			return MemoryEligibility{}, fmt.Errorf("%w: memory source is outside the conversation's admitted history", ErrInvalid)
		}
		source := memory.Source{RunID: string(reference.RunID), Sequence: reference.Sequence}
		facts, err := e.sourceFactsLocked(ctx, source)
		if errors.Is(err, confirmNoSource) {
			result.Sources = append(result.Sources, MemorySourceEligibility{MemoryEventReference: reference, Status: "excluded", Reason: "brief_check"})
			continue
		}
		if err != nil {
			return MemoryEligibility{}, err
		}
		if facts.workspace != key.Workspace {
			return MemoryEligibility{}, fmt.Errorf("%w: memory source belongs to another workspace", ErrInvalid)
		}
		status, reason, err := walk.memorySourcePolicyLocked(source, facts)
		if err != nil {
			return MemoryEligibility{}, err
		}
		if control.Receipt.Mode != memory.MemoryOn {
			status, reason = "excluded", "control_disabled"
		}
		result.Sources = append(result.Sources, MemorySourceEligibility{MemoryEventReference: reference,
			Status: status, Reason: reason})
	}
	return result, nil
}

func (e *Engine) admitMemoryExtractionLocked(ctx context.Context, request Request) error {
	extraction := request.MemoryExtraction
	if extraction == nil {
		if request.Goal != nil && request.Goal.Purpose == memoryReflectionPurpose {
			return e.reflectionLearningLocked(ctx, request.Goal.ID)
		}
		return nil
	}
	result, err := e.memoryEligibilityLocked(ctx, memory.ControlKey{Workspace: request.Workspace,
		SessionID: string(extraction.SessionID)}, extraction.Sources)
	if err != nil {
		return err
	}
	if result.Mode != memory.MemoryOn {
		return ErrMemoryLearningDisabled
	}
	for _, source := range result.Sources {
		if source.Status != "eligible" {
			return fmt.Errorf("%w: %s/%d (%s)", ErrMemorySourceIneligible, source.RunID, source.Sequence, source.Reason)
		}
	}
	return nil
}

func MemoryExtractionRun(run Run) bool { return run.Request.MemoryExtraction != nil }

const MaxMemorySourceBatch = rules.MaxMemorySourceBatch

type MemoryEventReference = rules.EventReference
type MemoryExtraction = rules.Extraction

type MemoryEligibilityRequest struct {
	Workspace string `json:"workspace"`
	MemoryExtraction
}

func (input MemoryEligibilityRequest) Validate() error {
	if err := input.MemoryExtraction.Validate(); err != nil {
		return err
	}
	return (memory.ControlKey{Workspace: input.Workspace, SessionID: string(input.SessionID)}).Validate()
}

type MemorySourceEligibility struct {
	MemoryEventReference
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type MemoryEligibility struct {
	Workspace       string                    `json:"workspace"`
	SessionID       SessionID                 `json:"session_id"`
	Mode            memory.ControlMode        `json:"mode"`
	ControlRevision uint64                    `json:"control_revision"`
	Sources         []MemorySourceEligibility `json:"sources"`
}

func parseMemoryControlRequest(request *Request) error {
	if request.MemoryMode != "" {
		if err := request.MemoryMode.Validate(); err != nil {
			return errors.Join(ErrInvalid, err)
		}
		if request.MemoryMode != memory.MemoryOn && request.AllowMemoryWrite {
			return fmt.Errorf("%w: off and recall-only do not permit model memory writes", ErrInvalid)
		}
	}
	if extraction := request.MemoryExtraction; extraction != nil {
		if err := extraction.Validate(); err != nil {
			return err
		}
		if request.Mode != "plan" || request.MaxTurns != 1 || request.SessionID != "" || request.Goal != nil ||
			request.MemoryMode != "" || request.MemoryScope != "" || request.AllowWrite || request.AllowExec ||
			request.AllowMemoryWrite || request.Browser != nil || request.Research || len(request.Skills) != 0 ||
			request.AutoSkills != nil || request.Fork != nil || request.SourceRunID != "" || request.SourceContext ||
			request.ReuseReads || request.OwnerInput != nil || request.Intent != nil || len(request.Images) != 0 ||
			len(request.ShellResults) != 0 || len(request.LSPServers) != 0 || request.CodeMap ||
			request.ObserveWorkspace || request.ReviewReference != nil || request.Evidence != nil || len(request.Checks) != 0 ||
			request.MaxTasks != 0 || request.TaskTurns != 0 {
			return fmt.Errorf("%w: memory extraction is a new tool-less, one-turn plan request without other context or grants", ErrInvalid)
		}
	}
	request.MemoryExtraction = request.MemoryExtraction.Clone()
	return nil
}

func checkMemoryLearningLocked(walk *memoryLearningWalk, resolve memorySourceLookup, change memory.Change) error {
	if change.Metadata == nil {
		return nil
	}
	for _, source := range change.Metadata.Sources {
		facts, err := resolve(walk.ctx, source)
		if err != nil {
			return err
		}
		status, reason, err := walk.memorySourcePolicyLocked(source, facts)
		if err != nil {
			return err
		}
		if status != "eligible" {
			return fmt.Errorf("%w: %s (%s)", ErrMemorySourceIneligible, status, reason)
		}
	}
	return nil
}

func (e *Engine) extractionLearningLocked(ctx context.Context, id RunID) error {
	active := e.runs[id]
	if active == nil {
		return ErrNotFound
	}
	run, _ := active.journal.state()
	if err := e.admitMemoryExtractionLocked(ctx, run.Request); err != nil {
		return err
	}
	if run.Request.Goal != nil {
		return e.reflectionLearningLocked(ctx, run.Request.Goal.ID)
	}
	return nil
}

func (e *Engine) reflectionLearningLocked(ctx context.Context, id string) error {
	if err := goalMemoryLearningLocked(e.memoryLineageLocked(), e.Memory, ctx, id); err != nil {
		return err
	}
	j := e.goals[id]
	if j == nil {
		return ErrGoalNotFound
	}
	manifest, err := reflectionRecordLocked(j)
	if err != nil {
		return err
	}
	sources := manifest.Sources
	if manifest.AAR {
		frozen, err := frozenAARSources(manifest, j.goal.Spec.Template.Workspace)
		if err != nil {
			return err
		}
		sources = make([]memory.Source, 0, len(frozen))
		for source := range frozen {
			sources = append(sources, source)
		}
	}
	return checkMemoryLearningLocked(e.memoryLineageLocked().walk(ctx, e.Memory), e.sourceFactsLocked, memory.Change{Metadata: &memory.Metadata{Sources: sources}})
}

func extractionSourceLocked(active *activeRun, source memory.Source) bool {
	if active == nil {
		return false
	}
	run, _ := active.journal.state()
	extraction := run.Request.MemoryExtraction
	return extraction == nil || source.IntentID == "" && source.GoalID == "" &&
		slices.Contains(extraction.Sources, MemoryEventReference{RunID: RunID(source.RunID), Sequence: source.Sequence})
}

func goalMemoryLearningLocked(g memoryLineage, ledger interface {
	memoryControls
	HasControls() (bool, error)
}, ctx context.Context, id string) error {
	has, err := ledger.HasControls()
	if err != nil || !has {
		return err
	}
	walk := g.walk(ctx, ledger)
	restricted, err := walk.goal(id)
	if err != nil {
		return err
	}
	if restricted {
		return ErrMemorySourceIneligible
	}
	return nil
}

type memoryLineageNode struct {
	run     RunID
	through uint64
	goal    string
}

type memoryLearningWalk struct {
	lineage  memoryLineage
	controls memoryControls
	ctx      context.Context
	checked  map[memoryLineageNode]bool
}

func (walk *memoryLearningWalk) run(run Run, through uint64) (bool, error) {
	return walk.trace(memoryLineageNode{run: run.ID, through: through})
}

func (walk *memoryLearningWalk) goal(id string) (bool, error) {
	return walk.trace(memoryLineageNode{goal: id})
}

func (walk *memoryLearningWalk) trace(root memoryLineageNode) (bool, error) {
	if walk.checked == nil {
		walk.checked = map[memoryLineageNode]bool{}
	}
	seen := map[memoryLineageNode]bool{}
	restricted, err := walk.visit(root, seen)
	if err == nil {
		if restricted {
			walk.checked[root] = true
		} else {
			for node := range seen {
				walk.checked[node] = false
			}
		}
	}
	return restricted, err
}

func (walk *memoryLearningWalk) visit(node memoryLineageNode, seen map[memoryLineageNode]bool) (bool, error) {
	if err := walk.ctx.Err(); err != nil {
		return false, err
	}
	if restricted, found := walk.checked[node]; found {
		return restricted, nil
	}
	if seen[node] {
		return false, nil
	}
	seen[node] = true
	if node.goal != "" {
		return walk.visitGoal(node.goal, seen)
	}
	active := walk.lineage.runs[node.run]
	if active == nil {
		return true, nil
	}
	run, _ := active.journal.state()
	if run.Request.Import != nil {
		return true, nil
	}
	key, err := memoryControlKeyLocked(walk.lineage.runs, run)
	if err != nil {
		return true, nil
	}
	control, err := walk.controls.Control(key)
	if err != nil {
		return false, err
	}
	if control.Receipt.Mode != memory.MemoryOn || slices.Contains(control.Inputs, excludedMemoryInput(run.Request)) {
		return true, nil
	}
	for _, cutoff := range control.Cutoffs {
		if cutoff.RunID == string(run.ID) && cutoff.Through != 0 && (node.through == 0 || node.through > 1) {
			return true, nil
		}
	}
	_, edges, err := walk.lineage.memoryLineageEdgesLocked(node)
	if err != nil {
		return true, nil
	}
	for _, edge := range edges {
		if restricted, err := walk.visit(edge, seen); err != nil || restricted {
			return restricted, err
		}
	}
	return false, nil
}

func (walk *memoryLearningWalk) visitGoal(id string, seen map[memoryLineageNode]bool) (bool, error) {
	j := walk.lineage.goals[id]
	if j == nil {
		return true, nil
	}
	sources, owned, err := walk.lineage.memoryLineageEdgesLocked(memoryLineageNode{goal: id})
	if err != nil {
		return true, nil
	}
	for _, source := range sources {
		if restricted, err := walk.visit(source, seen); err != nil || restricted {
			return restricted, err
		}
	}
	if session := j.goal.Spec.Template.SessionID; session != "" {
		control, err := walk.controls.Control(memory.ControlKey{Workspace: j.goal.Spec.Template.Workspace, SessionID: string(session)})
		if err != nil {
			return false, err
		}
		if control.Receipt.Mode != memory.MemoryOn || len(control.Cutoffs) != 0 || len(control.Inputs) != 0 {
			return true, nil
		}
	}
	for _, node := range owned {
		if restricted, err := walk.visit(node, seen); err != nil || restricted {
			return restricted, err
		}
	}
	return false, nil
}

func (g memoryLineage) memoryLineageEdgesLocked(node memoryLineageNode) (before, after []memoryLineageNode, err error) {
	if node.goal != "" {
		j := g.goals[node.goal]
		if j == nil {
			return nil, nil, ErrGoalNotFound
		}
		for _, source := range j.goal.Spec.SourceRuns {
			before = append(before, memoryLineageNode{run: source})
		}
		for _, active := range g.runs {
			run, _ := active.journal.state()
			if run.Request.Goal != nil && run.Request.Goal.ID == node.goal && run.Request.Goal.Purpose != memoryReflectionPurpose {
				after = append(after, memoryLineageNode{run: run.ID})
			}
		}
		return before, after, nil
	}
	active := g.runs[node.run]
	if active == nil {
		return nil, nil, ErrNotFound
	}
	run, _ := active.journal.state()
	if run.Request.Import != nil {
		return nil, nil, memory.ErrInvalid
	}
	history, err := g.history(run)
	if err != nil {
		return nil, nil, err
	}
	for _, prior := range history {
		after = append(after, memoryLineageNode{run: prior.run.ID, through: prior.through})
	}
	for _, id := range []RunID{run.ParentRunID, run.Request.SourceRunID} {
		if id != "" {
			after = append(after, memoryLineageNode{run: id})
		}
	}
	if ref := run.Request.ReviewReference; ref != nil {
		after = append(after, memoryLineageNode{run: ref.RunID})
	}
	if run.Request.Goal != nil {
		after = append(after, memoryLineageNode{goal: run.Request.Goal.ID})
	}
	return nil, after, nil
}

type memoryLineage struct {
	runs    map[RunID]*activeRun
	goals   map[string]*goalJournal
	history func(Run) ([]historyRun, error)
}

func (e *Engine) memoryLineageLocked() memoryLineage {
	return memoryLineage{e.runs, e.goals, e.recovery.historyLookup(e.runs)}
}
func (g memoryLineage) walk(ctx context.Context, controls memoryControls) *memoryLearningWalk {
	return &memoryLearningWalk{lineage: g, ctx: ctx, controls: controls}
}

func memoryLearningRestricted(err error) bool {
	return errors.Is(err, ErrMemoryLearningDisabled) || errors.Is(err, ErrMemorySourceIneligible)
}

func memoryLearningStop(j *journal, err error) error {
	if !memoryLearningRestricted(err) {
		return err
	}
	return errors.Join(err, j.append(Event{Kind: "memory_learning_skipped", Text: err.Error()}))
}

func (j *journal) memoryLearningSkip() (string, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var reason string
	err := j.scanLocked(0, j.run.Sequence, func(event Event) error {
		if event.Kind == "memory_learning_skipped" {
			reason = event.Text
		}
		return nil
	})
	return reason, err
}
