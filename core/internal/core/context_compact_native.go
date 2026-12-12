package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (e *Engine) compactAt(ctx context.Context, j *journal, request Request, compactor provider.Compactor,
	counter provider.TokenCounter, input provider.Input, state *contextState, prefix ContextPrefix, toolBytes int,
	check compactDecision, limit, cut, turn int) (next contextState, tooLarge, err error) {
	source, err := json.Marshal(state.messages[:cut])
	if err != nil {
		return next, nil, fmt.Errorf("assemble compaction source: %w", err)
	}
	input.Messages = state.messages[:cut]
	input.ImageData, err = e.withResultImages(ctx, input)
	if err != nil {
		return next, nil, err
	}
	input.CompactReason, input.CompactMidTurn = check.Reason, turn > 1
	input.WorkDisposition = false
	if state.prefix != nil {
		input.System, input.Tools = state.prefix.System, state.prefix.Tools
	}
	input.MaxTokens = request.CompactionMaxTokens
	if input.MaxTokens == 0 {
		input.MaxTokens = 4096
	}
	run, _ := j.state()
	input.Credential, err = e.credentialsForRequest(ctx, request)
	if err != nil {
		return next, nil, err
	}
	call, release, err := e.admitModel(ctx, j, request, "compaction")
	if err != nil {
		return next, nil, err
	}
	if err := ctx.Err(); err != nil {
		release()
		return next, nil, err
	}
	input, err = e.memoryModelInput(ctx, j, input, memoryInputCompact, state.prefix)
	if err == nil {
		input, err = picturesLocalInput(e, j, input)
	}
	if err != nil {
		release()
		return next, nil, err
	}
	input.System += check.suffix
	if err := e.reserveGoalModelCall(run); err != nil {
		release()
		return next, nil, err
	}
	observation, _, err := memoryObservation(input, ModelRequest{Turn: turn, Cache: input.Cache, Reasoning: input.Reasoning})
	if err != nil {
		release()
		return next, nil, err
	}
	if err := j.append(Event{Kind: "compaction_started", Purpose: "compaction", ModelRequest: &observation}); err != nil {
		release()
		return next, nil, err
	}
	started := time.Now()
	budget := compactionBudget(len(source))
	bounded, cancel := context.WithTimeout(ctx, budget)
	result, compactErr := compactor.Compact(bounded, input)
	expired := ctx.Err() == nil && errors.Is(bounded.Err(), context.DeadlineExceeded)
	cancel()
	e.modelBackoff(call, compactErr)
	release()
	metrics := ModelMetrics{Turn: turn, DurationMS: time.Since(started).Milliseconds(),
		Succeeded: compactErr == nil && ctx.Err() == nil && !expired}
	if err := j.append(Event{Kind: "model_metrics", Purpose: "compaction", ModelMetrics: &metrics}); err != nil {
		return next, nil, err
	}
	if err := j.append(Event{Kind: "usage", Purpose: "compaction", Usage: &result.Usage}); err != nil {
		return next, nil, err
	}
	if ctx.Err() != nil {
		return next, nil, ctx.Err()
	}
	if expired {
		return next, nil, fmt.Errorf("%w: native compaction exceeded its %s time limit", ErrContextLimit, budget)
	}
	if compactErr != nil {
		return next, nil, fmt.Errorf("compact context: %w", compactErr)
	}
	checkpoint := ContextCheckpoint{SourceCount: cut,
		SourceSHA256: fmt.Sprintf("%x", sha256.Sum256(source)), Messages: result.Messages,
		BeforeBytes: check.Bytes, Reason: check.Reason}
	inputs, err := e.checkpointInputs(ctx, j, &checkpoint)
	if err != nil {
		return contextState{}, nil, err
	}
	next = *state
	if err := next.applyPacked(j, &checkpoint); err != nil {
		return contextState{}, nil, err
	}
	next.cut = len(checkpoint.Messages) + state.cut - cut
	after, err := json.Marshal(next.messages)
	if err != nil {
		return contextState{}, nil, fmt.Errorf("assemble compacted context: %w", err)
	}
	checkpoint.AfterBytes = len(after) + len(prefix.System) + toolBytes
	if checkpoint.AfterBytes > limit {
		return contextState{}, fmt.Errorf("%w: native compaction still exceeds the byte budget", ErrContextLimit), nil
	}
	if tooLarge, err := e.recountCompacted(ctx, j, request, counter, input, check.ContextCheck, next.messages, prefix,
		checkpoint.AfterBytes, "native compaction"); err != nil || tooLarge != nil {
		return contextState{}, tooLarge, err
	}
	if err := j.append(Event{Kind: "context_compacted", Checkpoint: &checkpoint}); err != nil {
		return contextState{}, nil, err
	}
	if inputs != nil {
		if err := j.append(Event{Kind: "input_sources", Message: inputs}); err != nil {
			return contextState{}, nil, err
		}
	}
	return next, nil, nil
}
