package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/bivlabs/biv/core/internal/execenv"
)

func commandResult(ctxErr, runErr error, receipt CommandReceipt) (string, error) {
	code := 0
	var exitErr *exec.ExitError
	var outcomeErr error
	switch {
	case ctxErr != nil:
		outcomeErr = fmt.Errorf("command interrupted: %w", ctxErr)
	case errors.As(runErr, &exitErr):
		code = exitErr.ExitCode()
	case runErr != nil:
		outcomeErr = fmt.Errorf("launch command: %w", runErr)
	}
	var launchError *execenv.LaunchError
	if ctxErr == nil {
		errors.As(runErr, &launchError)
	}
	if outcomeErr != nil && receipt.CaptureState == "" && launchError == nil && receipt.Outside == nil {
		return "", outcomeErr
	}
	exit := &code
	if outcomeErr != nil {
		exit = receipt.ExitCode
	}
	result, err := json.Marshal(struct {
		ExitCode     *int                  `json:"exit_code"`
		Output       string                `json:"output"`
		Truncated    bool                  `json:"truncated"`
		OutputRef    *CommandOutputRef     `json:"output_ref,omitempty"`
		CaptureState string                `json:"capture_state,omitempty"`
		LaunchError  *execenv.LaunchError  `json:"launch_error,omitempty"`
		Outside      *CommandTargetReceipt `json:"outside,omitempty"`
	}{exit, string(receipt.Output), receipt.DroppedBytes > 0, receipt.OutputRef, receipt.CaptureState, launchError, receipt.Outside})
	if err != nil {
		return "", fmt.Errorf("encode command outcome: %w", err)
	}
	if code != 0 {
		return string(result), fmt.Errorf("command exited with status %d", code)
	}
	return string(result), outcomeErr
}

func finishReceipt(receipt CommandReceipt, cmd *exec.Cmd, ctxErr, runErr error, output []byte, truncated bool, dropped int64) CommandReceipt {
	receipt.FinishedAt = time.Now().UTC()
	started := cmd != nil && cmd.Process != nil
	exited := started && cmd.ProcessState != nil && cmd.ProcessState.Exited()
	if exited {
		code := cmd.ProcessState.ExitCode()
		receipt.ExitCode = &code
	}
	switch {
	case errors.Is(ctxErr, context.DeadlineExceeded):
		receipt.Outcome = CommandOutcomeTimedOut
	case ctxErr != nil:
		receipt.Outcome = CommandOutcomeCancelled
	case !started:
		receipt.Outcome = CommandOutcomeLaunchFailed
	case exited:
		receipt.Outcome = CommandOutcomeExited
	default:
		receipt.Outcome = CommandOutcomeInterrupted
	}
	if !started {
		return receipt
	}
	receipt.Output, receipt.DroppedBytes = output, dropped
	receipt.OutputState = CommandOutputComplete
	if truncated {
		receipt.OutputState = CommandOutputTruncated
	}
	if errors.Is(runErr, exec.ErrWaitDelay) {
		receipt.OutputState = CommandOutputUnavailable
	}
	return receipt
}
