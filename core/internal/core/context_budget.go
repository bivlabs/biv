package core

import (
	"context"
	"fmt"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (e *Engine) countContext(ctx context.Context, j *journal, request Request, counter provider.TokenCounter, input provider.Input, check *ContextCheck) error {
	var err error
	input.Credential, err = e.credentialsForRequest(ctx, request)
	if err != nil {
		check.Decision, check.Reason = "reject", "token_count_credentials"
		return err
	}
	call, release, err := e.admitModel(ctx, j, request, "token_count")
	if err != nil {
		check.Decision, check.Reason = "reject", "token_count_wait"
		return err
	}
	input, err = e.memoryModelInput(ctx, j, input, memoryInputBudget, nil)
	if err == nil {
		input, err = picturesLocalInput(e, j, input)
	}
	if err != nil {
		release()
		check.Decision, check.Reason = "reject", "memory_control"
		return err
	}
	started := time.Now()
	count, err := counter.CountTokens(ctx, input)
	e.modelBackoff(call, err)
	release()
	duration := time.Since(started).Milliseconds()
	check.CountDurationMS = &duration
	if err != nil {
		check.Decision, check.Reason = "reject", "token_count_failed"
		return fmt.Errorf("count model context: %w", err)
	}
	check.TokenCount = &count
	return nil
}
