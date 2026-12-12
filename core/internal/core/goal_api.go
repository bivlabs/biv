package core

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
)

func (e *Engine) CreateGoal(ctx context.Context, input GoalSpec) (GoalEvent, error) {
	if err := ctx.Err(); err != nil {
		return GoalEvent{}, err
	}
	spec, err := normalizeGoalSpec(input)
	if err != nil {
		return GoalEvent{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return GoalEvent{}, ErrClosed
	}
	for _, journal := range e.goals {
		if journal.goal.Spec.RequestID != spec.RequestID {
			continue
		}
		recorded := journal.goal.Spec
		if spec.Template.AuthBindingID == "" {
			recorded.Template.AuthBindingID = ""
		}
		submitted := spec
		if recorded.Template.ClientID == "" {
			submitted.Template.ClientID = ""
		}
		if !reflect.DeepEqual(recorded, submitted) {
			return GoalEvent{}, fmt.Errorf("%w: goal request ID reused with different content", ErrConflict)
		}
		return cloneGoalEvent(journal.events[0])
	}
	if err := e.checkWorkspaceAvailableLocked(spec.Template.Workspace); err != nil {
		return GoalEvent{}, err
	}
	if err := goalSourceRunsLocked(e.runs, spec); err != nil {
		return GoalEvent{}, err
	}
	now := time.Now().UTC()
	if !spec.Limits.Deadline.After(now) || spec.Limits.Deadline.After(now.Add(30*24*time.Hour)) {
		return GoalEvent{}, fmt.Errorf("%w: goal deadline must be within the next 30 days", ErrInvalid)
	}
	if _, err := e.Policies.Get(spec.Policy.SHA256); err != nil {
		return GoalEvent{}, err
	}
	info, err := os.Stat(spec.Template.Workspace)
	if err != nil || !info.IsDir() {
		return GoalEvent{}, fmt.Errorf("%w: goal workspace must exist", ErrInvalid)
	}
	if err := refuseBroadWorkspace(spec.Template.Workspace); err != nil {
		return GoalEvent{}, err
	}
	intent, err := e.intentRecord(spec.Template)
	if err != nil {
		return GoalEvent{}, err
	}
	if len(e.goals) >= 1024 {
		return GoalEvent{}, fmt.Errorf("%w: goal count limit reached", ErrConflict)
	}
	bound, release, err := e.acquireAuth(ctx, spec.Template)
	if err != nil {
		return GoalEvent{}, err
	}
	if release != nil {
		defer release()
	}
	spec.Template = bound
	id := rand.Text()
	journal, err := openGoalJournal(filepath.Join(e.config.Directory, "goals", id+".jsonl"))
	if err != nil {
		return GoalEvent{}, err
	}
	goal := Goal{ID: id, ControlRevision: 1, State: GoalPaused, Reason: "explicit resume required",
		CreatedAt: now, Spec: spec, Intent: *intent, Policy: spec.Policy, Limits: spec.Limits, Grants: spec.Grants,
		Checkpoint: spec.Checkpoint}
	if spec.Template.Auth == provider.APIKey {
		goal.State, goal.Reason = GoalHeld, "exact-goal operator assignment required for API-key work"
	}
	receipt, err := journal.append(GoalEvent{Kind: "admitted", Goal: &goal, Actor: "local_api", Human: "unverified"})
	if err != nil {
		return GoalEvent{}, errors.Join(err, journal.file.Close())
	}
	e.goals[id] = journal
	return receipt, nil
}

func (e *Engine) Goal(ctx context.Context, id string) (Goal, error) {
	if err := ctx.Err(); err != nil {
		return Goal{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return goalSnapshotLocked(e.goals[id], e.closed, e.checkWorkspaceAvailableLocked)
}

func (e *Engine) GoalForControl(ctx context.Context, id string) (Goal, error) {
	if err := ctx.Err(); err != nil {
		return Goal{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return goalSnapshotLocked(e.goals[id], e.closed, nil)
}

func goalSnapshotLocked(journal *goalJournal, closed bool, available func(string) error) (Goal, error) {
	if closed {
		return Goal{}, ErrClosed
	}
	if journal == nil {
		return Goal{}, ErrGoalNotFound
	}
	if journal.problem != "" {
		return Goal{}, fmt.Errorf("goal journal unavailable: %s", journal.problem)
	}
	if available != nil {
		if err := available(journal.goal.Spec.Template.Workspace); err != nil {
			return Goal{}, err
		}
	}
	return journal.snapshot()
}

func (e *Engine) Goals(ctx context.Context, workspace string) ([]Goal, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	result := []Goal{}
	for _, journal := range e.goals {
		if workspace != "" && journal.goal.Spec.Template.Workspace != workspace {
			continue
		}
		if e.checkWorkspaceAvailableLocked(journal.goal.Spec.Template.Workspace) != nil {
			continue
		}
		if journal.problem != "" {
			return nil, fmt.Errorf("goal journal unavailable: %s", journal.problem)
		}
		goal, err := journal.snapshot()
		if err != nil {
			return nil, err
		}
		result = append(result, goal)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

func (e *Engine) GoalEvents(ctx context.Context, id string, after uint64) ([]GoalEvent, <-chan struct{}, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, nil, ErrClosed
	}
	journal, exists := e.goals[id]
	if !exists {
		return nil, nil, ErrGoalNotFound
	}
	if journal.problem != "" {
		return nil, nil, fmt.Errorf("goal journal unavailable: %s", journal.problem)
	}
	if after > journal.goal.Sequence {
		return nil, nil, fmt.Errorf("%w: goal cursor is ahead of the journal", ErrInvalid)
	}
	result := make([]GoalEvent, 0, len(journal.events)-int(after))
	for _, event := range journal.events[after:] {
		copy, err := cloneGoalEvent(event)
		if err != nil {
			return nil, nil, err
		}
		result = append(result, copy)
	}
	return result, journal.changed, nil
}

func cloneGoalEvent(event GoalEvent) (GoalEvent, error) {
	data, err := goalEventPublicJSON(event)
	if err != nil {
		return GoalEvent{}, err
	}
	var copy GoalEvent
	err = json.Unmarshal(data, &copy)
	return copy, err
}

const maxGoalSourceRuns = 8

func normalizeGoalSpec(spec GoalSpec) (GoalSpec, error) {
	if spec.Template.Loop != (LoopRequest{}) {
		return GoalSpec{}, fmt.Errorf("%w: a goal template cannot select loop", ErrInvalid)
	}
	if spec.Template.WorkDisposition.Version != 0 || spec.Template.WorkDisposition.Resume != nil {
		return GoalSpec{}, workError("work_disposition_invalid", "Goal workflows keep their existing result and acceptance contract.")
	}
	data, err := json.Marshal(spec)
	if err != nil || len(data) > 2<<20 {
		return GoalSpec{}, fmt.Errorf("%w: goal specification exceeds 2 MiB", ErrInvalid)
	}
	var owned GoalSpec
	if err := json.Unmarshal(data, &owned); err != nil {
		return GoalSpec{}, err
	}
	spec = owned
	if !safeID.MatchString(spec.RequestID) || spec.Policy.Validate() != nil || spec.Limits.Validate() != nil {
		return GoalSpec{}, fmt.Errorf("%w: goal request ID, pinned policy and limits are required", ErrInvalid)
	}
	request, err := ParseRequest(spec.Template)
	if err != nil {
		return GoalSpec{}, err
	}
	if request.Intent == nil {
		return GoalSpec{}, fmt.Errorf("%w: goals require an exact original intent", ErrInvalid)
	}
	if request.Evidence != nil && request.Evidence.TemplateSHA256 != "" {
		return GoalSpec{}, fmt.Errorf("%w: goal template cannot supply an engine-assigned template_sha256", ErrInvalid)
	}
	if request.Goal != nil || request.ReviewReference != nil || request.Fork != nil {
		return GoalSpec{}, fmt.Errorf("%w: goal template cannot claim prior goal, review or fork lineage", ErrInvalid)
	}
	if len(spec.Checkpoint) != 0 {
		var object map[string]json.RawMessage
		if len(spec.Checkpoint) > 64<<10 || json.Unmarshal(spec.Checkpoint, &object) != nil || object == nil {
			return GoalSpec{}, fmt.Errorf("%w: a seeded checkpoint is one JSON object of at most 64 KiB", ErrInvalid)
		}
	}
	if len(spec.SourceRuns) > maxGoalSourceRuns {
		return GoalSpec{}, fmt.Errorf("%w: at most %d goal source runs", ErrInvalid, maxGoalSourceRuns)
	}
	for i, id := range spec.SourceRuns {
		if id == "" || slices.Contains(spec.SourceRuns[:i], id) {
			return GoalSpec{}, fmt.Errorf("%w: goal source runs must be distinct run IDs", ErrInvalid)
		}
	}
	if request.ModelSlot != "" {
		return GoalSpec{}, fmt.Errorf("%w: a goal template keeps an explicit route; its runs name slots from model_slots", ErrInvalid)
	}
	if request.TaskModelSlots != nil {
		return GoalSpec{}, fmt.Errorf("%w: a goal hands tasks to slots through model_slots and limits.slot_tasks", ErrInvalid)
	}
	if len(spec.ModelSlots) > modelroster.MaxSlots {
		return GoalSpec{}, fmt.Errorf("%w: at most %d model slots", ErrInvalid, modelroster.MaxSlots)
	}
	for i, name := range spec.ModelSlots {
		if !modelroster.ValidSlotName(name) || slices.Contains(spec.ModelSlots[:i], name) {
			return GoalSpec{}, fmt.Errorf("%w: goal model slots need distinct valid names", ErrInvalid)
		}
	}
	if len(spec.ModelSlots) == 0 {
		spec.ModelSlots = nil
	}
	if request.AllowWrite && !spec.Grants.Write || request.AllowExec && !spec.Grants.Exec ||
		request.AllowMemoryWrite && !spec.Grants.MemoryWrite ||
		spec.Grants.MemoryWrite && request.MemoryScope == "" {
		return GoalSpec{}, fmt.Errorf("%w: template permissions exceed the goal grants", ErrInvalid)
	}
	if request.Evidence != nil && request.Evidence.GraphPlan != nil && request.Evidence.GraphPlan.AnchorCeiling && !request.AllowExec {
		return GoalSpec{}, fmt.Errorf("%w: anchor_ceiling requires an exec-enabled goal template", ErrInvalid)
	}
	spec.Template = request
	if len(spec.Commands) > 32 {
		return GoalSpec{}, fmt.Errorf("%w: at most 32 routine command authorizations", ErrInvalid)
	}
	for i := range spec.Commands {
		command := &spec.Commands[i]
		if command.Cwd == "" {
			command.Cwd = request.Workspace
		}
		command.Cwd = filepath.Clean(command.Cwd)
		if !filepath.IsAbs(command.Cwd) || command.Cwd != request.Workspace &&
			!strings.HasPrefix(command.Cwd, request.Workspace+string(filepath.Separator)) ||
			len(command.Argv) == 0 || len(command.Argv) > 64 {
			return GoalSpec{}, fmt.Errorf("%w: routine commands need argv and a goal-scoped directory", ErrInvalid)
		}
		size := 0
		for _, arg := range command.Argv {
			size += len(arg)
			if !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
				return GoalSpec{}, fmt.Errorf("%w: invalid routine command argument", ErrInvalid)
			}
		}
		if command.Argv[0] == "" || size > 32<<10 {
			return GoalSpec{}, fmt.Errorf("%w: routine command is empty or exceeds 32 KiB", ErrInvalid)
		}
	}
	data, err = json.Marshal(spec)
	if err != nil || len(data) > 2<<20 {
		return GoalSpec{}, fmt.Errorf("%w: goal specification exceeds 2 MiB", ErrInvalid)
	}
	return spec, nil
}
