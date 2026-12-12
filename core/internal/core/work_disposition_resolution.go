package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

type workResolution struct {
	check     WorkResolutionCheck
	runs      map[RunID]Run
	checks    map[string]Event
	processes map[string]Event
	events    int
	bytes     int
}

func (r *workResolution) block(code string, events ...Event) {
	block := WorkResolutionBlock{Code: code, Refs: []WorkEventRef{}}
	for _, event := range events {
		ref, err := workEventReference(event)
		if err != nil || ref.RunID == "" || ref.Sequence == 0 {
			code = "evidence_incomplete"
			continue
		}
		block.Refs = append(block.Refs, ref)
	}
	block.Code = code
	if slices.ContainsFunc(r.check.Blockers, func(prior WorkResolutionBlock) bool {
		return prior.Code == block.Code && slices.Equal(prior.Refs, block.Refs)
	}) {
		return
	}
	if len(r.check.Blockers) >= 63 {
		if len(r.check.Blockers) == 63 {
			r.check.Blockers = append(r.check.Blockers, WorkResolutionBlock{"evidence_incomplete", []WorkEventRef{}})
		}
		return
	}
	r.check.Blockers = append(r.check.Blockers, block)
}

func (r *workResolution) repair(kind string, earlier, later Event) {
	if len(r.check.Repairs) >= 64 {
		r.block("evidence_incomplete")
		return
	}
	before, firstErr := workEventReference(earlier)
	after, lastErr := workEventReference(later)
	if firstErr != nil || lastErr != nil {
		r.block("evidence_incomplete")
		return
	}
	r.check.Repairs = append(r.check.Repairs, WorkRepairRef{kind, before, after})
}

func (r *workResolution) child(parent RunID, child RunID) {
	run, found := r.runs[child]
	if !found || run.ParentRunID != parent {
		r.block("evidence_incomplete")
	}
}

func (e *Engine) workResolutionLocked(run Run, final Event, result *WorkDisposition, audit *CompletionAudit) *WorkResolutionCheck {
	state := workResolution{check: WorkResolutionCheck{State: "pending",
		Blockers: []WorkResolutionBlock{}, Repairs: []WorkRepairRef{}, Through: []WorkEventRef{}},
		runs: map[RunID]Run{}, checks: map[string]Event{}, processes: map[string]Event{}}
	if _, err := e.workPendingItemLocked(*run.Request.WorkDisposition.Resume); err != nil {
		state.block("evidence_incomplete")
	}
	ids, authorized := e.workExecutionSourcesLocked(run)
	if !authorized {
		state.block("evidence_incomplete")
	}
	if len(ids) > maxRecoveryRuns {
		state.block("evidence_incomplete")
		return &state.check
	}
	for _, id := range ids {
		active := e.runs[id]
		if active == nil || e.quarantinedRunLocked(id) {
			state.block("evidence_incomplete")
			continue
		}
		source, _ := active.journal.state()
		if source.Request.Workspace != run.Request.Workspace {
			state.block("evidence_incomplete")
			continue
		}
		state.runs[id] = source
		if source.State == Running && id != run.ID {
			state.block("descendant_unsettled")
		}
	}
	slices.SortFunc(ids, func(a, b RunID) int {
		x, y := state.runs[a], state.runs[b]
		if order := x.CreatedAt.Compare(y.CreatedAt); order != 0 {
			return order
		}
		if a < b {
			return -1
		}
		if a > b {
			return 1
		}
		return 0
	})
	for _, id := range ids {
		if _, found := state.runs[id]; !found {
			continue
		}
		events, err := e.workEventsLocked(id)
		if err != nil {
			state.block("evidence_incomplete")
			continue
		}
		if id == run.ID {
			for len(events) > 0 && events[len(events)-1].Sequence > final.Sequence {
				events = events[:len(events)-1]
			}
		}
		for _, event := range events {
			raw, err := json.Marshal(event)
			if err != nil {
				state.block("evidence_incomplete")
				return &state.check
			}
			state.events++
			state.bytes += len(raw)
		}
		if len(events) == 0 || state.events > maxRecoveryEvents || state.bytes > maxRecoveryBytes {
			state.block("evidence_incomplete")
			return &state.check
		}
		ref, err := workEventReference(events[len(events)-1])
		if err != nil {
			state.block("evidence_incomplete")
			return &state.check
		}
		state.check.Through = append(state.check.Through, ref)
		state.inspect(state.runs[id], events, id == run.ID)
	}
	observedProcesses := map[string]processes.Record{}
	if e.Processes != nil {
		for _, process := range e.Processes.List() {
			if _, owned := state.runs[RunID(process.Owner.RunID)]; !owned {
				continue
			}
			observedProcesses[process.ID] = process
			if process.State == processes.Running {
				state.block("process_unsettled")
			} else if process.State != processes.Completed || process.ExitCode == nil || *process.ExitCode != 0 {
				state.block("external_effect_unresolved")
			}
		}
	}
	for id, started := range state.processes {
		process, found := observedProcesses[id]
		if !found || process.Owner.RunID != started.Process.Owner.RunID ||
			process.Owner.Workspace != started.Process.Owner.Workspace ||
			!reflect.DeepEqual(process.Request, started.Process.Request) || process.Sequence < started.Process.Sequence {
			state.block("process_unsettled", started)
		}
	}
	if audit != nil && (len(audit.Findings) != 0 || len(audit.Problems) != 0) {
		state.block("evidence_incomplete")
	}
	for _, evidence := range result.Evidence {
		if evidence.Outcome == "unknown" || evidence.Outcome == "failed" {
			state.block("evidence_incomplete")
		}
	}
	if result.Resolves != nil && len(result.Remaining) == 0 &&
		(result.Kind == "completed" || result.Kind == "answered") && len(state.check.Blockers) == 0 {
		state.check.State = "reported_resolved"
	}
	return &state.check
}

