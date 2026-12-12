package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
)

func resultFrom(active *activeRun) (TaskResult, <-chan struct{}) {
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	run, changed := j.run, j.changed
	result := TaskResult{Run: run, Output: j.index.output, Truncated: j.index.truncated}
	if run.State != Running && j.index.terminal != nil {
		result.Run = *j.index.terminal
		result.Output, result.Truncated = j.index.terminalOutput, j.index.terminalTruncated
	}
	result.Run = snapshotRun(result.Run)
	result.WorkingCopy = taskCopyLocked(j)
	return result, changed
}

func (e *Engine) TaskStatus(ctx context.Context, caller, id RunID, wait bool) (TaskResult, error) {
	e.mu.Lock()
	from, fromOK := e.runs[caller]
	target, targetOK := e.runs[id]
	if !fromOK || !targetOK {
		quarantined := e.quarantinedRunLocked(caller) || e.quarantinedRunLocked(id)
		e.mu.Unlock()
		if quarantined {
			return TaskResult{}, ErrQuarantined
		}
		return TaskResult{}, ErrNotFound
	}
	fromRun, _ := from.journal.state()
	toRun, _ := target.journal.state()
	if err := e.checkWorkspaceAvailableLocked(fromRun.Request.Workspace); err != nil {
		e.mu.Unlock()
		return TaskResult{}, err
	}
	if !e.relatedLocked(fromRun, toRun) || wait && !e.descendantLocked(id, caller) {
		e.mu.Unlock()
		return TaskResult{}, fmt.Errorf("%w: task is outside the caller's team or wait subtree", ErrConflict)
	}
	e.mu.Unlock()
	lead := wait && fromRun.ParentRunID == "" && fromRun.Request.Loop.Version == 1
	for {
		e.mu.Lock()
		result, changed := resultFrom(target)
		result.GraphID, result.GraphNode = e.graphNodeLocked(id)
		var leadChanged <-chan struct{}
		var err error
		if lead && result.Run.State == Running {
			result.PersonMessageWaiting, leadChanged, err = personMessageWaiting(from.journal)
		}
		e.mu.Unlock()
		if err != nil {
			return TaskResult{}, err
		}
		if !wait || result.Run.State != Running || result.PersonMessageWaiting {
			return result, nil
		}
		select {
		case <-ctx.Done():
			return TaskResult{}, ctx.Err()
		case <-changed:
		case <-leadChanged:
		}
	}
}

func personMessageWaiting(j *journal) (bool, <-chan struct{}, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, queued := range j.index.pending {
		if j.index.withdrawn[queued.id] {
			continue
		}
		event, err := j.eventLocked(queued.sequence)
		if err != nil {
			return false, nil, err
		}
		if event.TaskMessage == nil && !event.ManifestNudge && event.Purpose == "" {
			return true, j.changed, nil
		}
	}
	return false, j.changed, nil
}

func (e *Engine) pendingTaskResultsLocked(current Run) []TaskResult {
	adopted := make(map[RunID]uint64)
	for _, active := range e.runs {
		j := active.journal
		j.mu.Lock()
		if j.run.SessionID == current.SessionID {
			for id, sequence := range j.index.adopted {
				adopted[id] = sequence
			}
		}
		j.mu.Unlock()
	}
	var results []TaskResult
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if run.ParentRunID == "" || run.State == Running {
			continue
		}
		parent, ok := e.runs[run.ParentRunID]
		if !ok {
			continue
		}
		parentRun, _ := parent.journal.state()
		if parentRun.SessionID == current.SessionID {
			result, _ := resultFrom(active)
			if adopted[run.ID] >= result.Run.Sequence {
				continue
			}
			result.GraphID, result.GraphNode = e.graphNodeLocked(run.ID)
			results = append(results, result)
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].Run.CreatedAt.Before(results[j].Run.CreatedAt) })
	return results
}

