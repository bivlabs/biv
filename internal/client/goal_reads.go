package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"

	"github.com/bivlabs/biv/internal/protocol"
)

var errGoalChecks = errors.New("required goal evidence needs repair")

const goalPolicyReadBytes = 64 << 20

type goalReadTransport struct {
	base  http.RoundTripper
	calls int
	bytes int64
}

func (t *goalReadTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet || r.URL.Host != "biv-core" || t.calls >= 128 {
		return nil, fmt.Errorf("goal policy permits at most 128 core GET requests")
	}
	t.calls++
	response, err := t.base.RoundTrip(r)
	if err == nil {
		response.Body = &goalReadBody{ReadCloser: response.Body, remaining: &t.bytes}
	}
	return response, err
}

type goalReadBody struct {
	io.ReadCloser
	remaining *int64
}

func (r *goalReadBody) Read(b []byte) (int, error) {
	if *r.remaining <= 0 {
		return 0, fmt.Errorf("goal policy core-read byte limit reached")
	}
	if int64(len(b)) > *r.remaining {
		b = b[:*r.remaining]
	}
	n, err := r.ReadCloser.Read(b)
	*r.remaining -= int64(n)
	return n, err
}

func goalRaw(value any) json.RawMessage {
	raw, _ := json.Marshal(value)
	return raw
}

func goalEventRef(event protocol.Event) protocol.GoalReceiptReference {
	return protocol.GoalReceiptReference{RunID: event.RunID, Sequence: event.Sequence,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(goalRaw(event)))}
}

func goalFinalReply(events []protocol.Event) (protocol.Event, string, error) {
	var source protocol.Event
	var content string
	var calls []json.RawMessage
	for _, event := range events {
		var body struct {
			Message struct {
				Role      string            `json:"role"`
				Content   string            `json:"content"`
				ToolCalls []json.RawMessage `json:"tool_calls"`
			} `json:"message"`
		}
		if err := json.Unmarshal(goalRaw(event), &body); err != nil {
			return source, "", err
		}
		if event.Kind == "message" && body.Message.Role == "assistant" {
			source, content, calls = event, body.Message.Content, body.Message.ToolCalls
		}
	}
	if source.Sequence == 0 || len(calls) != 0 {
		return source, "", fmt.Errorf("missing final assistant text")
	}
	return source, content, nil
}

func (c *Client) goalRun(ctx context.Context, g protocol.Goal, ref protocol.IntentEvidenceRef, operation, mode string) ([]protocol.Event, error) {
	run, err := c.Snapshot(ctx, ref.RunID)
	if err != nil {
		return nil, err
	}
	var header struct {
		Request     protocol.Request `json:"request"`
		ParentRunID string           `json:"parent_run_id"`
	}
	if err := json.Unmarshal(goalRaw(run), &header); err != nil {
		return nil, err
	}
	r := header.Request
	slotRun := r.ModelSlot != "" && slices.Contains(g.Spec.ModelSlots, r.ModelSlot) &&
		r.Auth == "oauth" && r.ModelChoice != nil
	if run.State != protocol.Completed || ref.Sequence > run.Sequence || r.Goal == nil ||
		r.Goal.ID != g.ID || operation != "" && r.Goal.OperationID != operation ||
		operation != "" && header.ParentRunID != "" || mode != "" && r.Mode != mode ||
		r.Intent == nil || *r.Intent != g.Intent.Reference() || r.Workspace != g.Spec.Template.Workspace ||
		!slotRun && (r.Provider != g.Spec.Template.Provider || r.Auth != g.Spec.Template.Auth || r.Model != g.Spec.Template.Model) {
		return nil, fmt.Errorf("goal result is unfinished, unsuccessful or belongs to a different admission")
	}
	events, err := c.intentSubjectPrefix(ctx, ref)
	if err != nil {
		return nil, err
	}
	var admission struct {
		Run struct {
			Request protocol.Request `json:"request"`
		} `json:"run"`
		Intent *protocol.IntentRecord `json:"intent"`
	}
	if json.Unmarshal(goalRaw(events[0]), &admission) != nil || admission.Intent == nil ||
		admission.Intent.Reference() != g.Intent.Reference() ||
		!reflect.DeepEqual(admission.Run.Request, r) {
		return nil, fmt.Errorf("goal run admission is missing or differs from its snapshot")
	}
	ended := false
	pending := map[string]bool{}
	commands := map[uint64]bool{}
	for _, event := range events {
		var body struct {
			Run      *protocol.Run `json:"run"`
			Approval struct {
				ID string `json:"id"`
			} `json:"approval"`
			Decision struct {
				ApprovalID string `json:"approval_id"`
				Decision   string `json:"decision"`
			} `json:"approval_decision"`
			TaskResult *struct {
				Run protocol.Run `json:"run"`
			} `json:"task_result"`
			Command *struct {
				StartedSequence uint64             `json:"started_sequence"`
				Receipt         goalCommandReceipt `json:"receipt"`
			} `json:"command"`
		}
		if err := json.Unmarshal(goalRaw(event), &body); err != nil {
			return nil, err
		}
		if event.Kind == "state" && body.Run != nil && body.Run.State == protocol.Completed {
			ended = true
		}
		if event.Kind == "state" && body.Run != nil && body.Run.State != protocol.Completed && body.Run.State != protocol.Running {
			return nil, fmt.Errorf("goal prefix contains an unsuccessful execution")
		}
		if event.Kind == "command_started" {
			commands[event.Sequence] = true
		}
		if event.Kind == "command_finished" {
			if body.Command == nil || !commands[body.Command.StartedSequence] ||
				body.Command.Receipt.Outcome != "exited" && body.Command.Receipt.Outcome != "launch_failed" {
				return nil, fmt.Errorf("command execution is uncertain; operator direction is required")
			}
			delete(commands, body.Command.StartedSequence)
		}
		if event.Kind == "approval_requested" {
			pending[body.Approval.ID] = true
		}
		if event.Kind == "approval_decided" {
			if body.Decision.Decision != "approve" {
				return nil, fmt.Errorf("an action was denied; operator direction is required")
			}
			delete(pending, body.Decision.ApprovalID)
		}
		if event.Kind == "task_result" && body.TaskResult != nil {
			child := body.TaskResult.Run
			if child.State != protocol.Completed && r.Mode == "plan" {
				continue
			}
			if child.State != protocol.Completed {
				return nil, fmt.Errorf("a delegated result was not completed")
			}
			if _, err := c.goalRun(ctx, g, protocol.IntentEvidenceRef{RunID: child.ID, Sequence: child.Sequence}, "", ""); err != nil {
				return nil, err
			}
		}
	}
	if !ended || len(pending) != 0 || len(commands) != 0 {
		return nil, fmt.Errorf("goal prefix lacks completion or has an unresolved action")
	}
	return events, nil
}

