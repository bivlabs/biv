package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/sessions"
)

type journalIndex struct {
	recovery       stopIndex
	loop           loopIndex
	commandBytes   int
	outputRedacted bool
	receipts       map[string]map[string][]uint64
	selected       map[string][]uint64

	instructionBytes    int
	pending             []pendingInstruction
	applied             map[string]bool
	withdrawn           map[string]bool
	hookBlocked         map[string]bool
	approvalCount       int
	approvalExpired     bool
	questionCount       int
	heldCall            string
	resumedAnswer       uint64
	browserReads        int
	sourceReads         int
	recallCalls         int
	skillSelectionCalls int
	baseline            uint64
	audit               uint64
	label               uint64
	firstModel          uint64
	proposalCount       int
	effects             RunEffects
	imageStarted        bool
	questions           map[string]bool
	approvals           map[string]bool
	adopted             map[RunID]uint64
	assistant           uint64
	activityPending     map[string]uint64
	activityFinal       uint64
	terminal            *Run
	terminalSequence    uint64
	output              string
	truncated           bool
	terminalOutput      string
	terminalTruncated   bool
}

type pendingInstruction struct {
	id       string
	sequence uint64
}

func (index *journalIndex) remember(family, id string, sequence uint64) {
	if index.receipts == nil {
		index.receipts = make(map[string]map[string][]uint64)
	}
	if index.receipts[family] == nil {
		index.receipts[family] = make(map[string][]uint64)
	}
	index.receipts[family][id] = append(index.receipts[family][id], sequence)
}

func (index *journalIndex) first(family, id string) uint64 {
	if sequences := index.receipts[family][id]; len(sequences) != 0 {
		return sequences[0]
	}
	return 0
}

func (index *journalIndex) latest(family, id string) uint64 {
	if sequences := index.receipts[family][id]; len(sequences) != 0 {
		return sequences[len(sequences)-1]
	}
	return 0
}

func (index *journalIndex) selectEvent(family string, sequence uint64) {
	if index.selected == nil {
		index.selected = make(map[string][]uint64)
	}
	index.selected[family] = append(index.selected[family], sequence)
}

func editCandidateKey(sequence uint64, candidate int) string {
	return strconv.FormatUint(sequence, 10) + ":" + strconv.Itoa(candidate)
}

