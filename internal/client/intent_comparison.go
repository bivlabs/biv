package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) IntentComparison(ctx context.Context, id string) (protocol.IntentComparisonReceipt, error) {
	var result protocol.IntentComparisonReceipt
	sourceRun, err := c.Snapshot(ctx, id)
	if err != nil {
		return result, err
	}
	if sourceRun.State != protocol.Completed {
		return result, fmt.Errorf("%w: comparison run is %s", protocol.ErrInvalid, sourceRun.State)
	}
	source, err := c.comparisonSide(ctx, sourceRun)
	if err != nil {
		return result, err
	}
	if source.Message == nil {
		return result, fmt.Errorf("%w: missing comparison reply", protocol.ErrProtocol)
	}
	var reply struct {
		Message struct {
			Content   string            `json:"content"`
			ToolCalls []json.RawMessage `json:"tool_calls"`
		} `json:"message"`
	}
	data, err := json.Marshal(*source.Message)
	if err != nil || json.Unmarshal(data, &reply) != nil || len(reply.Message.ToolCalls) != 0 {
		return result, fmt.Errorf("%w: comparison source is not a final text reply", protocol.ErrProtocol)
	}
	raw, err := json.Marshal(sourceRun)
	if err != nil {
		return result, err
	}
	var header struct {
		Request protocol.Request `json:"request"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return result, err
	}
	admitted := protocol.IntentEvidenceRef{RunID: header.Request.SourceRunID, Sequence: header.Request.SourceSequence}
	if header.Request.Mode != "plan" || header.Request.Intent == nil || protocol.ValidateID(admitted.RunID) != nil || admitted.Sequence == 0 {
		return result, fmt.Errorf("%w: comparison differs from its admitted subject or intent", protocol.ErrProtocol)
	}
	subject, err := c.Snapshot(ctx, admitted.RunID)
	if err != nil {
		return result, err
	}
	if admitted.Sequence > subject.Sequence {
		return result, fmt.Errorf("%w: comparison subject prefix does not exist", protocol.ErrProtocol)
	}
	events, err := c.intentSubjectPrefix(ctx, admitted)
	if err != nil {
		return result, err
	}
	reviewData, err := comparisonReview(events, header.Request.ReviewReference, admitted, header.Request.Workspace)
	if err != nil {
		return result, err
	}
	carried, err := comparisonChecks(reviewData)
	if err != nil {
		return result, err
	}
	carried = append(carried, promptCarried(header.Request.Prompt)...)
	comparison, err := protocol.ParseIntentComparison(reply.Message.Content, carried...)
	if err != nil {
		return result, err
	}
	if *header.Request.Intent != comparison.Intent || comparison.Subject != admitted {
		return result, fmt.Errorf("%w: comparison differs from its admitted subject or intent", protocol.ErrProtocol)
	}
	if (header.Request.ReviewReference == nil) != (comparison.ReviewReference == nil) ||
		header.Request.ReviewReference != nil && *header.Request.ReviewReference != *comparison.ReviewReference {
		return result, fmt.Errorf("%w: comparison differs from its admitted review target", protocol.ErrProtocol)
	}
	var admission struct {
		Intent *protocol.IntentRecord `json:"intent"`
		Run    struct {
			Request struct {
				Intent    *protocol.IntentReference `json:"intent"`
				Workspace string                    `json:"workspace"`
			} `json:"request"`
		} `json:"run"`
	}
	first, err := json.Marshal(events[0])
	if err != nil || json.Unmarshal(first, &admission) != nil || admission.Intent == nil ||
		admission.Run.Request.Intent == nil || *admission.Run.Request.Intent != comparison.Intent ||
		admission.Intent.Reference() != comparison.Intent ||
		admission.Intent.Change.Workspace != header.Request.Workspace ||
		admission.Run.Request.Workspace != header.Request.Workspace {
		return result, fmt.Errorf("%w: subject admission differs from comparison", protocol.ErrProtocol)
	}
	document, err := protocol.ParseIntentDocument(admission.Intent.Change.Document)
	if err != nil || document.Definition == nil {
		return result, fmt.Errorf("%w: a recorded intent definition is required for comparison", protocol.ErrInvalid)
	}
	if len(comparison.Criteria) != len(document.Definition.Criteria) {
		return result, fmt.Errorf("%w: comparison must cover every recorded criterion", protocol.ErrProtocol)
	}
	expected := make(map[string]bool)
	for _, criterion := range document.Definition.Criteria {
		expected[criterion.ID] = true
	}
	result = protocol.IntentComparisonReceipt{Run: sourceRun, Source: *source.Message, Subject: subject,
		Intent: *admission.Intent, Comparison: comparison, Evidence: []protocol.Event{}, AllMet: true}
	successful := intentEvidenceIndex(events)
	finalReport, _, _ := goalFinalReply(events)
	relay := ""
	if header.Request.Goal != nil {
		relay = header.Request.Goal.ID
	}
	seen := make(map[protocol.IntentEvidenceRef]bool)
	for _, criterion := range comparison.Criteria {
		if !expected[criterion.ID] {
			return result, fmt.Errorf("%w: comparison substituted an original criterion", protocol.ErrProtocol)
		}
	}
	for _, criterion := range slices.Concat(comparison.Criteria, comparison.Quality) {
		result.AllMet = result.AllMet && criterion.Verdict == "met"
		hasSuccessful := false
		for _, ref := range criterion.Evidence {
			var event protocol.Event
			var ok bool
			if ref.RunID == comparison.Subject.RunID {
				event = events[ref.Sequence-1]
				var observed bool
				ok, observed = successful[ref.Sequence]
				if criterion.Verdict == "met" && (!observed || !ok && ref.Sequence != finalReport.Sequence &&
					!reproducedCommand(events, reviewData, ref.Sequence, subjectEvidence(criterion.Evidence, comparison.Subject.RunID))) {
					return result, fmt.Errorf("%w: met criterion cites unsuccessful or non-observational evidence", protocol.ErrProtocol)
				}
			} else {
				if event, ok, err = c.carriedCheck(ctx, ref, comparison.Subject.RunID, relay); err != nil {
					return result, err
				}
				if criterion.Verdict == "met" && !ok {
					return result, fmt.Errorf("%w: met criterion cites unsuccessful or non-observational evidence", protocol.ErrProtocol)
				}
			}
			hasSuccessful = hasSuccessful || ok
			if !seen[ref] {
				seen[ref] = true
				result.Evidence = append(result.Evidence, event)
			}
		}
		if criterion.Verdict == "met" && !hasSuccessful {
			return result, fmt.Errorf("%w: met criterion needs a successful observation, not an authored claim alone", protocol.ErrProtocol)
		}
	}
	state := protocol.Running
	for _, event := range events {
		if event.Kind != "state" {
			continue
		}
		var body struct {
			Run struct {
				State protocol.State `json:"state"`
			} `json:"run"`
		}
		raw, err := json.Marshal(event)
		if err != nil || json.Unmarshal(raw, &body) != nil {
			return result, fmt.Errorf("%w: invalid subject state", protocol.ErrProtocol)
		}
		state = body.Run.State
	}
	if state == protocol.Running {
		return result, fmt.Errorf("%w: subject prefix ended before execution did", protocol.ErrProtocol)
	}
	if state != protocol.Completed && state != protocol.Failed && state != protocol.Cancelled && state != protocol.Interrupted {
		return result, fmt.Errorf("%w: subject prefix has an unknown terminal state", protocol.ErrProtocol)
	}
	result.AllMet = result.AllMet && state == protocol.Completed && subject.State == protocol.Completed
	return result, nil
}

func comparisonReview(events []protocol.Event, ref *protocol.ReviewReference, subject protocol.IntentEvidenceRef, workspace string) (json.RawMessage, error) {
	if ref == nil {
		return nil, nil
	}
	if ref.Validate() != nil || ref.RunID != subject.RunID || ref.Sequence > subject.Sequence ||
		ref.Sequence > uint64(len(events)) {
		return nil, fmt.Errorf("%w: invalid comparison review reference", protocol.ErrProtocol)
	}
	event := events[ref.Sequence-1]
	var body struct {
		Review *struct {
			BaselineSequence uint64            `json:"baseline_sequence"`
			Target           reviewObservation `json:"target"`
		} `json:"review"`
	}
	raw, err := json.Marshal(event)
	if err != nil || json.Unmarshal(raw, &body) != nil || event.RunID != ref.RunID ||
		event.Kind != "review_created" || body.Review == nil || !body.Review.Target.Complete ||
		body.Review.Target.SHA256 != ref.TargetSHA256 || body.Review.BaselineSequence >= ref.Sequence {
		return nil, fmt.Errorf("%w: comparison review target differs from original evidence", protocol.ErrProtocol)
	}
	baseline, err := reviewBaseline(events, body.Review.BaselineSequence, workspace)
	if err != nil || baseline.Workspace != body.Review.Target.Workspace || !sameGoalScope(baseline.Scope, body.Review.Target.Scope) {
		return nil, fmt.Errorf("%w: comparison target differs from the original baseline: %v", protocol.ErrProtocol, err)
	}
	return raw, nil
}

func (c *Client) intentSubjectPrefix(ctx context.Context, ref protocol.IntentEvidenceRef) ([]protocol.Event, error) {
	end := errors.New("intent subject prefix consumed")
	events := c.prefixes[ref.RunID]
	if ref.Sequence > 0 && uint64(len(events)) >= ref.Sequence {
		return events[:ref.Sequence:ref.Sequence], nil
	}
	_, err := c.Events(ctx, ref.RunID, uint64(len(events)), func(event protocol.Event) error {
		events = append(events, event)
		if event.Sequence == ref.Sequence {
			return end
		}
		return nil
	})
	if !errors.Is(err, end) || uint64(len(events)) != ref.Sequence {
		return nil, errors.Join(fmt.Errorf("%w: incomplete intent subject prefix", protocol.ErrProtocol), err)
	}
	if c.prefixes != nil {
		c.prefixes[ref.RunID] = events
	}
	return events, nil
}

func intentEvidenceIndex(events []protocol.Event) map[uint64]bool {
	successful := make(map[uint64]bool)
	calls := make(map[string]string)
	sources := make(map[string]bool)
	for _, event := range events {
		if event.Kind == "source_read" {
			read, err := protocol.DecodeSourceRead(event)
			if err == nil {
				successful[event.Sequence] = read.Error == "" && read.Result.Complete
				sources[read.ToolCallID] = successful[event.Sequence]
			}
			continue
		}
		if event.Kind == "browser_read" {
			read, err := protocol.DecodeBrowserRead(event)
			if err == nil {
				successful[event.Sequence] = read.Error == "" && read.Result.Complete
				sources[read.ToolCallID] = successful[event.Sequence]
			}
			continue
		}
		var body struct {
			Command *struct {
				Receipt goalCommandReceipt `json:"receipt"`
			} `json:"command"`
			Review *struct {
				Target reviewObservation `json:"target"`
				Diff   *struct {
					Incomplete bool `json:"incomplete"`
					Truncated  bool `json:"truncated"`
				} `json:"diff"`
			} `json:"review"`
			ToolCall struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"tool_call"`
			Message struct {
				Role       string            `json:"role"`
				ToolCallID string            `json:"tool_call_id"`
				IsError    bool              `json:"is_error"`
				Content    string            `json:"content"`
				ToolCalls  []json.RawMessage `json:"tool_calls"`
			} `json:"message"`
		}
		data, err := json.Marshal(event)
		if err != nil || json.Unmarshal(data, &body) != nil {
			continue
		}
		if event.Kind == "command_finished" && body.Command != nil {
			receipt := body.Command.Receipt
			successful[event.Sequence] = calls[receipt.ToolCallID] == "run_command" && receipt.passed()
			continue
		}
		if event.Kind == "review_created" && body.Review != nil {
			review := body.Review
			successful[event.Sequence] = review.Target.Complete && validDigest(review.Target.SHA256) &&
				review.Diff != nil && !review.Diff.Incomplete && !review.Diff.Truncated
			continue
		}
		if event.Kind == "message" && body.Message.Role == "assistant" && body.Message.ToolCallID == "" &&
			len(body.Message.ToolCalls) == 0 && body.Message.Content != "" {
			successful[event.Sequence] = false
			continue
		}
		if event.Kind == "tool_started" && body.ToolCall.ID != "" {
			calls[body.ToolCall.ID] = body.ToolCall.Name
			delete(sources, body.ToolCall.ID)
		} else if event.Kind == "message" && body.Message.Role == "tool" {
			id := body.Message.ToolCallID
			name, exists := calls[id]
			ok := exists && !body.Message.IsError
			if name == "read_source" || name == "read_page" || name == "search_web" {
				ok = ok && sources[id]
			}
			successful[event.Sequence] = ok
			delete(calls, id)
			delete(sources, id)
		}
	}
	return successful
}

