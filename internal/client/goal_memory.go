package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func goalMemoryScope(g protocol.Goal, key protocol.MemoryKey) bool {
	scope := g.Spec.Template.MemoryScope
	return key.Validate() == nil && (scope == "all" || scope == key.Scope) &&
		(key.Scope == "user" || key.Workspace == g.Spec.Template.Workspace)
}

func goalMemorySourceIdentity(source protocol.MemorySource) protocol.MemorySource {
	source.Quote, source.Start, source.End, source.Speaker, source.Evidence = "", 0, 0, "", ""
	return source
}

func goalMemoryBudget(g protocol.Goal, reflect bool) bool {
	decisions := 2
	reserve := 20 * time.Second
	if reflect {
		decisions++
		reserve += 90 * time.Second
		if g.Usage.Runs >= g.Limits.Runs || g.Usage.ModelCalls >= g.Limits.ModelCalls {
			return false
		}
	}
	return g.Usage.Decisions >= 0 && g.Usage.Runs >= 0 && g.Usage.ModelCalls >= 0 &&
		g.Limits.Decisions-g.Usage.Decisions >= decisions &&
		time.Now().Add(reserve).Before(g.Limits.Deadline)
}

func goalAcceptedFinish(g protocol.Goal, cp *protocol.GoalCheckpoint) (protocol.GoalFinishOperation, error) {
	ref := cp.Acceptance
	if ref == nil || protocol.ValidateID(ref.RunID) != nil || ref.Sequence == 0 || !protocol.GoalDigest(ref.SHA256) ||
		cp.Build == nil || ref.RunID != cp.Build.RunID || ref.Sequence <= cp.Build.Sequence || cp.Comparison == "" {
		return protocol.GoalFinishOperation{}, fmt.Errorf("optional memory lacks the exact accepted task")
	}
	finish := protocol.GoalFinishOperation{RunID: ref.RunID, AcceptanceSequence: ref.Sequence, ComparisonRunID: cp.Comparison}
	if g.Completion != nil && (g.Completion.Finish != finish || g.Completion.PolicySHA256 != g.Policy.SHA256) {
		return protocol.GoalFinishOperation{}, fmt.Errorf("accepted completion changed during memory maintenance")
	}
	return finish, nil
}

func goalMemoryOutcome(g protocol.Goal, cp *protocol.GoalCheckpoint, state, reason string) {
	if g.Memory != nil {
		copy := *g.Memory
		cp.Memory = &copy
	}
	if cp.Memory == nil {
		cp.Memory = &protocol.GoalMemoryReport{PolicySHA256: g.Policy.SHA256}
	}
	switch cp.Memory.State {
	case "", "planned", "reflecting", "proposed":
		cp.Memory.State, cp.Memory.Reason = state, goalExcerpt(reason)
	}
	cp.MemoryTargets, cp.MemorySources = nil, nil
}

func goalMemoryFinish(g protocol.Goal, cp *protocol.GoalCheckpoint, state, reason string) (protocol.GoalDecision, error) {
	finish, err := goalAcceptedFinish(g, cp)
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	goalMemoryOutcome(g, cp, state, reason)
	if cp.Memory.State == "skipped" || cp.Memory.State == "failed" {
		finish.MemoryState, finish.MemoryReason = cp.Memory.State, cp.Memory.Reason
	}
	return goalPropose(g, cp, "finished", "finish", finish, false), nil
}

func goalMemoryEnd(g protocol.Goal, cp *protocol.GoalCheckpoint, state, reason string) (protocol.GoalDecision, error) {
	hold := cp.AARHold
	if hold == nil {
		return goalMemoryFinish(g, cp, state, reason)
	}
	goalMemoryOutcome(g, cp, state, reason)
	cp.Stage, cp.IssuedAt, cp.ExpectedKind = hold.Stage, hold.IssuedAt, hold.ExpectedKind
	cp.PreviousOperation, cp.SavedResult, cp.SavedDefinition = hold.PreviousOperation, hold.SavedResult, hold.SavedDefinition
	cp.AAR, cp.AARSelfTargets, cp.AARHold = false, false, nil
	return goalHold(g, *cp, hold.Reason, true), nil
}

