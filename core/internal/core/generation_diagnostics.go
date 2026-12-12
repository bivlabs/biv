package core

import (
	"errors"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/diagnostics"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

func (e *Engine) describeFailure(decision *RecoveryDecision, failure provider.Failure, run Run, input provider.Input,
	intended string, exhausted bool, received int64, unrefreshable bool) error {
	request := run.Request
	decision.FailureReason = failure.Reason
	if decision.FailureReason == "auth_expired" && unrefreshable {
		decision.FailureReason = "auth_revoked"
	}
	decision.FailureAction = failureAction(decision.Action, intended, exhausted, decision.FailureReason)
	switch {
	case decision.Action == "stop" && exhausted:
		decision.Outcome = "exhausted"
	case decision.Action == "stop":
		decision.Outcome = "stopped"
	}
	account := request.AuthBindingID
	if account == "" {
		account = input.Credential.BindingID
	}
	decision.Route = &FailureRoute{Provider: request.Provider, Auth: request.Auth, Model: request.Model,
		Account: account, Slot: request.ModelSlot}
	decision.Phase = failure.Phase
	if decision.Phase == "" {
		decision.Phase = provider.PhaseBeforeFirstByte
		if received > 0 {
			decision.Phase = provider.PhaseMidStream
		}
	}
	decision.ProviderCode, decision.RequestID = failure.ProviderCode, failure.RequestID
	if failure.HasDelay {
		decision.RetryAfterMS = failure.Delay.Milliseconds()
	}
	if !failure.ResetAt.IsZero() {
		at := failure.ResetAt.UTC()
		decision.ResetAt = &at
	}
	decision.BytesBeforeFail = received
	statuses, err := e.Quota.List()
	if err != nil && !errors.Is(err, quota.ErrUnreadable) {
		return err
	}
	if left, _ := routes.PlanLeft(statuses, modelroster.Choice{Provider: string(request.Provider), Auth: string(request.Auth)},
		time.Now()); left != nil {
		used := 100 - *left
		decision.QuotaUsedPct = &used
	}
	if !slices.Contains(diagnosticReasons, decision.FailureReason) || len(failure.Body) == 0 || e.Diagnostics == nil {
		return nil
	}
	record, err := e.Diagnostics.Put(diagnostics.Record{RunID: string(run.ID), Turn: decision.Turn, Attempt: decision.Attempt,
		Reason: decision.FailureReason, HTTPStatus: decision.Status, ProviderCode: decision.ProviderCode,
		Provider: string(request.Provider), Auth: string(request.Auth), Model: request.Model}, failure.Body, echoesOf(input))
	if err != nil {
		return err
	}
	decision.DiagnosticRef = record.ID
	return nil
}

func failureAction(action, intended string, exhausted bool, reason string) string {
	if action == "stop" && exhausted {
		action = intended
	}
	switch action {
	case "drop_provider_state":
		return "drop_state"
	case "compact", "refresh":
		return action
	case "retry":
		if slices.Contains([]string{"rate_limit_short", "overloaded", "server_error", "rate_limit_unknown"}, reason) {
			return "wait_retry"
		}
		return "retry"
	}
	return "stop_owner"
}

func echoesOf(input provider.Input) []string {
	echoes := []string{input.System}
	for _, message := range input.Messages {
		echoes = append(echoes, message.Content)
		for _, call := range message.ToolCalls {
			echoes = append(echoes, string(call.Arguments))
		}
	}
	return echoes
}

func (j *journal) noteRecovery(decision RecoveryDecision) {
	if decision.Outcome != "" {
		j.recovering = nil
		return
	}
	failures := 1
	if j.recovering != nil {
		failures += j.recovering.Failures
	}
	j.recovering = &RecoveredFrom{FailureReason: decision.FailureReason, FailureAction: decision.FailureAction,
		Outcome: "recovered", Failures: failures}
}