func (c *Client) goalReceipt(ctx context.Context, ref protocol.GoalReceiptReference, kind string) (protocol.Event, error) {
	if protocol.ValidateID(ref.RunID) != nil || ref.Sequence == 0 || !protocol.GoalDigest(ref.SHA256) {
		return protocol.Event{}, fmt.Errorf("invalid original goal receipt reference")
	}
	events, err := c.intentSubjectPrefix(ctx, protocol.IntentEvidenceRef{RunID: ref.RunID, Sequence: ref.Sequence})
	if err != nil {
		return protocol.Event{}, err
	}
	event := events[len(events)-1]
	if event.Kind != kind || goalEventRef(event) != ref {
		return protocol.Event{}, fmt.Errorf("goal receipt differs from its original event")
	}
	return event, nil
}

type goalCommandReceipt struct {
	ToolCallID   string   `json:"tool_call_id"`
	Argv         []string `json:"argv"`
	Cwd          string   `json:"cwd"`
	Outcome      string   `json:"outcome"`
	ExitCode     *int     `json:"exit_code"`
	OutputState  string   `json:"output_state"`
	DroppedBytes int64    `json:"dropped_bytes"`
}

func (r goalCommandReceipt) passed() bool {
	return r.Outcome == "exited" && r.ExitCode != nil && *r.ExitCode == 0 &&
		r.OutputState == "complete" && r.DroppedBytes == 0
}

func lastGoalCheck(events []protocol.Event, check protocol.GoalRequiredCheck) (protocol.Event, goalCommandReceipt, error) {
	var last protocol.Event
	var receipt goalCommandReceipt
	for _, event := range events {
		if event.Kind != "command_finished" {
			continue
		}
		var body struct {
			Command struct {
				Receipt goalCommandReceipt `json:"receipt"`
			} `json:"command"`
		}
		if err := json.Unmarshal(goalRaw(event), &body); err != nil {
			return protocol.Event{}, goalCommandReceipt{}, err
		}
		if slices.Equal(body.Command.Receipt.Argv, check.Argv) && body.Command.Receipt.Cwd == check.Cwd {
			last, receipt = event, body.Command.Receipt
		}
	}
	return last, receipt, nil
}

func failedGoalChecks(events []protocol.Event, required []protocol.GoalRequiredCheck) []protocol.CheckRef {
	var failed []protocol.CheckRef
	for _, check := range required {
		last, receipt, err := lastGoalCheck(events, check)
		ref := protocol.CheckRef{RunID: last.RunID, Sequence: last.Sequence}
		if err == nil && last.Sequence != 0 && !receipt.passed() && !slices.Contains(failed, ref) {
			failed = append(failed, ref)
		}
	}
	return failed
}

func failedGoalCommands(events []protocol.Event, required []protocol.GoalRequiredCheck) []protocol.GoalCheck {
	var failed []protocol.GoalCheck
	for _, check := range required {
		last, receipt, err := lastGoalCheck(events, check)
		command := protocol.GoalCheck{Argv: receipt.Argv, CWD: receipt.Cwd}
		if err == nil && last.Sequence != 0 && !receipt.passed() && !slices.ContainsFunc(failed, func(c protocol.GoalCheck) bool {
			return slices.Equal(c.Argv, command.Argv) && c.CWD == command.CWD
		}) {
			failed = append(failed, command)
		}
	}
	return failed
}

