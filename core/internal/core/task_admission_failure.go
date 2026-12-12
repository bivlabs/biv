package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/tools"
)

type GraphAdmissionFailure struct {
	GraphID          string `json:"graph_id,omitempty"`
	RequestID        string `json:"request_id"`
	RequestSHA256    string `json:"request_sha256"`
	Stage            string `json:"stage"`
	Cause            string `json:"cause"`
	RetryCondition   string `json:"retry_condition"`
	ExecutionStarted bool   `json:"execution_started"`
	Fingerprint      string `json:"fingerprint,omitempty"`
	Repeated         int    `json:"repeated,omitempty"`
	Blocked          bool   `json:"blocked,omitempty"`
	ControlSequence  uint64 `json:"control_sequence,omitempty"`
}

func (e *Engine) recordGraphAdmissionFailure(j *journal, graphID string, input GraphRequest, stage string, cause error) error {
	return e.recordAdmissionFailure(j, "graph", graphID, input, input, stage, cause)
}

func (e *Engine) recordTaskAdmissionFailure(j *journal, task TaskRequest, stage string, cause error) error {
	return e.recordAdmissionFailure(j, "task", "", task, GraphRequest{RequestID: task.RequestID, Nodes: []GraphNode{{Task: task}}}, stage, cause)
}

func (e *Engine) recordTeamAdmissionFailure(j *journal, team TeamRequest, stage string, cause error) error {
	input := GraphRequest{RequestID: team.RequestID}
	for _, task := range team.Tasks {
		input.Nodes = append(input.Nodes, GraphNode{Task: task})
	}
	return e.recordAdmissionFailure(j, "team", "", team, input, stage, cause)
}

var errAdmissionNoProgress = errors.New("no admission progress")

type incompleteAdmission struct {
	error
	node, structural, observation string
}

func (e incompleteAdmission) Unwrap() error { return e.error }

func incompleteGraphBaseline(node string, obs evidence.Observation) error {
	return incompleteObservation(node, obs)
}

