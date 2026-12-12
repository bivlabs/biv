package core

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

type Instruction struct {
	RequestID  string       `json:"request_id"`
	Text       string       `json:"text"`
	Images     []images.Ref `json:"images,omitempty"`
	OwnerInput *OwnerInput  `json:"owner_input,omitempty"`
}

type InstructionReceipt struct {
	RunID     RunID  `json:"run_id"`
	RequestID string `json:"request_id"`
	Sequence  uint64 `json:"sequence"`
}

var (
	ErrNotAccepting    = fmt.Errorf("%w: run is no longer accepting instructions", ErrConflict)
	ErrPausedForAnswer = fmt.Errorf("%w: run is no longer accepting instructions", ErrConflict)
)

func notAccepting(run Run, closing bool) error {
	if !closing && (run.State == NeedsAnswer || run.State == AnswerReady) {
		return ErrPausedForAnswer
	}
	return ErrNotAccepting
}

func (e *Engine) Steer(ctx context.Context, id RunID, instruction Instruction) (InstructionReceipt, error) {
	if err := ctx.Err(); err != nil {
		return InstructionReceipt{}, err
	}
	if !safeID.MatchString(instruction.RequestID) || strings.TrimSpace(instruction.Text) == "" && len(instruction.Images) == 0 ||
		len(instruction.Text) > 64<<10 {
		return InstructionReceipt{}, fmt.Errorf("%w: invalid instruction ID or text", ErrInvalid)
	}
	if err := images.ValidateSelection(instruction.Images); err != nil {
		return InstructionReceipt{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err := instruction.OwnerInput.validate(instruction.Text); err != nil {
		return InstructionReceipt{}, err
	}
	instruction.Images = append([]images.Ref(nil), instruction.Images...)
	instruction.OwnerInput = instruction.OwnerInput.clone()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return InstructionReceipt{}, ErrClosed
	}
	active, ok := e.runs[id]
	if !ok {
		return InstructionReceipt{}, ErrNotFound
	}
	if _, err := e.resolveImages(ctx, instruction.Images); err != nil {
		return InstructionReceipt{}, err
	}
	j := active.journal
	return j.enqueueInstruction(instruction, nil, permitFrom(ctx))
}

func (j *journal) enqueueInstruction(instruction Instruction, message *TaskMessage, permits ...*mutationPermit) (InstructionReceipt, error) {
	return j.queueInstruction(instruction, message, "", permits...)
}

func (j *journal) queueInstruction(instruction Instruction, message *TaskMessage, purpose string, permits ...*mutationPermit) (InstructionReceipt, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.loadHooks == nil {
		purpose = ""
	}
	id := j.run.ID
	if event, found, err := j.receiptLocked("instruction", instruction.RequestID); found {
		if err != nil {
			return InstructionReceipt{}, err
		}
		previous := *event.Instruction
		if previous.Text != instruction.Text || !slices.Equal(previous.Images, instruction.Images) ||
			!reflect.DeepEqual(previous.OwnerInput, instruction.OwnerInput) ||
			event.Purpose != purpose || (event.TaskMessage == nil) != (message == nil) ||
			event.TaskMessage != nil && *event.TaskMessage != *message {
			return InstructionReceipt{}, fmt.Errorf("%w: instruction ID reused with different text", ErrConflict)
		}
		return InstructionReceipt{id, instruction.RequestID, event.Sequence}, nil
	}
	if j.run.State != Running || j.saveClosing {
		return InstructionReceipt{}, notAccepting(j.run, j.saveClosing)
	}
	if j.index.instructionBytes+len(instruction.Text) > 1<<20 || len(j.index.pending) >= 64 {
		return InstructionReceipt{}, fmt.Errorf("%w: instruction queue limit reached", ErrConflict)
	}
	var permit *mutationPermit
	if len(permits) > 0 {
		permit = permits[0]
	}
	if _, err := permit.appendLocked(j, Event{Kind: "instruction_queued", Purpose: purpose, Instruction: &instruction, TaskMessage: message,
		Owner: ownerMark(instruction.Text, instruction.OwnerInput)}); err != nil {
		return InstructionReceipt{}, err
	}
	return InstructionReceipt{id, instruction.RequestID, j.run.Sequence}, nil
}

func pendingInstructions(events []Event) []Instruction {
	applied := make(map[string]bool)
	for _, event := range events {
		if event.Kind == "instruction_applied" && event.Instruction != nil {
			applied[event.Instruction.RequestID] = true
		}
		if event.Withdrawal != nil {
			for _, steer := range event.Withdrawal.Steers {
				applied[steer.RequestID] = true
			}
		}
	}
	var pending []Instruction
	for _, event := range events {
		if event.Kind == "instruction_queued" && event.Instruction != nil &&
			!applied[event.Instruction.RequestID] {
			pending = append(pending, *event.Instruction)
		}
	}
	return pending
}

func startHooks(ctx context.Context, j *journal, run Run, history []historyRun, state *contextState) error {
	if j.loadHooks == nil {
		return nil
	}
	set, err := j.loadHooks()
	if err != nil {
		return err
	}
	bound := extport.BindHooks(set, extensionScope(j, run), run.ExecutionPath, run.ParentRunID != "")
	j.mu.Lock()
	j.hooks = bound
	j.mu.Unlock()
	if !j.hooks.Has(hooks.SessionStart) {
		return nil
	}
	for _, prior := range history {
		if prior.run.SessionID == run.SessionID && prior.run.Request.Loop.Version == 1 {
			return nil
		}
	}
	out, err := j.hooks.Fire(ctx, hooks.Input{Event: hooks.SessionStart})
	if err != nil {
		return err
	}
	return appendHookContext(j, &state.messages, out.AdditionalContext)
}

func appendHookContext(j *journal, messages *[]provider.Message, text string) error {
	if text == "" {
		return nil
	}
	msg := provider.Message{Role: provider.User, Content: text}
	if err := j.append(Event{Kind: "hook_context", Message: &msg}); err != nil {
		return err
	}
	*messages = append(*messages, msg)
	return nil
}

func initialPromptHook(ctx context.Context, j *journal, state *contextState, text string) (bool, error) {
	out, err := j.hooks.Fire(ctx, hooks.Input{Event: hooks.UserPromptSubmit, Prompt: text})
	if err != nil {
		return false, err
	}
	if err := appendHookContext(j, &state.messages, out.AdditionalContext); err != nil {
		return false, err
	}
	if out.Decision != hooks.Deny {
		return false, nil
	}
	msg := provider.Message{Role: provider.Assistant, Content: extport.HookReason(out, "The prompt was blocked by a hook.")}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.saveClosing = true
	_, err = j.appendLocked(Event{Kind: "message", Purpose: "hook_blocked_prompt", Message: &msg})
	return true, err
}

func (j *journal) applyInstructions(ctx context.Context) ([]provider.Message, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var messages []provider.Message
	pending := append([]pendingInstruction(nil), j.index.pending...)
	for _, queued := range pending {
		if j.index.withdrawn[queued.id] {
			continue
		}
		event, err := j.eventLocked(queued.sequence)
		if err != nil {
			return nil, err
		}
		instruction := *event.Instruction
		message := provider.Message{Role: provider.User, Content: instruction.Text, Images: instruction.Images}
		origin, err := j.eventLocked(j.index.first("instruction", instruction.RequestID))
		if err != nil {
			return nil, err
		}
		applied := Event{Kind: "instruction_applied", Instruction: &instruction, Message: &message,
			TaskMessage: origin.TaskMessage, Owner: ownerMark(instruction.Text, instruction.OwnerInput)}
		var extra string
		if j.hooks.Has(hooks.UserPromptSubmit) && origin.TaskMessage == nil && !origin.ManifestNudge && origin.Purpose == "" {
			j.mu.Unlock()
			out, err := j.hooks.Fire(ctx, hooks.Input{Event: hooks.UserPromptSubmit, Prompt: instruction.Text})
			j.mu.Lock()
			if err != nil {
				return nil, err
			}
			if j.index.withdrawn[queued.id] {
				continue
			}
			extra = out.AdditionalContext
			if out.Decision == hooks.Deny {
				applied.Owner = nil
				message = provider.Message{Role: provider.User, Content: extport.HookReason(out, "A steer was blocked by a hook.")}
				applied.Purpose = "hook_blocked_steer"
			}
		}
		if _, err := j.appendLocked(applied); err != nil {
			return nil, err
		}
		messages = append(messages, message)
		if extra != "" {
			msg := provider.Message{Role: provider.User, Content: extra}
			if _, err := j.appendLocked(Event{Kind: "hook_context", Message: &msg}); err != nil {
				return nil, err
			}
			messages = append(messages, msg)
		}
	}
	return messages, nil
}

func (j *journal) settle(ctx context.Context, audit *CompletionAudit, verdict *Event) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if len(j.index.pending) != 0 {
		return false, nil
	}
	if err := j.finishSkillSelectionLocked(); err != nil {
		return false, err
	}
	if j.run.Request.Loop.Version == 1 {
		if err := researchNoticeLocked(j); err != nil {
			return false, err
		}
	}
	if verdict != nil {
		if _, err := j.appendLocked(*verdict); err != nil {
			return false, err
		}
		if verdict.Text != "" {
			m := provider.Message{Role: provider.Assistant, Content: verdict.Text}
			if _, err := j.appendLocked(Event{Kind: "message", Message: &m, Purpose: "completion_report"}); err != nil {
				return false, err
			}
		}
	}
	if audit != nil {
		if _, err := j.appendLocked(Event{Kind: "completion_audit", Audit: audit}); err != nil {
			return false, err
		}
	}
	run := j.run
	run.State = Completed
	if _, err := j.appendLocked(Event{Kind: "state", Run: &run}); err != nil {
		return false, err
	}
	return true, nil
}