func (r *workResolution) browserCheck(event Event, events []Event) {
	action := event.BrowserAction
	if action == nil {
		r.block("evidence_incomplete", event)
		return
	}
	check := action.Layout
	if check == nil {
		check = action.Contrast
	}
	if check == nil {
		return
	}
	var target struct {
		URL  string `json:"url"`
		View struct {
			Size   string  `json:"size"`
			Width  int     `json:"width"`
			Height int     `json:"height"`
			Scale  float64 `json:"device_scale"`
			Mobile bool    `json:"mobile"`
			Theme  string  `json:"theme"`
		} `json:"view"`
		Refs []string `json:"refs"`
	}
	delivered := 0
	for _, reply := range events {
		if reply.Sequence > event.Sequence && reply.Message != nil && reply.Message.Role == provider.ToolRole &&
			reply.Message.ToolCallID == action.ToolCallID && !reply.Message.IsError &&
			fmt.Sprintf("%x", sha256.Sum256([]byte(reply.Message.Content))) == check.SHA256 {
			if json.Unmarshal([]byte(reply.Message.Content), &target) != nil {
				r.block("evidence_incomplete", event)
				return
			}
			delivered++
		}
	}
	if delivered != 1 || target.URL != action.URL || target.View.Width <= 0 ||
		target.View.Height <= 0 || target.View.Scale <= 0 || target.View.Size == "" {
		r.block("evidence_incomplete", event)
		return
	}
	var arguments map[string]json.RawMessage
	if json.Unmarshal(action.Arguments, &arguments) != nil {
		r.block("evidence_incomplete", event)
		return
	}
	raw, err := json.Marshal(arguments)
	if err != nil {
		r.block("evidence_incomplete", event)
		return
	}
	key := fmt.Sprintf("%s\x00%s\x00%s\x00%x\x00%s", action.Caller, action.Action, action.URL, sha256.Sum256(raw), digest(target))
	passes := check.Pass && check.Checked > 0 && action.Error == "" &&
		!slices.ContainsFunc(check.Items, func(item BrowserCheckItem) bool { return item.Kind == "undetermined" })
	if prior, found := r.checks[key]; found {
		ref, err := workEventReference(prior)
		if err != nil {
			r.block("evidence_incomplete", prior)
		} else {
			r.check.Blockers = slices.DeleteFunc(r.check.Blockers, func(block WorkResolutionBlock) bool {
				return block.Code == "check_result_unresolved" && slices.Equal(block.Refs, []WorkEventRef{ref})
			})
			if passes {
				r.repair("check_result", prior, event)
			}
		}
	}
	if passes {
		delete(r.checks, key)
	} else {
		r.block("check_result_unresolved", event)
		r.checks[key] = event
	}
}