func (c *Client) goalAARBeforeHold(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint, reason string) (protocol.GoalDecision, error) {
	hold := goalHold(g, *cp, reason, true)
	if g.Memory != nil || cp.Memory != nil || !g.Grants.MemoryWrite || g.Spec.Template.MemoryScope == "" || !goalMemoryBudget(g, true) {
		return hold, nil
	}
	cp.AAR, cp.AARSelfTargets, cp.AARHold = true, true, &protocol.GoalAARHold{Reason: reason, Stage: cp.Stage, IssuedAt: cp.IssuedAt,
		ExpectedKind: cp.ExpectedKind, PreviousOperation: cp.PreviousOperation, SavedResult: cp.SavedResult, SavedDefinition: cp.SavedDefinition}
	operation, err := c.goalMemoryReflection(ctx, g, cp)
	if err != nil {
		return hold, nil
	}
	cp.MemoryTargets, cp.MemorySources = operation.Targets, operation.Sources
	cp.Memory = &protocol.GoalMemoryReport{State: "planned", PolicySHA256: g.Policy.SHA256}
	if len(goalRaw(cp)) > 60<<10 {
		return hold, nil
	}
	return goalPropose(g, cp, "reflecting", "reflect", operation, false), nil
}

func (c *Client) goalMemoryStart(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint) (protocol.GoalDecision, error) {
	if _, err := goalAcceptedFinish(g, cp); err != nil {
		return protocol.GoalDecision{}, err
	}
	if g.Memory != nil || cp.Memory != nil {
		return goalMemoryFinish(g, cp, "skipped", "memory reflection already attempted")
	}
	if !g.Grants.MemoryWrite || g.Spec.Template.MemoryScope == "" {
		return goalMemoryFinish(g, cp, "skipped", "memory scope or write grant is not selected")
	}
	if g.Completion == nil || !goalMemoryBudget(g, true) {
		return goalMemoryFinish(g, cp, "skipped", "no accepted completion continuation or spare memory budget")
	}
	cp.AAR, cp.AARSelfTargets = true, true
	operation, err := c.goalMemoryReflection(ctx, g, cp)
	if err != nil {
		return goalMemoryFinish(g, cp, "skipped", err.Error())
	}
	cp.MemoryTargets, cp.MemorySources = operation.Targets, operation.Sources
	cp.Memory = &protocol.GoalMemoryReport{State: "planned", PolicySHA256: g.Policy.SHA256}
	if len(goalRaw(cp)) > 60<<10 {
		return goalMemoryFinish(g, cp, "skipped", "memory manifest exceeds the checkpoint budget")
	}
	return goalPropose(g, cp, "reflecting", "reflect", operation, false), nil
}