func (j *journal) indexEvent(event Event) {
	j.indexAdmission(event)
	index := &j.index
	if j.run.Request.Loop.Version == 1 || j.run.RootRunID != "" {
		index.recovery.observe(event)
	}
	sequence := event.Sequence
	if event.Kind == "turn_continued" {
		index.remember("continued", event.Text, sequence)
		index.resumedAnswer = index.latest("hold", event.Text)
	}
	if event.Kind == "tool_started" {
		index.resumedAnswer = 0
		index.heldCall = ""
	}
	if event.Hold != nil {
		if event.Hold.Hold.Kind == decisions.RequiredQuestion {
			index.heldCall = event.Hold.Hold.CallID
			if event.Message != nil && event.Hold.Result.ID != "" && event.Message.ToolCallID == index.heldCall {
				j.run.State = AnswerReady
				j.run.UpdatedAt = event.Time
			}
		}
		index.remember("hold", event.Hold.Hold.ID, sequence)
	}
	if event.Assumption != nil {
		index.questionCount++
	}
	if helperReadsLedger(j.run.Request) {
		index.loop.observe(event)
	}
	if m := event.Mutation; m != nil {
		index.remember("mutation", m.Key, sequence)
		if m.Reservation != nil {
			index.remember("mutation", m.Reservation.Key, sequence)
		}
	}
	if event.Redaction != nil {
		index.outputRedacted = true
	}
	if event.Kind == "command_output_chunk" && event.OutputChunk != nil {
		index.commandBytes += min(commandChunkSize, max(0, event.OutputChunk.Size))
	}
	if event.Kind == "instruction_queued" && event.Instruction != nil {
		id := event.Instruction.RequestID
		index.remember("instruction", id, sequence)
		index.instructionBytes += len(event.Instruction.Text)
		if !index.applied[id] && !index.withdrawn[id] {
			index.pending = append(index.pending, pendingInstruction{id, sequence})
		}
	}
	if event.Kind == "instruction_applied" && event.Instruction != nil {
		if index.applied == nil {
			index.applied = make(map[string]bool)
		}
		id := event.Instruction.RequestID
		index.applied[id] = true
		if event.Purpose == "hook_blocked_steer" {
			if index.hookBlocked == nil {
				index.hookBlocked = make(map[string]bool)
			}
			index.hookBlocked[id] = true
		}
		pending := index.pending[:0]
		for _, queued := range index.pending {
			if queued.id != id {
				pending = append(pending, queued)
			}
		}
		index.pending = pending
	}
	if event.Kind == "instructions_withdrawn" && event.Withdrawal != nil {
		index.remember("withdrawal", event.Withdrawal.RequestID, sequence)
		if index.withdrawn == nil {
			index.withdrawn = make(map[string]bool)
		}
		for _, steer := range event.Withdrawal.Steers {
			index.withdrawn[steer.RequestID] = true
		}
		pending := index.pending[:0]
		for _, queued := range index.pending {
			if !index.withdrawn[queued.id] {
				pending = append(pending, queued)
			}
		}
		index.pending = pending
	}
	if event.Kind == "approval_requested" {
		index.approvalCount++
		if event.Approval != nil {
			index.remember("approval_request", event.Approval.ID, sequence)
			index.selectEvent("approval", sequence)
		}
	}
	if event.Kind == "approval_decided" && event.ApprovalDecision != nil {
		if event.Hold != nil && event.Hold.Terminal.Reason == decisions.ApprovalExpired {
			index.approvalExpired = true
		}
		index.remember("approval_decision", event.ApprovalDecision.RequestID, sequence)
		index.remember("approval_target", event.ApprovalDecision.ApprovalID, sequence)
		index.selectEvent("approval", sequence)
	}
	if event.Kind == "question_requested" {
		index.questionCount++
		if event.Question != nil {
			index.remember("question_request", event.Question.ID, sequence)
			index.selectEvent("question", sequence)
		}
	}
	if event.Kind == "question_answered" && event.Answer != nil {
		index.remember("answer", event.Answer.RequestID, sequence)
		index.remember("answer_target", event.Answer.QuestionID, sequence)
		index.selectEvent("question", sequence)
	}
	switch {
	case event.Kind == "question_requested" && event.Question != nil:
		if index.questions == nil {
			index.questions = make(map[string]bool)
		}
		index.questions[event.Question.ID] = event.Question.Spec.Required
	case event.Kind == "question_answered" && event.Answer != nil:
		delete(index.questions, event.Answer.QuestionID)
	case event.Kind == "approval_requested" && event.Approval != nil:
		if index.approvals == nil {
			index.approvals = make(map[string]bool)
		}
		index.approvals[event.Approval.ID] = true
	case event.Kind == "approval_decided" && event.ApprovalDecision != nil:
		delete(index.approvals, event.ApprovalDecision.ApprovalID)
	}
	if event.Kind == "tool_call_preview" && event.ToolPreview != nil && event.ToolPreview.Name == "image_generation" {
		index.imageStarted = true
	}
	if event.Kind == "tool_started" && event.ToolCall != nil {
		index.imageStarted = index.imageStarted || event.ToolCall.Name == "image_generation"
		index.effects.count(event.ToolCall.Name)
		switch event.ToolCall.Name {
		case "read_page", "search_web", "observe_html", "browser_open":
			index.browserReads++
		case "read_source":
			index.sourceReads++
		case "skill_select":
			index.skillSelectionCalls++
		}
		if recallCall(event.ToolCall.Name) {
			index.recallCalls++
		}
	}
	if event.Kind == "skill_selection" && event.SkillSelection != nil {
		index.remember("skill_selection", event.SkillSelection.Outcome, sequence)
	}
	if event.Kind == "workspace_baseline" && event.Workspace != nil {
		index.baseline = sequence
	}
	if event.Kind == "completion_audit" && event.Audit != nil {
		index.audit = sequence
	}
	switch {
	case event.Kind == "brief" && event.Brief != nil,
		event.Kind == "todo" && event.Todo != nil,
		(event.Kind == "research_read" || event.Kind == "research_shared") && event.ResearchRead != nil,
		event.Kind == "research_waiver" && event.ResearchWaiver != "",
		event.Kind == "completion_verdict" && event.CompletionVerdict != nil,
		event.Kind == "save_point" && event.SavePoint != nil,
		event.Kind == "branch_kept" && event.SavePoint != nil,
		event.Kind == "save_point_named" && event.SavePoint != nil,
		event.Kind == "turn_range" && event.TurnRange != nil,
		event.Kind == "turn_undo" && event.TurnUndo != nil,
		event.Kind == "trials_settled" && event.Trials != nil:
		index.selectEvent(event.Kind, sequence)
	}
	if event.Review != nil {
		index.remember("review", event.Review.RequestID, sequence)
	}
	if event.Acceptance != nil {
		index.remember("acceptance", event.Acceptance.RequestID, sequence)
	}
	if event.LSPEditReview != nil {
		index.remember("lsp_review", event.LSPEditReview.Request.RequestID, sequence)
	}
	if event.LSPEditReceipt != nil {
		input := event.LSPEditReceipt.Input
		index.remember("lsp_decision", input.RequestID, sequence)
		index.remember("lsp_candidate", editCandidateKey(input.ReviewSequence, input.CandidateIndex), sequence)
	}
	if event.Proposal != nil {
		index.proposalCount++
		index.remember("proposal", event.Proposal.RequestID, sequence)
		index.remember("proposal_source", strconv.FormatUint(event.Proposal.SourceSequence, 10), sequence)
		if event.Kind == "proposal_recorded" {
			index.selectEvent("proposal", sequence)
		}
	}
	if event.SessionLabel != nil {
		index.remember("label", event.SessionLabel.RequestID, sequence)
		if event.Kind == "session_label_changed" {
			index.label = sequence
		}
	}
	if event.Team != nil {
		index.remember("team", event.Team.Request.RequestID, sequence)
	}
	if event.Kind == "model_request" && index.firstModel == 0 {
		index.firstModel = sequence
	}
	if event.Kind == "task_result" && event.TaskResult != nil {
		if index.adopted == nil {
			index.adopted = make(map[RunID]uint64)
		}
		index.adopted[event.TaskResult.Run.ID] = event.TaskResult.Run.Sequence
	}
	if event.Message != nil && event.Message.Role == provider.Assistant && event.Message.Content != "" {
		content := event.Message.Content
		end := len(content)
		index.truncated = end > 64<<10
		if index.truncated {
			end = 64 << 10
			for !utf8.RuneStart(content[end]) {
				end--
			}
		}
		index.output = strings.Clone(content[:end])
	}
	if event.Run != nil && event.Run.State != Running {
		run := *event.Run
		index.terminal = &run
		index.terminalSequence = sequence
		index.terminalOutput, index.terminalTruncated = index.output, index.truncated
	}
	if event.Kind == "message" && event.Message != nil && event.Message.Role == provider.Assistant {
		index.assistant = sequence
		index.activityFinal = 0
		if len(event.Message.ToolCalls) == 0 {
			index.activityFinal = sequence
		}
	}
	switch {
	case event.Kind == "approval_requested" && event.Approval != nil:
		if index.activityPending == nil {
			index.activityPending = make(map[string]uint64)
		}
		index.activityPending["approval:"+event.Approval.ID] = sequence
	case event.Kind == "question_requested" && event.Question != nil:
		if index.activityPending == nil {
			index.activityPending = make(map[string]uint64)
		}
		index.activityPending["question:"+event.Question.ID] = sequence
	case event.Kind == "approval_decided" && event.ApprovalDecision != nil:
		delete(index.activityPending, "approval:"+event.ApprovalDecision.ApprovalID)
	case event.Kind == "question_answered" && event.Answer != nil:
		delete(index.activityPending, "question:"+event.Answer.QuestionID)
	}
}