func comparisonChecks(review json.RawMessage) ([]protocol.IntentEvidenceRef, error) {
	if len(review) == 0 {
		return nil, nil
	}
	var body struct {
		Review struct {
			Checks []struct {
				Reference protocol.IntentEvidenceRef `json:"reference"`
			} `json:"checks"`
		} `json:"review"`
	}
	if err := json.Unmarshal(review, &body); err != nil {
		return nil, fmt.Errorf("%w: comparison review checks: %v", protocol.ErrProtocol, err)
	}
	var refs []protocol.IntentEvidenceRef
	for _, check := range body.Review.Checks {
		refs = append(refs, check.Reference)
	}
	return refs, nil
}

func (c *Client) carriedCheck(ctx context.Context, ref protocol.IntentEvidenceRef, subject, relay string) (protocol.Event, bool, error) {
	run, err := c.Snapshot(ctx, ref.RunID)
	if err != nil {
		return protocol.Event{}, false, err
	}
	var header struct {
		Request protocol.Request `json:"request"`
	}
	if json.Unmarshal(goalRaw(run), &header) != nil {
		return protocol.Event{}, false, fmt.Errorf("%w: unreadable carried run", protocol.ErrProtocol)
	}
	goal := header.Request.Goal
	check := goal != nil && goal.Purpose == protocol.GoalCheckPurpose && goal.CheckOf == subject
	task := goal != nil && relay != "" && goal.ID == relay && goal.Purpose != protocol.GoalCheckPurpose && ref.RunID != subject
	if !check && !task {
		return protocol.Event{}, false, fmt.Errorf("%w: a carried run is neither an engine check of the subject nor a TASK of its relay", protocol.ErrProtocol)
	}
	events, err := c.intentSubjectPrefix(ctx, ref)
	if err != nil {
		return protocol.Event{}, false, err
	}
	event := events[ref.Sequence-1]
	var body struct {
		Command *struct {
			Receipt goalCommandReceipt `json:"receipt"`
		} `json:"command"`
	}
	if event.Kind != "command_finished" || json.Unmarshal(goalRaw(event), &body) != nil || body.Command == nil {
		return event, false, fmt.Errorf("%w: a carried check is not a finished command", protocol.ErrProtocol)
	}
	passed := body.Command.Receipt.passed()
	if task {
		passed = passed && slices.ContainsFunc(goalRunCommands(events, ref.RunID), func(c goalTaskCommand) bool { return c.Sequence == ref.Sequence })
	}
	return event, passed, nil
}

func subjectEvidence(refs []protocol.IntentEvidenceRef, subject string) []protocol.IntentEvidenceRef {
	return slices.DeleteFunc(slices.Clone(refs), func(ref protocol.IntentEvidenceRef) bool { return ref.RunID != subject })
}

func promptCarried(prompt string) []protocol.IntentEvidenceRef {
	_, data, _ := strings.Cut(prompt, "\n")
	var bundle struct {
		Checks []protocol.IntentEvidenceRef `json:"engine_checks"`
		Tasks  []protocol.IntentEvidenceRef `json:"task_evidence"`
	}
	if json.Unmarshal([]byte(data), &bundle) != nil {
		return nil
	}
	return append(bundle.Checks, bundle.Tasks...)
}