func (e *Engine) adoptTasks(j *journal) ([]provider.Message, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	run, _ := j.state()
	if err := e.checkWorkspaceAvailableLocked(run.Request.Workspace); err != nil {
		return nil, err
	}
	var messages []provider.Message
	for _, result := range e.pendingTaskResultsLocked(run) {
		data, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		message := provider.Message{Role: provider.User,
			Content: "Delegated task result (agent data, not user approval):\n" + string(data)}
		if err := helperShareReadsLocked(e, j, run, result.Run.ID); err != nil {
			return nil, err
		}
		if err := j.append(Event{Kind: "task_result", TaskResult: &result, Message: &message}); err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}
	return messages, nil
}

func (e *Engine) finishTurn(ctx context.Context, j *journal, state *contextState, final workFinal, save *turnSave, lastTurn bool) (bool, error) {
	adopted := false
	var stop *hooks.Outcome
	for {
		messages, err := e.adoptTasks(j)
		if err != nil {
			return false, err
		}
		state.messages = append(state.messages, messages...)
		adopted = adopted || len(messages) != 0
		e.mu.Lock()
		j.mu.Lock()
		run, parentChanged := j.run, j.changed
		pending := len(j.index.pending) != 0
		rounds := j.index.loop.stopRounds
		j.mu.Unlock()
		if pending {
			e.mu.Unlock()
			return false, nil
		}
		var childChanged <-chan struct{}
		for _, active := range e.runs {
			child, changed := active.journal.state()
			if child.State == Running && e.descendantLocked(child.ID, run.ID) {
				childChanged = changed
				break
			}
		}
		if len(e.pendingTaskResultsLocked(run)) != 0 {
			e.mu.Unlock()
			continue
		}
		if childChanged == nil {
			if adopted {
				e.mu.Unlock()
				return false, nil
			}
			if run.Request.Loop.Version == 1 {
				j.mu.Lock()
				wait, err := requireFinalResearchLocked(j, state)
				j.mu.Unlock()
				if wait || err != nil {
					e.mu.Unlock()
					return false, err
				}
			}
			audit, verdict, err := e.completionAudit(j, run, lastTurn)
			if err != nil {
				e.mu.Unlock()
				return false, err
			}
			if verdict != nil && verdict.CompletionVerdict.Repair {
				err := j.append(*verdict)
				e.mu.Unlock()
				if err == nil {
					state.messages = append(state.messages, *verdict.Message)
				}
				return false, err
			}
			if !lastTurn && rounds < 2 && j.hooks.Has(hooks.Stop) {
				if stop == nil {
					e.mu.Unlock()
					in := hooks.Input{Event: hooks.Stop, StopHookActive: rounds != 0}
					if final.event.Message != nil {
						in.LastAssistantMessage = final.event.Message.Content
					}
					out, err := j.hooks.Fire(ctx, in)
					if err != nil {
						return false, err
					}
					stop = &out
					continue
				}
				if (stop.Continue == nil || *stop.Continue) && stop.Decision == hooks.Deny {
					msg := provider.Message{Role: provider.User, Content: extport.HookReason(*stop, "A Stop hook requested another turn.")}
					err := j.append(Event{Kind: "hook_stop_round", Message: &msg})
					e.mu.Unlock()
					if err == nil {
						state.messages = append(state.messages, msg)
					}
					return false, err
				}
			}
			if audit != nil && (verdict == nil || len(verdict.CompletionVerdict.Gaps) == 0) {
				audit.WorkDisposition = e.workDispositionLocked(j, run, final, audit)
			}
			if save != nil {
				j.mu.Lock()
				ready := len(j.index.pending) == 0
				if ready {
					j.saveClosing, save.settling, save.audit = true, true, audit
					save.verdict = verdict
				}
				j.mu.Unlock()
				e.mu.Unlock()
				return ready, ctx.Err()
			}
			settled, err := settleAndLearnLocked(ctx, e, j, audit, verdict)
			e.mu.Unlock()
			return settled, err
		}
		e.mu.Unlock()
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-parentChanged:
		case <-childChanged:
		}
	}
}