func (index *journalIndex) waitReason() string {
	for _, required := range index.questions {
		if required {
			return "required question is waiting for an answer"
		}
	}
	if len(index.questions) != 0 {
		return "question is waiting for an answer"
	}
	if len(index.approvals) != 0 {
		return "action approval is waiting for a decision"
	}
	return "predecessor is running"
}

func (j *journal) receiptLocked(family, id string) (Event, bool, error) {
	sequence := j.index.first(family, id)
	if sequence == 0 {
		return Event{}, false, nil
	}
	event, err := j.eventLocked(sequence)
	return event, true, err
}

func LookupMutation(e *Engine, key string) (Event, bool, error) {
	return lookupReceipt(e, "mutation", key)
}
func LookupGate(e *Engine, id string, question bool) (Event, bool, error) {
	family := "approval_request"
	if question {
		family = "question_request"
	}
	return lookupReceipt(e, family, id)
}
func lookupReceipt(e *Engine, family, key string) (Event, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, active := range e.runs {
		j := active.journal
		j.mu.Lock()
		event, found, err := j.receiptLocked(family, key)
		j.mu.Unlock()
		if found || err != nil {
			return event, found, err
		}
	}
	return Event{}, false, nil
}

type SessionLabelChange = sessions.LabelChange

type SessionLabel struct {
	Workspace string    `json:"workspace"`
	SessionID SessionID `json:"session_id"`
	RootRunID RunID     `json:"root_run_id"`
	Revision  uint64    `json:"revision"`
	Label     string    `json:"label"`
	Record    *Event    `json:"record,omitempty"`
}