func selectGoalChecks(events []protocol.Event, required []protocol.GoalRequiredCheck) ([]protocol.CheckRef, error) {
	var selected []protocol.CheckRef
	seen := map[uint64]bool{}
	for _, check := range required {
		last, receipt, err := lastGoalCheck(events, check)
		if err != nil {
			return nil, err
		}
		if last.Sequence == 0 || !receipt.passed() {
			return nil, fmt.Errorf("required check %s is missing, failed or has incomplete output", check.StepID)
		}
		if !seen[last.Sequence] {
			selected = append(selected, protocol.CheckRef{RunID: last.RunID, Sequence: last.Sequence})
			seen[last.Sequence] = true
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("no required checks were observed")
	}
	slices.SortFunc(selected, func(a, b protocol.CheckRef) int {
		if a.Sequence < b.Sequence {
			return -1
		}
		if a.Sequence > b.Sequence {
			return 1
		}
		return 0
	})
	return selected, nil
}

type goalReviewBody struct {
	Review *struct {
		BaselineSequence uint64            `json:"baseline_sequence"`
		Target           reviewObservation `json:"target"`
		Checks           []struct {
			Reference protocol.CheckRef `json:"reference"`
			Binding   string            `json:"binding"`
			Receipt   json.RawMessage   `json:"receipt"`
		} `json:"checks"`
	} `json:"review"`
}

func (c *Client) goalReview(ctx context.Context, g protocol.Goal, cp protocol.GoalCheckpoint, ref protocol.GoalReceiptReference) (protocol.ReviewReference, error) {
	event, err := c.goalReceipt(ctx, ref, "review_created")
	if err != nil {
		return protocol.ReviewReference{}, err
	}
	var body goalReviewBody
	if err := json.Unmarshal(goalRaw(event), &body); err != nil || body.Review == nil || cp.Build == nil ||
		ref.RunID != cp.Build.RunID || ref.Sequence <= cp.Build.Sequence {
		return protocol.ReviewReference{}, fmt.Errorf("review does not follow the candidate Work")
	}
	review := body.Review
	if len(review.Checks) != len(cp.SelectedChecks) || len(review.Checks) == 0 {
		return protocol.ReviewReference{}, fmt.Errorf("review target or selected checks are incomplete")
	}
	if !review.Target.Complete || !protocol.GoalDigest(review.Target.SHA256) {
		return protocol.ReviewReference{}, fmt.Errorf("%w: reviewed target is incomplete", errGoalChecks)
	}
	events, err := c.goalRun(ctx, g, *cp.Build, "", "work")
	if err != nil {
		return protocol.ReviewReference{}, err
	}
	if err := c.goalReviewScope(ctx, g, events, review.Target); err != nil {
		return protocol.ReviewReference{}, err
	}
	baseline, err := reviewBaseline(events, review.BaselineSequence, g.Spec.Template.Workspace)
	if err != nil || baseline.Workspace != review.Target.Workspace || !sameGoalScope(baseline.Scope, review.Target.Scope) {
		return protocol.ReviewReference{}, fmt.Errorf("review target differs from the original baseline: %v", err)
	}
	checkEvents := events
	if cp.EngineChecks {
		if cp.CheckRun == nil {
			return protocol.ReviewReference{}, fmt.Errorf("review lacks the engine's check run")
		}
		if checkEvents, err = c.goalCheckRun(ctx, g, cp, *cp.CheckRun, ""); err != nil {
			return protocol.ReviewReference{}, err
		}
	}
	selected, err := selectGoalChecks(checkEvents, cp.Checks)
	if err != nil || !reflect.DeepEqual(selected, cp.SelectedChecks) {
		return protocol.ReviewReference{}, fmt.Errorf("required command selection changed")
	}
	seen := map[protocol.CheckRef]bool{}
	for _, check := range review.Checks {
		if !slices.Contains(selected, check.Reference) || seen[check.Reference] ||
			check.Reference.Sequence > uint64(len(checkEvents)) {
			return protocol.ReviewReference{}, fmt.Errorf("review substituted a required check")
		}
		seen[check.Reference] = true
		var original struct {
			Command struct {
				Receipt json.RawMessage `json:"receipt"`
			} `json:"command"`
		}
		if json.Unmarshal(goalRaw(checkEvents[check.Reference.Sequence-1]), &original) != nil ||
			string(original.Command.Receipt) != string(check.Receipt) {
			return protocol.ReviewReference{}, fmt.Errorf("review command receipt differs from its original")
		}
		var receipt goalCommandReceipt
		if json.Unmarshal(check.Receipt, &receipt) != nil || !receipt.passed() || check.Binding != "same_observed_state" {
			return protocol.ReviewReference{}, fmt.Errorf("%w: required check is unsuccessful, stale or unbound", errGoalChecks)
		}
	}
	return protocol.ReviewReference{RunID: ref.RunID, Sequence: ref.Sequence, TargetSHA256: review.Target.SHA256}, nil
}