func (c *Client) goalMemoryReflection(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint) (protocol.GoalReflectOperation, error) {
	r := g.Spec.Template
	pin := g.Intent.Reference()
	r.RequestID, r.Mode, r.Intent = goalRequestID(g), "plan", &pin
	selfScope := "workspace"
	if g.Spec.Template.MemoryScope != "workspace" {
		selfScope = "user"
	}
	tokens, seconds := 4096, 90
	r.Instructions = protocol.GoalAARInstructions(selfScope)
	r.Prompt = "Review the relay as an after action review. Selected scope: " +
		g.Spec.Template.MemoryScope + ". Workspace: " + string(goalRaw(r.Workspace)) + "."
	goalUseSlot(g, &r, "review")
	r.SessionID, r.Fork, r.Goal = "", nil, nil
	r.SourceRunID, r.SourceSequence = "", 0
	if cp.Acceptance != nil {
		r.SourceRunID, r.SourceSequence = cp.Acceptance.RunID, cp.Acceptance.Sequence
	}
	r.Images, r.Browser, r.Skills, r.LSPServers, r.Evidence, r.ReviewReference = nil, nil, nil, nil, nil, nil
	r.Research, r.ObserveWorkspace, r.AllowWrite, r.AllowExec, r.AllowMemoryWrite = false, false, false, false, false
	r.Investigation = false
	r.MemoryScope, r.MemoryQuery = "", ""
	r.ReuseReads, r.SourceContext = false, false
	r.MaxTurns, r.MaxRetries, r.MaxTasks, r.TaskTurns = 1, 0, 0, 0
	r.MaxTokens, r.Timeout = min(r.MaxTokens, tokens), min(r.Timeout, seconds)
	if r.MaxTokens == 0 {
		r.MaxTokens = tokens
	}
	r.Compact, r.CompactAtTokens, r.CompactionMaxTokens = false, 0, 0
	op := protocol.GoalReflectOperation{Request: r, Targets: []protocol.GoalMemoryTarget{}, Sources: []protocol.MemorySource{}, AAR: cp.AAR}
	if err := r.Validate(); err != nil {
		return op, err
	}
	seen := map[protocol.MemorySource]bool{}
	addSource := func(source protocol.MemorySource) bool {
		identity := goalMemorySourceIdentity(source)
		if source.Validate() != nil {
			return false
		}
		if seen[identity] {
			return true
		}
		if len(op.Sources) >= 16 {
			return false
		}
		op.Sources, seen[identity] = append(op.Sources, source), true
		return true
	}
	targeted := map[protocol.MemoryKey]bool{}
	addTarget := func(entry protocol.MemoryEntry) error {
		if !goalMemoryScope(g, entry.MemoryKey) || entry.RecallStatus != "" {
			return fmt.Errorf("memory search returned an out-of-scope or enriched target")
		}
		if targeted[entry.MemoryKey] || len(op.Targets) >= 16 {
			return nil
		}
		missing := map[protocol.MemorySource]bool{}
		if entry.Metadata != nil {
			for _, source := range entry.Metadata.Sources {
				source = goalMemorySourceIdentity(source)
				if !seen[source] {
					missing[source] = true
				}
			}
		}
		if len(op.Sources)+len(missing) > 16 {
			return nil
		}
		if entry.Metadata != nil {
			for _, source := range entry.Metadata.Sources {
				if !addSource(source) {
					return fmt.Errorf("memory note has an invalid original source")
				}
			}
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		targeted[entry.MemoryKey] = true
		op.Targets = append(op.Targets, protocol.GoalMemoryTarget{MemoryKey: entry.MemoryKey,
			Revision: entry.Revision, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))})
		return nil
	}
	addSource(protocol.MemorySource{Workspace: g.Intent.Change.Workspace, IntentID: pin.ID, Revision: pin.Revision, SHA256: pin.SHA256})
	readable := g.Spec.Template.MemoryScope != "user"
	if cp.Acceptance != nil {
		events, err := c.goalRun(ctx, g, *cp.Build, "", "work")
		if err != nil {
			return op, err
		}
		source, _, err := goalFinalReply(events)
		if err != nil {
			return op, err
		}
		ref := goalEventRef(source)
		addSource(protocol.MemorySource{Workspace: r.Workspace, RunID: ref.RunID, Sequence: ref.Sequence, SHA256: ref.SHA256})
		for _, check := range cp.SelectedChecks {
			if len(op.Sources) >= 8 {
				break
			}
			if cp.CheckRun != nil && check.RunID == cp.CheckRun.RunID {
				continue
			}
			if check.RunID != cp.Build.RunID || check.Sequence == 0 || check.Sequence > uint64(len(events)) {
				return op, fmt.Errorf("memory check source differs from accepted Work")
			}
			ref := goalEventRef(events[check.Sequence-1])
			addSource(protocol.MemorySource{Workspace: r.Workspace, RunID: ref.RunID, Sequence: ref.Sequence, SHA256: ref.SHA256})
		}
		doc, err := protocol.ParseIntentDocument(g.Intent.Change.Document)
		if err != nil {
			return op, err
		}
		query := doc.Original.Text
		if doc.Definition != nil {
			query += "\n" + doc.Definition.Objective
		}
		if len(query) > 4096 {
			query = strings.ToValidUTF8(query[:4096], "")
		}
		if readable {
			snapshot, err := c.Memory(ctx, protocol.MemoryQuery{Scope: "workspace", Workspace: r.Workspace,
				Text: strings.TrimSpace(query), Related: true, IncludeInactive: true, IncludeRetracted: true})
			if err != nil {
				return op, err
			}
			for _, entry := range snapshot.Entries {
				if err := addTarget(entry); err != nil {
					return op, err
				}
			}
		}
	}
	return op, nil
}