func (j *journal) labelViewLocked() (SessionLabel, error) {
	run := j.run
	view := SessionLabel{Workspace: run.Request.Workspace, SessionID: run.SessionID, RootRunID: run.ID}
	if j.index.label != 0 {
		event, err := j.eventLocked(j.index.label)
		if err != nil {
			return SessionLabel{}, err
		}
		view.Label, view.Revision, view.Record = event.SessionLabel.Label, event.Sequence, &event
	}
	return view, nil
}

func (e *Engine) SessionLabels(workspace string) ([]SessionLabel, error) {
	if !sessions.ValidLabelWorkspace(workspace) {
		return nil, ErrInvalid
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	labels := []SessionLabel{}
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if run.ParentRunID == "" && run.SessionIndex == 1 && run.Request.Workspace == workspace {
			active.journal.mu.Lock()
			view, err := active.journal.labelViewLocked()
			active.journal.mu.Unlock()
			if err != nil {
				return nil, err
			}
			labels = append(labels, view)
		}
	}
	sort.Slice(labels, func(i, j int) bool { return labels[i].SessionID < labels[j].SessionID })
	return labels, nil
}

func (e *Engine) ChangeSessionLabel(ctx context.Context, input SessionLabelChange) (Event, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	if err := input.Validate(); err != nil {
		return Event{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Event{}, ErrClosed
	}
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if run.ParentRunID != "" || run.SessionIndex != 1 || run.SessionID != input.SessionID ||
			run.Request.Workspace != input.Workspace {
			continue
		}
		j := active.journal
		j.mu.Lock()
		defer j.mu.Unlock()
		if event, found, err := j.receiptLocked("label", input.RequestID); found {
			if err != nil {
				return Event{}, err
			}
			if *event.SessionLabel != input {
				return Event{}, fmt.Errorf("%w: label request ID reused with different content", ErrConflict)
			}
			return event, nil
		}
		if j.index.label != input.ExpectedRevision {
			return Event{}, fmt.Errorf("%w: session label changed; reread before editing", ErrConflict)
		}
		return j.appendLocked(Event{Kind: "session_label_changed", SessionLabel: &input})
	}
	return Event{}, ErrNotFound
}

func renameConversation(e *Engine, run Run) func(context.Context, string, string) error {
	sum := func(callID string) string {
		digest := sha256.Sum256([]byte(string(run.ID) + "/" + callID))
		return "name-" + hex.EncodeToString(digest[:12])
	}
	return func(ctx context.Context, callID, name string) error {
		requestID := sum(callID)
		for attempt := 0; ; attempt++ {
			labels, err := e.SessionLabels(run.Request.Workspace)
			if err != nil {
				return err
			}
			var revision uint64
			for _, l := range labels {
				if l.SessionID != run.SessionID {
					continue
				}
				if l.Record != nil && l.Record.SessionLabel.RequestID == requestID {
					return nil
				}
				revision = l.Revision
			}
			_, err = e.ChangeSessionLabel(ctx, SessionLabelChange{Workspace: run.Request.Workspace, SessionID: run.SessionID,
				RequestID: requestID, ExpectedRevision: revision, Label: name})
			if errors.Is(err, ErrConflict) && attempt == 0 {
				continue
			}
			return err
		}
	}
}

func FirstRequestTitle(first Event) string {
	r := first.Run
	if first.Sequence != 1 || r == nil || r.ParentRunID != "" || r.Depth != 0 || r.SessionIndex != 1 {
		return ""
	}
	if r.Name != "" {
		return r.Name
	}
	if r.Request.Loop.Version != 1 {
		return ""
	}
	return sessions.DefaultLabel(r.Request.Prompt)
}
