package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bivlabs/biv/core/internal/goals"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func normalizeGoalReflection(goal Goal, op GoalOperation, proposed Request, aarOption ...bool) (Request, error) {
	if proposed.Loop != (LoopRequest{}) {
		return Request{}, fmt.Errorf("%w: a goal reflection cannot select loop", ErrInvalid)
	}
	aar := len(aarOption) > 0 && aarOption[0]
	if goal.Completion == nil && !aar || goal.Memory != nil || !goal.Grants.MemoryWrite || goal.Spec.Template.MemoryScope == "" {
		return Request{}, fmt.Errorf("%w: one granted reflection requires an accepted task", ErrConflict)
	}
	base := goal.Spec.Template
	if proposed.ModelSlot != "" {
		if proposed.Provider != "" || proposed.Auth != "" || proposed.Model != "" || proposed.Reasoning != (provider.Reasoning{}) ||
			proposed.AuthBindingID != "" || proposed.ModelChoice != nil {
			return Request{}, fmt.Errorf("%w: a reflection slot chooses its route", ErrInvalid)
		}
		base.ModelSlot = proposed.ModelSlot
		base.Provider, base.Auth, base.Model = "", "", ""
		base.Reasoning, base.AuthBindingID, base.ModelChoice = provider.Reasoning{}, "", nil
	} else if proposed.Provider != base.Provider || proposed.Auth != base.Auth || proposed.Model != base.Model {
		return Request{}, fmt.Errorf("%w: reflection changed its route", ErrInvalid)
	}
	if proposed.Workspace != base.Workspace || proposed.Mode != "plan" || proposed.AllowWrite || proposed.AllowExec || proposed.Investigation || proposed.AllowMemoryWrite {
		return Request{}, fmt.Errorf("%w: reflection changed its route or permissions", ErrInvalid)
	}
	base.RequestID, base.Prompt, base.Instructions = op.RequestID, proposed.Prompt, proposed.Instructions
	base.Goal = &GoalReference{ID: goal.ID, OperationID: op.ID, Purpose: memoryReflectionPurpose}
	pin := goal.Intent.Reference()
	base.Intent = &pin
	base.Mode, base.SessionID, base.Fork = "plan", "", nil
	base.SourceRunID, base.SourceSequence = "", 0
	if goal.Completion != nil {
		base.SourceRunID, base.SourceSequence = goal.Completion.Finish.RunID, goal.Completion.Finish.AcceptanceSequence
	}
	base.Images, base.Browser, base.Skills, base.LSPServers, base.Evidence, base.ReviewReference = nil, nil, nil, nil, nil, nil
	base.AutoSkills = nil
	base.Research, base.ObserveWorkspace, base.CodeMap, base.AllowWrite, base.AllowExec, base.AllowMemoryWrite = false, false, false, false, false, false
	base.MemoryScope, base.MemoryQuery = "", ""
	base.MemoryTypes, base.IdentityDefault, base.MemoryGate, base.OwnerInput = nil, "", nil, nil
	base.ReuseReads, base.SourceContext = false, false
	base.MaxTurns, base.MaxRetries, base.MaxTasks, base.TaskTurns = 1, 0, 0, 0
	tokens, seconds := 2048, 45
	if aar {
		tokens, seconds = 4096, 90
	}
	base.MaxTokens, base.Timeout = min(base.MaxTokens, tokens), min(base.TimeoutSeconds(), seconds)
	if aar {
		base.Timeout = 90
	}
	if base.MaxTokens == 0 {
		base.MaxTokens = tokens
	}
	base.Compact, base.CompactAtTokens, base.CompactionMaxTokens = false, 0, 0
	base.Compaction, base.CompactionReserve, base.CompactionKeep = CompactionOff, 0, 0
	return ParseRequest(base)
}

func goalMemoryScope(goal Goal, key memory.Key) bool {
	scope := goal.Spec.Template.MemoryScope
	return (scope == "all" || scope == key.Scope) && (key.Scope == "user" && key.Workspace == "" ||
		key.Scope == "workspace" && key.Workspace == goal.Spec.Template.Workspace)
}