func incompleteObservation(node string, obs evidence.Observation) error {
	cause := fmt.Errorf("%w: incomplete command baseline: %v", ErrConflict, obs.Problems)
	if node != "" {
		cause = fmt.Errorf("%w: graph baseline for %s is incomplete: %v", ErrConflict, node, obs.Problems)
	}
	entries := slices.Clone(obs.Entries)
	for i := range entries {
		entries[i].Content = nil
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	return incompleteAdmission{
		error: cause, node: node, structural: obs.AdmissionFailure(),
		observation: fmt.Sprintf("%x", sha256.Sum256(data)),
	}
}

func (a GraphAdmissionFailure) stopError() error {
	return fmt.Errorf("%w: unchanged %s failure at %d equivalent admissions: %s. %s", errAdmissionNoProgress, a.Stage, a.Repeated, a.Cause, a.RetryCondition)
}

func (e *Engine) recordAdmissionFailure(j *journal, kind, graphID string, original any, input GraphRequest, stage string, cause error) error {
	run, _ := j.state()
	if err := goalEffectLocked(e.goals, e.closed, e.checkWorkspaceAvailableLocked, run); err != nil {
		return err
	}
	if run.State != Running || e.runs[run.ID].ctx.Err() != nil ||
		!errors.Is(cause, ErrInvalid) && !errors.Is(cause, ErrConflict) && !errors.Is(cause, ErrNotFound) {
		return cause
	}
	retry := "Correct the recorded condition or use a different approach before resubmitting; no child started."
	switch stage {
	case "evidence":
		retry = "A complete baseline within the pinned input and output plan is required before resubmitting; required inputs cannot be removed."
	case "budget":
		retry = "The request must fit the existing task and turn budgets before resubmitting."
	}
	data, err := json.Marshal(original)
	if err != nil {
		return errors.Join(cause, err)
	}
	diagnosis := GraphAdmissionFailure{
		GraphID: graphID, RequestID: input.RequestID, RequestSHA256: fmt.Sprintf("%x", sha256.Sum256(data)),
		Stage: stage, Cause: boundedAdmissionText(cause.Error()), RetryCondition: retry,
	}
	if !safeID.MatchString(input.RequestID) {
		diagnosis.RequestID = ""
	}
	condition := cause.Error()
	var partial incompleteAdmission
	if errors.As(cause, &partial) {
		position := 0
		for i, n := range input.Nodes {
			if n.Task.RequestID == partial.node {
				position = i + 1
				break
			}
		}
		condition = fmt.Sprintf("incomplete:%d:%s:%s", position, partial.structural, partial.observation)
	}
	diagnosis.Fingerprint, err = e.admissionFingerprint(run, kind, input, stage, condition)
	if err != nil {
		return err
	}
	return e.recordAdmissionCondition(j, kind, diagnosis, cause)
}

func (e *Engine) recordAdmissionCondition(j *journal, kind string, diagnosis GraphAdmissionFailure, cause error) error {
	run, _ := j.state()
	previous, epoch, err := e.previousAdmissionLocked(run)
	if err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.run.State != Running {
		return cause
	}
	if a, found, err := j.lastAdmissionLocked(); err != nil {
		return err
	} else if found {
		previous = a
	}
	diagnosis.ControlSequence, diagnosis.Repeated = epoch, 1
	if previous != nil && previous.ControlSequence == epoch && previous.Fingerprint == diagnosis.Fingerprint {
		diagnosis.Repeated = min(previous.Repeated+1, 3)
	}
	diagnosis.Blocked = diagnosis.Repeated == 3
	if _, err := j.appendLocked(Event{Kind: kind + "_admission_failed", GraphAdmission: &diagnosis}); err != nil {
		return err
	}
	if diagnosis.Blocked {
		return errors.Join(diagnosis.stopError(), cause)
	}
	return cause
}

func boundedAdmissionText(text string) string {
	if len(text) <= 2048 {
		return text
	}
	return strings.ToValidUTF8(text[:2045], "") + "…"
}

func sortedAdmissionPaths(paths []string) []string {
	out := slices.Clone(paths)
	slices.Sort(out)
	return slices.Compact(out)
}

func (e *Engine) admissionFingerprint(parent Run, kind string, input GraphRequest, stage, condition string) (string, error) {
	ids := make(map[string]string, len(input.Nodes))
	for i, node := range input.Nodes {
		ids[node.Task.RequestID] = strconv.Itoa(i + 1)
	}
	nodes := make([]GraphNode, len(input.Nodes))
	for i, node := range input.Nodes {
		task, id := node.Task, node.Task.RequestID
		task.RequestID, task.Prompt, task.Context, task.Instructions, task.Role, task.Batch = "", "", "", "", "", 0
		task.Mode = childMode(parent.Request, task)
		if task.Timeout == 0 {
			task.Timeout = min(RunTimeoutDefault, parent.Request.TimeoutSeconds())
		}
		if task.MaxTokens == 0 {
			task.MaxTokens = parent.Request.MaxTokens
		}
		if stage == "evidence" {
			task.Timeout, task.MaxTurns, task.MaxTokens, task.ModelSlot = 0, 0, 0, ""
			task.ContinueRunID, task.MemoryRecords = "", nil
		}
		if scope, err := tools.NormalizeWriteScope(task.WriteScope); err == nil {
			task.WriteScope = scope
		} else {
			task.WriteScope = sortedAdmissionPaths(task.WriteScope)
		}
		task.MemoryRecords = slices.Clone(task.MemoryRecords)
		slices.SortFunc(task.MemoryRecords, func(a, b TaskMemoryRecord) int {
			if a.Scope != b.Scope {
				return strings.Compare(a.Scope, b.Scope)
			}
			return strings.Compare(a.ID, b.ID)
		})
		nodes[i].Task = task
		for _, dep := range node.After {
			nodes[i].After = append(nodes[i].After, ids[dep])
		}
		slices.Sort(nodes[i].After)
		for _, form := range []string{ErrInvalid.Error() + ": node %s:", ErrInvalid.Error() + ": node %s write_scope:", ErrInvalid.Error() + ": node %s evidence:", ErrConflict.Error() + ": graph baseline for %s is incomplete:"} {
			if prefix := fmt.Sprintf(form, id); strings.HasPrefix(condition, prefix) {
				condition = fmt.Sprintf(form, "#"+ids[id]) + condition[len(prefix):]
				break
			}
		}
	}
	if strings.HasSuffix(condition, "have overlapping write scopes and neither depends on the other") {
		condition = "unordered overlapping write scopes"
	}
	request := parent.Request
	grants := GoalGrants{Write: request.AllowWrite, Exec: request.AllowExec, MemoryWrite: request.AllowMemoryWrite}
	plan := request.Evidence
	if request.Goal != nil {
		goal := e.goals[request.Goal.ID].goal
		if request.Mode == "plan" {
			grants, plan = goal.Grants, goal.Spec.Template.Evidence
			grants.MemoryWrite = grants.MemoryWrite && goal.Spec.Template.AllowMemoryWrite
		}
	}
	key := struct {
		Kind, Stage, Condition, Mode                      string
		Nodes                                             []GraphNode
		Inputs                                            []string
		Evidence                                          *evidence.Scope
		Grants                                            GoalGrants
		TaskLimit, TurnPool, MaxTurns, MaxTokens, Timeout int
	}{kind, stage, condition, request.Mode, nodes, sortedAdmissionPaths(input.EvidenceInputs), plan, grants,
		request.MaxTasks, request.TaskTurns, request.TurnBound(), request.MaxTokens, request.TimeoutSeconds()}
	if stage == "evidence" {
		key.TaskLimit, key.TurnPool, key.MaxTurns, key.MaxTokens, key.Timeout = 0, 0, 0, 0, 0
	}
	raw, err := json.Marshal(key)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}