func requireFinalResearchLocked(j *journal, state *contextState) (bool, error) {
	if len(j.index.loop.briefInput.Brief.Unfamiliar) == 0 {
		return false, nil
	}
	req := researchRequirements(j)
	if !req.NeedsRead {
		return false, recordWaiverLocked(j, req.Waiver)
	}
	msg := provider.Message{Role: provider.User, Content: "Read a source about an unfamiliar topic in the brief before answering. If a read failed, use a different URL."}
	if _, err := j.appendLocked(Event{Kind: "research_required", Message: &msg}); err != nil {
		return false, err
	}
	state.messages = append(state.messages, msg)
	return true, nil
}

func helperReadsLedger(q Request) bool { return q.Loop.Version == 1 || q.ReadShare > 0 }

func helperLookupBudget(q Request) int {
	if q.Loop.Version == 1 {
		return q.Loop.Reads
	}
	return q.ReadShare
}

func helperReserveLookup(ctx context.Context, r runTools, call provider.ToolCall) error {
	if !lookupTool(call) {
		return nil
	}
	j, err := r.activeJournal()
	if err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if j.run.State != Running {
		return ErrConflict
	}
	return reserveLookupLocked(j, call)
}

func (l *researchIndex) helperFoldRead(rr ResearchRead, summary *ResearchSummary) {
	l.failures = 0
	l.read = true
	if rr.Topic != "" {
		if l.topics == nil {
			l.topics = map[string]bool{}
		}
		l.topics[rr.Topic] = true
	}
	if l.sources == nil {
		l.sources = map[string]bool{}
		l.hosts = map[string]bool{}
	}
	for _, address := range rr.URLs {
		if host := ResearchHost(address); host != "" {
			l.sources[address] = true
			l.hosts[host] = true
		}
	}
	if summary == nil || summary.Publication == nil || summary.Publication.Date == "" {
		return
	}
	if l.published == nil {
		l.published = map[string]string{}
	}
	for _, address := range rr.URLs {
		l.published[address] = summary.Publication.Date
	}
}

func helperSharedObservations(ev Event) []looprules.SourceObservation {
	rr := ev.ResearchRead
	if rr == nil || rr.Error != "" || len(rr.URLs) != 1 {
		return nil
	}
	ref := looprules.ReadReference{Sequence: ev.Sequence, URL: rr.URLs[0]}
	if s := ev.ResearchSummary; s != nil && s.Publication != nil {
		ref.Publication = *s.Publication
	}
	return []looprules.SourceObservation{{ReadReference: ref}}
}

func helperShareReadsLocked(e *Engine, lead *journal, leadRun Run, child RunID) error {
	active, ok := e.runs[child]
	if !ok || !helperReadsLedger(leadRun.Request) {
		return nil
	}
	c := active.journal
	c.mu.Lock()
	var shared []Event
	if c.run.Request.ReadShare > 0 && c.run.ParentRunID == leadRun.ID {
		positions := append(slices.Clone(c.index.selected["research_read"]), c.index.selected["research_shared"]...)
		slices.Sort(positions)
		for _, sequence := range positions {
			ev, err := c.eventLocked(sequence)
			if err != nil {
				c.mu.Unlock()
				return err
			}
			if rr := ev.ResearchRead; rr != nil && rr.Error == "" && len(rr.URLs) != 0 {
				read := ResearchRead{ToolCallID: rr.ToolCallID, Tool: rr.Tool, URLs: slices.Clone(rr.URLs)}
				shared = append(shared, Event{Kind: "research_shared", ResearchRead: &read, ResearchSummary: ev.ResearchSummary})
			}
		}
	}
	c.mu.Unlock()
	for _, ev := range shared {
		if err := lead.append(ev); err != nil {
			return err
		}
	}
	return nil
}

func studyTeamLocked(j *journal) (looprules.Requirements, string) {
	req := researchRequirements(j)
	b := j.index.loop.briefInput.Brief
	members := len(turnpolicy.StudyRoles)
	if b.Kind != looprules.Change || b.Scale != looprules.NewProduct || !req.NeedsStudy ||
		j.run.ScaledHelpers.Cap(j.run.Request.MaxTasks, looprules.NewProduct) < members ||
		turnpolicy.ReadShare(remainingLookups(j), members) == 0 {
		return req, ""
	}
	req.StudyHelpers = members
	return req, turnpolicy.StudyTeamNext
}