func (e *Engine) prepareGoalReflectionLocked(goal Goal, op GoalOperation) (GoalOperation, error) {
	if err := goalMemoryLearningLocked(e.memoryLineageLocked(), e.Memory, e.ctx, goal.ID); err != nil {
		return op, err
	}
	var reflection GoalReflectOperation
	if err := decodeRunTool(op.Payload, &reflection); err != nil {
		return op, err
	}
	if len(reflection.Targets) > 16 || len(reflection.Sources) == 0 && !reflection.AAR || len(reflection.Sources) > 16 {
		return op, ErrInvalid
	}
	allowed := map[memory.Source]bool{}
	targets := []memory.Entry{}
	seen := map[memory.Key]bool{}
	for _, target := range reflection.Targets {
		if seen[target.Key] || !goalMemoryScope(goal, target.Key) {
			return op, fmt.Errorf("%w: reflection target scope or identity", ErrInvalid)
		}
		seen[target.Key] = true
		entry, err := e.Memory.Get(target.Key)
		if err != nil {
			return op, err
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return op, err
		}
		if entry.Revision != target.Revision || fmt.Sprintf("%x", sha256.Sum256(raw)) != target.SHA256 {
			return op, fmt.Errorf("%w: reflection target changed before admission", memory.ErrConflict)
		}
		targets = append(targets, entry)
	}
	if reflection.AAR && memoryCaller(Run{}, goal.Spec.Template) == "owner" && goal.Spec.Template.MemoryScope != "" {
		query := memory.Query{Scope: goal.Spec.Template.MemoryScope, IncludeInactive: true, At: e.now()}
		if query.Scope != "user" {
			query.Workspace = goal.Spec.Template.Workspace
		}
		snapshot, err := e.Memory.Search(query)
		if err != nil {
			return op, err
		}
		added, err := goals.AARSelfTargets(snapshot.Entries, seen, query.At)
		if err != nil {
			return op, err
		}
		for _, entry := range added {
			raw, err := json.Marshal(entry)
			if err != nil {
				return op, err
			}
			reflection.Targets = append(reflection.Targets, GoalMemoryTarget{
				Key: entry.Key, Revision: entry.Revision, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)),
			})
			targets = append(targets, entry)
		}
	}
	for _, entry := range targets {
		if entry.Metadata != nil {
			for _, source := range entry.Metadata.Sources {
				allowed[sourceIdentity(source)] = true
			}
		}
	}
	sources := []MemorySourceRecord{}
	for _, source := range reflection.Sources {
		owned := source.IntentID == goal.Intent.Change.ID && source.Revision == goal.Intent.Revision && source.SHA256 == goal.Intent.SHA256 && source.Workspace == goal.Spec.Template.Workspace
		if source.RunID != "" {
			_, _, err := e.recovery.goalRuns(e.runs)(goal, RunID(source.RunID))
			owned = err == nil
		}
		if !owned && !allowed[sourceIdentity(source)] {
			return op, fmt.Errorf("%w: reflection source is outside its admitted evidence", ErrInvalid)
		}
		resolved, err := memorySourceLocked(e.sourceFactsLocked, e.ctx, source)
		if err != nil {
			return op, err
		}
		if err := checkMemoryLearningLocked(e.memoryLineageLocked().walk(e.ctx, e.Memory), e.sourceFactsLocked, memory.Change{Metadata: &memory.Metadata{Sources: []memory.Source{source}}}); err != nil {
			return op, err
		}
		sources = append(sources, resolved)
	}
	data, err := json.Marshal(struct {
		Sources []MemorySourceRecord `json:"sources"`
		Targets []memory.Entry       `json:"targets"`
	}{sources, targets})
	if err != nil {
		return op, err
	}
	if reflection.AAR {
		if goal.Completion == nil {
			var latest Run
			for _, active := range e.runs {
				run, _ := active.journal.state()
				if run.ParentRunID != "" || run.State == Running || run.Request.Goal == nil ||
					run.Request.Goal.ID != goal.ID || run.Request.Goal.Purpose == memoryReflectionPurpose {
					continue
				}
				if latest.ID == "" || run.UpdatedAt.After(latest.UpdatedAt) || run.UpdatedAt.Equal(latest.UpdatedAt) && run.ID > latest.ID {
					latest = run
				}
			}
			reflection.Request.SourceRunID, reflection.Request.SourceSequence = latest.ID, latest.Sequence
		}
		data, err = aarReferenceDataLocked(e.goals[goal.ID], e.runs, goal, sources, targets)
		if err != nil {
			return op, err
		}
	}
	if len(data) > 128<<10 {
		return op, fmt.Errorf("%w: reflection reference bundle exceeds 128 KiB", ErrInvalid)
	}
	reflection.Request.Prompt += frozenReferenceHeader + string(data)
	if _, err := ParseRequest(reflection.Request); err != nil {
		return op, err
	}
	op.Payload, err = json.Marshal(reflection)
	return op, err
}

func reflectionRecordLocked(j *goalJournal) (GoalReflectOperation, error) {
	goal := j.goal
	if goal.Memory == nil || goal.Memory.ReflectionOperationID == "" {
		return GoalReflectOperation{}, ErrConflict
	}
	for _, event := range j.events {
		if event.Goal == nil || event.Goal.Operation == nil {
			continue
		}
		op := event.Goal.Operation
		if op.ID == goal.Memory.ReflectionOperationID && op.Kind == "reflect" {
			var reflection GoalReflectOperation
			err := decodeRunTool(op.Payload, &reflection)
			return reflection, err
		}
	}
	return GoalReflectOperation{}, errors.New("original reflection operation is unavailable")
}