func (c *Client) goalMemoryResult(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint, result *protocol.GoalOperationResult) (protocol.GoalDecision, error) {
	if cp.AARHold == nil {
		if _, err := goalAcceptedFinish(g, cp); err != nil {
			return protocol.GoalDecision{}, err
		}
	}
	if result == nil || result.Kind != cp.ExpectedKind || result.OperationID == "" || result.OperationID == cp.PreviousOperation {
		return goalMemoryEnd(g, cp, "skipped", "missing or replayed optional memory result")
	}
	if cp.Stage == "remembering" {
		if g.Memory == nil {
			var report protocol.GoalMemoryReport
			if json.Unmarshal(result.Receipt, &report) == nil && report.OperationID == result.OperationID &&
				report.PolicySHA256 == g.Policy.SHA256 && report.State != "" {
				cp.Memory = &report
			} else {
				cp.Memory = &protocol.GoalMemoryReport{State: "unconfirmed", Reason: "memory storage receipt unavailable"}
			}
		}
		return goalMemoryEnd(g, cp, "unconfirmed", "optional memory operation has no confirmed outcome")
	}
	if result.Outcome != "succeeded" || result.Error != "" {
		return goalMemoryEnd(g, cp, "failed", fmt.Sprintf("reflection ended %s: %s", result.Outcome, result.Error))
	}
	if !g.Grants.MemoryWrite || g.Spec.Template.MemoryScope == "" || !goalMemoryBudget(g, false) {
		return goalMemoryEnd(g, cp, "skipped", "memory grant, scope or spare budget is no longer available")
	}
	operation, err := c.goalMemoryRemember(ctx, g, cp, *result)
	if err != nil {
		return goalMemoryEnd(g, cp, "skipped", err.Error())
	}
	return goalPropose(g, cp, "remembering", "remember", operation, false), nil
}

