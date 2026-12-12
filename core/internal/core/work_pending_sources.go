package core

import (
	"context"
	"slices"
)

type workSourcesKey struct{}

func (e *Engine) workExecutionSourcesLocked(run Run) ([]RunID, bool) {
	var admitted map[RunID]bool
	if active := e.runs[run.ID]; active != nil && active.ctx != nil {
		admitted, _ = active.ctx.Value(workSourcesKey{}).(map[RunID]bool)
	}
	ids := []RunID{}
	complete := true
	for _, id := range e.workSourceIDsLocked(run) {
		if id == run.ID || admitted[id] || e.descendantLocked(id, run.ID) {
			ids = append(ids, id)
		} else {
			complete = false
		}
	}
	return ids, complete
}

func (e *Engine) workSourceIDsLocked(run Run) []RunID {
	roots := map[RunID]bool{}
	if run.ID != "" {
		roots[run.ID] = true
	}
	refs := []WorkPendingRef{}
	if run.Request.WorkDisposition.Resume != nil {
		refs = append(refs, *run.Request.WorkDisposition.Resume)
	}
	seen := map[WorkPendingRef]bool{}
	for len(refs) != 0 {
		ref := refs[0]
		refs = refs[1:]
		if seen[ref] {
			continue
		}
		seen[ref], roots[ref.RunID] = true, true
		if original := e.runs[ref.RunID]; original != nil {
			source, _ := original.journal.state()
			if source.Request.WorkDisposition.Resume != nil {
				refs = append(refs, *source.Request.WorkDisposition.Resume)
			}
		}
		for id, active := range e.runs {
			attempt, _ := active.journal.state()
			if attempt.Request.WorkDisposition.Resume != nil && *attempt.Request.WorkDisposition.Resume == ref {
				roots[id] = true
			}
		}
	}
	ids := map[RunID]bool{}
	for id := range roots {
		ids[id] = true
	}
	for id, active := range e.runs {
		child, _ := active.journal.state()
		for root := range roots {
			if child.RootRunID == root || e.descendantLocked(id, root) {
				ids[id] = true
				break
			}
		}
	}
	for id := range ids {
		if active := e.runs[id]; active != nil {
			j := active.journal
			j.mu.Lock()
			if j.index.audit != 0 {
				event, err := j.eventLocked(j.index.audit)
				if err == nil && event.Audit != nil && event.Audit.WorkDisposition != nil {
					for _, source := range workResultSourceIDs(event.Audit.WorkDisposition) {
						ids[source] = true
					}
				}
			}
			j.mu.Unlock()
		}
	}
	out := make([]RunID, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func (e *Engine) workAdmissionSourceIDsLocked(request Request) []RunID {
	set := map[RunID]bool{}
	if request.WorkDisposition.Version != 0 {
		for _, id := range e.workSourceIDsLocked(Run{Request: request}) {
			set[id] = true
		}
	}
	if original := e.runs[e.requests[request.RequestID]]; original != nil {
		run, _ := original.journal.state()
		if run.Request.WorkDisposition.Version != 0 {
			for _, id := range e.workSourceIDsLocked(run) {
				set[id] = true
			}
		}
	}
	out := make([]RunID, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func (e *Engine) workAdmissionGrants(ctx context.Context, request Request, access WorkAccess) (map[RunID]bool, error) {
	e.mu.Lock()
	ids := e.workAdmissionSourceIDsLocked(request)
	e.mu.Unlock()
	return workGrants(ctx, ids, access)
}

func workGrants(ctx context.Context, ids []RunID, access WorkAccess) (map[RunID]bool, error) {
	grants := make(map[RunID]bool, len(ids))
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if access.Run != nil && !access.Run(id) {
			return nil, ErrWorkSourcePermission
		}
		grants[id] = true
	}
	return grants, nil
}

func workSourcesAllowed(ids []RunID, grants map[RunID]bool) bool {
	for _, id := range ids {
		if !grants[id] {
			return false
		}
	}
	return true
}

func workResultSourceIDs(result *WorkDisposition) []RunID {
	ids := map[RunID]bool{result.Final.RunID: true}
	for _, decision := range result.Decisions {
		ids[decision.Ref.RunID] = true
		if decision.Question != nil {
			ids[decision.Question.RunID] = true
		}
	}
	for _, proof := range result.Evidence {
		ids[proof.Ref.RunID] = true
		if proof.Started != nil {
			ids[proof.Started.RunID] = true
		}
	}
	if result.Resolves != nil {
		ids[result.Resolves.Item.RunID] = true
	}
	if result.Resolution != nil {
		for _, ref := range result.Resolution.Through {
			ids[ref.RunID] = true
		}
		for _, block := range result.Resolution.Blockers {
			for _, ref := range block.Refs {
				ids[ref.RunID] = true
			}
		}
		for _, repair := range result.Resolution.Repairs {
			ids[repair.Earlier.RunID], ids[repair.Later.RunID] = true, true
		}
	}
	out := make([]RunID, 0, len(ids))
	for id := range ids {
		if id != "" {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}
