package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/gate"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

type runTools struct {
	engine *Engine
	run    Run
}

func (r runTools) loopTool(ctx context.Context, call provider.ToolCall) (string, error) {
	var event Event
	var recalled *BriefResearch
	switch call.Name {
	case "set_brief":
		brief := looprules.Brief{FilesEstimate: -1}
		if err := decodeToolCall(call, &brief); err != nil {
			return "", err
		}
		if err := validTrialBrief(r.run, brief); err != nil {
			return "", fmt.Errorf("%w: %s: %v", tools.ErrArguments, call.Name, err)
		}
		facts, err := briefResearch(ctx, r, &brief)
		if err != nil {
			return "", err
		}
		event = Event{Kind: "brief", Brief: &brief}
		recalled = facts
		if facts != nil {
			header := *facts
			header.Lessons, header.Corrections = nil, nil
			event.BriefResearch = &header
		}
	case "set_todo":
		var input struct {
			Items []looprules.Todo `json:"items"`
		}
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		event = Event{Kind: "todo", Purpose: "checklist_steps", Todo: input.Items}
	default:
		return "", tools.ErrArguments
	}
	j, err := r.activeJournal()
	if err != nil {
		return "", err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if j.run.State != Running {
		return "", ErrConflict
	}
	if output, err := recordLoopToolLocked(j, event); err != nil {
		return output, err
	}
	if event.Brief != nil {
		if err := recordWaiverLocked(j, researchRequirements(j).Waiver); err != nil {
			return "", err
		}
		req, next := studyTeamLocked(j)
		if req.NeedsRead {
			next = strings.TrimSpace(next + " Read the research sources this brief needs before the first file change (two distinct pages for a feature or a new product); a change made before them is refused.")
			if len(event.Brief.Unfamiliar) != 0 {
				next = strings.TrimSpace(next + " Before changing files or giving your final answer, read a source about an unfamiliar topic in this brief. Search results are candidates, not source content.")
			}
		}
		if event.Brief.GoalID != "" {
			req.NeedsInterview = j.index.loop.offered && !j.run.Request.unattended() && len(j.index.loop.open) > 0
			if req.NeedsInterview {
				next = strings.TrimSpace("Ask one unresolved choice with ask_user before its dependent work; independent changes may proceed. " + next)
			}
		} else if req.NeedsInterview {
			next = strings.TrimSpace(interviewNext + " " + next)
		}
		return encodeRunTool(struct {
			Saved    bool                   `json:"saved"`
			Plan     LoopPlan               `json:"loop_plan"`
			Research looprules.Requirements `json:"research"`
			Next     string                 `json:"next,omitempty"`
			Recall   *BriefResearch         `json:"recall,omitempty"`
		}{true, j.index.loop.plan, req, next, recalled}, nil)
	}
	return `{"saved":true}`, nil
}

type loopIndex struct {
	steps      checklistIndex
	stopRounds int
	interviewIndex
	researchIndex
	files                       map[string]struct{}
	brief                       uint64
	kind                        looprules.Kind
	hasPage                     bool
	empty, missingNoticed, grew bool
	todos                       int
	plan                        LoopPlan
}

func appliedPath(ev Event) string {
	if ev.Kind == "file_write_finished" && ev.File != nil && ev.File.Outcome == "applied" {
		return ev.File.Path
	}
	return ""
}

func (l *loopIndex) observe(ev Event) {
	observeChecklist(l, ev)
	l.researchIndex.observe(ev)
	switch {
	case ev.Kind == "hook_stop_round":
		l.stopRounds++
	case ev.Sequence == 1 && ev.WorkspaceEntry != nil:
		l.empty = ev.WorkspaceEntry.Kind == "empty"
	case ev.Kind == "brief" && ev.Brief != nil:
		l.brief = ev.Sequence
		l.kind, l.hasPage = ev.Brief.Kind, strings.TrimSpace(ev.Brief.PlanPage) != ""
	case ev.Kind == "todo":
		l.todos = len(ev.Todo)
	case ev.Kind == "brief_required":
		l.missingNoticed = true
	case ev.Kind == "loop_growth_noticed":
		l.grew = false
	}
	if path := appliedPath(ev); path != "" {
		if l.files == nil {
			l.files = make(map[string]struct{})
		}
		l.files[path] = struct{}{}
	}
	if ev.LoopPlan != nil {
		l.plan = *ev.LoopPlan
		l.grew = appliedPath(ev) != ""
	}
}

func lastBriefLocked(j *journal) (*looprules.Brief, error) {
	if j.index.loop.brief == 0 {
		return nil, nil
	}
	ev, err := j.eventLocked(j.index.loop.brief)
	return ev.Brief, err
}

func appendLoopEventLocked(j *journal, ev Event) error {
	l := &j.index.loop
	path := appliedPath(ev)
	_, repeat := l.files[path]
	if j.run.Request.Loop.Version == 1 && (ev.Brief != nil || path != "" && !repeat && l.plan.Size != looprules.Large) {
		b := ev.Brief
		if b == nil {
			var err error
			if b, err = lastBriefLocked(j); err != nil {
				return err
			}
		}
		if b != nil {
			files := slices.Collect(maps.Keys(l.files))
			if path != "" {
				files = append(files, path)
			}
			r := looprules.Decide(looprules.Inputs{Brief: *b, WrittenFiles: files,
				EmptyFolder: l.empty && b.Kind == looprules.Change, ReadBudget: j.run.Request.Loop.Reads})
			plan := LoopPlan{Size: r.Size, MinTodos: r.MinTodos, NeedsPlanPage: r.AllowsChanges && r.NeedsPlanPage}
			if ev.Brief != nil || plan != l.plan {
				ev.LoopPlan = &plan
			}
		}
	}
	stored, err := j.appendLocked(ev)
	if err == nil && j.run.Request.Loop.Version == 1 && path != "" && !l.manifestNudged && looprules.Decide(looprules.Inputs{Brief: l.briefInput.Brief, WrittenFiles: []string{path}}).NudgeManifest {
		_, err = j.appendLocked(Event{Kind: "instruction_queued", ManifestNudge: true, Instruction: &Instruction{RequestID: fmt.Sprintf("manifest-%d", stored.Sequence), Text: "A dependency manifest changed. If it introduces an unfamiliar dependency, update the brief."}})
	}
	return err
}

func checkLoopLocked(j *journal, grant registry.Grant, target ...string) error {
	l := &j.index.loop
	if l.brief == 0 {
		if !l.missingNoticed {
			if _, err := j.appendLocked(Event{Kind: "brief_required"}); err != nil {
				return err
			}
			return fmt.Errorf("%w: use set_brief before changing files or running commands, then retry", tools.ErrPermission)
		}
		goal := boundedAdmissionText(strings.TrimSpace(j.run.Request.Prompt))
		if goal == "" {
			goal = "Complete the requested change"
		}
		b := &looprules.Brief{Kind: looprules.Change, Goal: goal, ForWhom: "the requester",
			OpenChoices: slices.Sorted(maps.Keys(l.open)),
			DoneWhen:    []string{"The requested change is present and checked"}, FilesEstimate: max(3, len(l.files)), Scale: fallbackBriefScale(l.empty)}
		if err := appendLoopEventLocked(j, Event{Kind: "brief", Brief: b, Text: "Engine default after two attempts without a brief."}); err != nil {
			return err
		}
		if !l.plan.NeedsPlanPage {
			return fmt.Errorf("%w: the engine filed a default brief; retry the call or revise it with set_brief", tools.ErrPermission)
		}
		return fmt.Errorf("%w: the engine filed a default brief; add a plan_page with set_brief, then retry", tools.ErrPermission)
	}
	if grant == registry.WriteGrant && l.kind != looprules.Change {
		return fmt.Errorf("%w: a %s brief allows investigation, not file changes", tools.ErrPermission, l.kind)
	}
	if b := l.briefInput.Brief; b.GoalID != "" {
		if id := b.BlockingChoice(l.open, target); id != "" {
			return fmt.Errorf("%w: ask_user needs an answer for choice_id %q before this change", tools.ErrPermission, id)
		}
	} else if err := interviewGateLocked(j); err != nil {
		return err
	}
	if l.plan.NeedsPlanPage && !l.hasPage {
		return fmt.Errorf("%w: this is a large change; use set_brief with a plan_page, then retry", tools.ErrPermission)
	}
	if grant == registry.WriteGrant && l.grew && l.todos < l.plan.MinTodos {
		if _, err := j.appendLocked(Event{Kind: "loop_growth_noticed"}); err != nil {
			return err
		}
		return fmt.Errorf("%w: the change grew; update the brief and use set_todo with at least %d steps before finishing, then retry", tools.ErrPermission, l.plan.MinTodos)
	}
	return researchGateLocked(j)
}

func (r runTools) checkLoop(ctx context.Context, call provider.ToolCall, grant registry.Grant) error {
	if check := r.engine.config.CheckRules; check != nil {
		if err := check(ctx, r.run.ID, call, grant); err != nil {
			return err
		}
	}
	if grant == registry.NoGrant && !lookupTool(call) {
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
	if call.Name == "undo_changes" {
		return nil
	}
	if grant == registry.NoGrant {
		return reserveLookupLocked(j, call)
	}
	switch call.Name {
	case "write_file", "edit_file", "append_file":
		var args struct{ Path string }
		if json.Unmarshal(call.Arguments, &args) == nil {
			scope, _ := tools.NormalizeWriteScope([]string{args.Path})
			return checkLoopLocked(j, grant, scope...)
		}
	}
	return checkLoopLocked(j, grant)
}

func toolResultMessage(callID, output string, toolErr error) (provider.Message, error) {
	result := provider.Message{Role: provider.ToolRole, ToolCallID: callID, Content: output}
	if toolErr == nil {
		return result, nil
	}
	result.IsError = true
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(output), &fields) == nil && fields != nil {
		value, err := json.Marshal(toolErr.Error())
		if err != nil {
			return result, err
		}
		fields["tool_error"] = value
		encoded, err := json.Marshal(fields)
		if err != nil {
			return result, err
		}
		result.Content = string(encoded)
	} else {
		result.Content += "\nTool error: " + toolErr.Error()
	}
	return result, nil
}

func taskDefinitions(run Run, lead *GoalGrants) []provider.Tool {
	q := run.Request
	write, exec, mem := q.AllowWrite, q.AllowExec, q.AllowMemoryWrite
	if q.Mode == "plan" && lead != nil {
		write, exec, mem = lead.Write, lead.Exec, lead.MemoryWrite
	}
	tokens := q.MaxTokens
	if tokens == 0 {
		tokens = MaxOutputTokens
	}
	return runtools.TaskDefinitions(runtools.TaskView{
		MaxTasks: q.MaxTasks, MaxTokens: tokens, TurnBound: q.TurnBound(),
		Timeout: q.TimeoutSeconds(), DefaultTimeout: min(RunTimeoutDefault, q.TimeoutSeconds()),
		Loop: q.Loop.Version == 1, Child: run.ParentRunID != "", CanDelegate: run.Depth < 2,
		CanWork: q.Mode != "plan" || lead != nil, HasGoal: q.Goal != nil,
		HasMemory: q.MemoryScope != "", UnlimitedTurns: q.MaxTurns == 0 && q.TaskTurns == 0,
		Write: write, Exec: exec, MemoryWrite: mem, ModelSlots: slices.Sorted(maps.Keys(q.TaskModelSlots)),
	})
}

func inputDefinitions(q Request) []provider.Tool {
	if q.Goal == nil {
		return []provider.Tool{inputDefinition}
	}
	return nil
}

func evidenceFileDefinitions(q Request) []provider.Tool {
	if q.Goal != nil || q.Evidence != nil {
		return []provider.Tool{evidenceFileDefinition}
	}
	return nil
}

func evidenceManifestDefinitions(q Request) []provider.Tool {
	if q.SourceRunID != "" || q.Evidence != nil && q.Evidence.GraphPlan != nil || q.AllowExec && q.Evidence == nil {
		return []provider.Tool{evidenceManifestDefinition}
	}
	return nil
}

func (r boundRunTools) invoke(ctx context.Context, call provider.ToolCall, turn *modelTurn) (gate.Result, error) {
	if turn != nil && call.MalformedArguments == nil && !turn.offered[call.Name] && r.HasHandler(call.Name) {
		return gate.Result{Call: call}, fmt.Errorf("%w: tool %q is not available in this turn", tools.ErrArguments, call.Name)
	}
	q := r.run.Request
	if maskRun(q) && (call.Name == "browser_act" || call.Name == "browser_open" || call.Name == "show_in_browser") {
		if publicActs(q) && call.Name == "browser_act" {
			checked := new(browser.Impact)
			ctx = context.WithValue(ctx, checkedBrowserTarget{}, checked)
			previous := r.gate.Ports.Assess
			r.gate.Ports.Assess = func(ctx context.Context, effective provider.ToolCall) tools.Assessment {
				if !r.maskedPage() {
					return previous(ctx, effective)
				}
				var req browser.ActRequest
				if json.Unmarshal(effective.Arguments, &req) == nil {
					if i, err := r.engine.Browser.Impact(ctx, q.Workspace, string(r.run.ID), req); err == nil {
						*checked = i
						return i.Assessment()
					}
				}
				*checked = browser.Impact{}
				return tools.Assessment{}
			}
		}
		safe := browserJournalCall(call, r.maskedPage())
		if !bytes.Equal(safe.Arguments, call.Arguments) || safe.MalformedArguments != call.MalformedArguments {
			r.gate.Ports.Run = privateBrowserHandler(r.gate.Ports.Run, call, safe)
			call = safe
		}
	}
	return r.gate.Invoke(ctx, toolPolicy(ctx, r.runTools, call.Name), call)
}

func (r boundRunTools) toolGate() gate.Gate {
	g := gate.Gate{Ports: gate.Ports{
		Validate: func(call provider.ToolCall) error {
			if call.Name == "run_command" && r.workspace.Policy.Exec {
				var err error
				call, _, err = r.splitCommandObservation(&r.workspace, call)
				if err != nil {
					return err
				}
			}
			return r.Validate(call)
		},
		WorkspaceGrant: r.WorkspaceGrant,
		CheckGoal:      r.goalEffect, Assess: extport.Assess(r.Bound, r.workspace.Assess), RecordActions: r.recordActions,
		AwaitApproval: r.awaitApproval,
		Claim:         func() (func(), error) { return r.engine.claimEffect(r.run) },
		PrepareCommand: func(ctx context.Context, call provider.ToolCall) (context.Context, provider.ToolCall, error) {
			executor := r.workspace
			prepared, err := r.prepareCommandObservation(ctx, &executor, call)
			return executor.WithCommandReceipts(ctx), prepared, err
		},
		Run: r.executeTool,
	}}
	bindLoopPorts(r, &g)
	return g
}

func (r boundRunTools) executeTool(ctx context.Context, call provider.ToolCall) (string, error) {
	if err := recordChecklistDispatch(r, call); err != nil {
		return "", err
	}
	output, err := r.Execute(ctx, call)
	var rejected *commandObservationError
	if errors.As(err, &rejected) {
		data, encodeErr := json.Marshal(rejected)
		return string(data), errors.Join(err, encodeErr)
	}
	return output, err
}

type ActionRecord struct {
	ToolCallID string `json:"tool_call_id"`
	tools.Action
	Handling string `json:"handling"`
}

func (r runTools) recordActions(actions []tools.Action, callID, handling string) error {
	if len(actions) == 0 {
		return nil
	}
	r.engine.mu.Lock()
	active := r.engine.runs[r.run.ID]
	r.engine.mu.Unlock()
	if active == nil {
		return fmt.Errorf("%w: run %s is not active", ErrConflict, r.run.ID)
	}
	for _, action := range actions {
		record := ActionRecord{ToolCallID: callID, Action: action, Handling: handling}
		if err := active.journal.append(Event{Kind: "action_classified", Action: &record}); err != nil {
			return err
		}
	}
	return nil
}

func (r runTools) taskSpawn(ctx context.Context, call provider.ToolCall) (string, error) {
	var input TaskRequest
	if err := decodeToolCall(call, &input); err != nil {
		return "", err
	}
	run, err := r.engine.Delegate(ctx, r.run.ID, input)
	return encodeRunTool(run, err)
}

func (r runTools) taskTeam(ctx context.Context, call provider.ToolCall) (string, error) {
	var input TeamRequest
	if err := decodeToolCall(call, &input); err != nil {
		return "", err
	}
	receipt, err := r.engine.DelegateTeam(ctx, r.run.ID, input)
	if errors.As(err, new(*TaskSlotRefusal)) {
		return encodeRunTool(receipt, err)
	}
	data, encodeErr := json.Marshal(receipt)
	return string(data), errors.Join(err, encodeErr)
}

func (r runTools) taskGraph(ctx context.Context, call provider.ToolCall) (string, error) {
	var input GraphRequest
	if err := decodeToolCall(call, &input); err != nil {
		return "", err
	}
	receipt, err := r.engine.SubmitGraph(ctx, r.run.ID, input)
	return encodeRunTool(receipt, err)
}

func (r runTools) graphTool(action func(context.Context, RunID, string) (GraphView, error)) runtools.Handler {
	return func(ctx context.Context, call provider.ToolCall) (string, error) {
		var input struct {
			ID string `json:"id"`
		}
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		return encodeRunTool(action(ctx, r.run.ID, input.ID))
	}
}

func (r runTools) taskList(ctx context.Context, call provider.ToolCall) (string, error) {
	var empty struct{}
	if err := decodeToolCall(call, &empty); err != nil {
		return "", err
	}
	list, err := r.engine.Tasks(r.run.ID)
	return encodeRunTool(list, err)
}

func (r runTools) taskSend(ctx context.Context, call provider.ToolCall) (string, error) {
	var input TaskMessageRequest
	if err := decodeToolCall(call, &input); err != nil {
		return "", err
	}
	receipt, err := r.engine.MessageTask(ctx, r.run.ID, input)
	return encodeRunTool(receipt, err)
}

type taskIDArgument struct {
	ID RunID `json:"id"`
}

func (r runTools) taskCancel(ctx context.Context, call provider.ToolCall) (string, error) {
	var input taskIDArgument
	if err := decodeToolCall(call, &input); err != nil {
		return "", err
	}
	if err := r.engine.CancelTask(ctx, r.run.ID, input.ID); err != nil {
		return "", err
	}
	return `{"cancel_requested":true}`, nil
}

func (r runTools) taskStatus(wait bool) runtools.Handler {
	return func(ctx context.Context, call provider.ToolCall) (string, error) {
		var input taskIDArgument
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		result, err := r.engine.TaskStatus(ctx, r.run.ID, input.ID, wait)
		data, err := encodeRunTool(result, err)
		if err == nil && wait && result.Run.State != Completed && !result.PersonMessageWaiting {
			err = fmt.Errorf("delegated run %s is %s: %s", result.Run.ID, result.Run.State, result.Run.Error)
		}
		return data, err
	}
}

func decodeToolCall[T any](call provider.ToolCall, target *T) error {
	if err := tools.CheckArgumentNames(call.Arguments, target); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return decodeRunTool(call.Arguments, target)
}

func decodeRunTool[T any](data []byte, target *T) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return ErrInvalid
	}
	return nil
}

func encodeRunTool[T any](value T, err error) (string, error) {
	var refusal *TaskSlotRefusal
	if errors.As(err, &refusal) {
		data, marshalErr := json.Marshal(refusal)
		if marshalErr != nil {
			return "", errors.Join(err, marshalErr)
		}
		return string(data), err
	}
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(value)
	return string(data), err
}