func (c *Client) goalMemoryRemember(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint, result protocol.GoalOperationResult) (protocol.GoalRememberOperation, error) {
	var receipt struct {
		RunID    string         `json:"run_id"`
		Sequence uint64         `json:"sequence"`
		State    protocol.State `json:"state"`
	}
	var op protocol.GoalRememberOperation
	if json.Unmarshal(result.Receipt, &receipt) != nil || receipt.State != protocol.Completed ||
		g.Memory == nil || g.Memory.State != "proposed" || g.Memory.ReflectionRunID != receipt.RunID ||
		g.Memory.ReflectionOperationID != result.OperationID {
		return op, fmt.Errorf("reflection result has no matching runtime memory report")
	}
	events, err := c.goalRun(ctx, g, protocol.IntentEvidenceRef{RunID: receipt.RunID, Sequence: receipt.Sequence}, result.OperationID, "plan")
	if err != nil {
		return op, err
	}
	var admission struct {
		Run struct {
			Request protocol.Request `json:"request"`
		} `json:"run"`
	}
	if json.Unmarshal(goalRaw(events[0]), &admission) != nil {
		return op, fmt.Errorf("reflection admission is unavailable")
	}
	r := admission.Run.Request
	tokens, seconds := 2048, 45
	if cp.AAR {
		tokens, seconds = 4096, 90
	}
	sourced := cp.Acceptance == nil || r.SourceRunID == cp.Acceptance.RunID && r.SourceSequence == cp.Acceptance.Sequence
	if r.Goal == nil || r.Goal.Purpose != protocol.GoalMemoryReflectionPurpose || r.SessionID != "" || r.Fork != nil ||
		r.MaxTurns != 1 || r.MaxRetries != 0 || r.MaxTasks != 0 || r.TaskTurns != 0 ||
		r.AllowWrite || r.AllowExec || r.AllowMemoryWrite || r.MemoryScope != "" || r.MemoryQuery != "" || !sourced ||
		r.MaxTokens < 1 || r.MaxTokens > tokens || r.Timeout > seconds || r.ObserveWorkspace || r.Research ||
		r.Browser != nil || r.Evidence != nil || len(r.Skills) != 0 || len(r.LSPServers) != 0 || len(r.Images) != 0 {
		return op, fmt.Errorf("reflection admission changed its purpose or tool-free bounds")
	}
	for _, event := range events {
		switch event.Kind {
		case "tool_started", "command_started", "task_result", "approval_requested", "question_requested":
			return op, fmt.Errorf("reflection contains an interactive or executable action")
		}
		var body struct {
			Message struct {
				ToolCalls []json.RawMessage `json:"tool_calls"`
			} `json:"message"`
		}
		if json.Unmarshal(goalRaw(event), &body) != nil || len(body.Message.ToolCalls) != 0 {
			return op, fmt.Errorf("reflection contains a tool call")
		}
	}
	source, text, err := goalFinalReply(events)
	if err != nil {
		return op, err
	}
	if protocol.MemoryProposalVersionOf(text) == protocol.MemoryProposalVersion {
		if err := protocol.CheckMemoryExtractionEnvelope(text); err != nil {
			return op, err
		}
		return protocol.GoalRememberOperation{ReflectionRunID: receipt.RunID, Source: goalEventRef(source),
			Changes: []protocol.GoalMemoryChange{}}, nil
	}
	proposal, err := protocol.ParseGoalMemoryProposal(text)
	if err != nil {
		return op, err
	}
	targets := map[protocol.MemoryKey]uint64{}
	for _, target := range cp.MemoryTargets {
		if !goalMemoryScope(g, target.MemoryKey) || target.Revision == 0 || !protocol.GoalDigest(target.SHA256) || targets[target.MemoryKey] != 0 {
			return op, fmt.Errorf("invalid frozen memory target")
		}
		targets[target.MemoryKey] = target.Revision
	}
	sources := map[protocol.MemorySource]bool{}
	for _, source := range cp.MemorySources {
		if source.Validate() != nil {
			return op, fmt.Errorf("invalid frozen memory source")
		}
		sources[goalMemorySourceIdentity(source)] = true
	}
	if len(targets) > 16 || len(sources) == 0 || len(cp.MemorySources) > 16 {
		return op, fmt.Errorf("invalid memory manifest bounds")
	}
	for _, change := range proposal.Changes {
		if !goalMemoryScope(g, change.MemoryKey) || change.ExpectedRevision != targets[change.MemoryKey] {
			return op, fmt.Errorf("memory proposal changed its admitted scope or target revision")
		}
		for _, source := range change.Metadata.Sources {
			if !sources[goalMemorySourceIdentity(source)] {
				return op, fmt.Errorf("memory proposal changed its admitted source")
			}
		}
	}
	return protocol.GoalRememberOperation{ReflectionRunID: receipt.RunID, Source: goalEventRef(source), Changes: proposal.Changes}, nil
}
