package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync/atomic"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/present/plainwords"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

type RecoveryDecision struct {
	Turn     int    `json:"turn"`
	Attempt  int    `json:"attempt"`
	Category string `json:"category"`
	Action   string `json:"action"`
	Status   int    `json:"http_status,omitempty"`
	DelayMS  int64  `json:"delay_ms,omitempty"`

	FailureReason   string                  `json:"failure_reason,omitempty"`
	FailureAction   string                  `json:"failure_action,omitempty"`
	Outcome         string                  `json:"outcome,omitempty"`
	Route           *FailureRoute           `json:"route,omitempty"`
	Phase           string                  `json:"phase,omitempty"`
	ProviderCode    string                  `json:"provider_code,omitempty"`
	RetryAfterMS    int64                   `json:"retry_after_ms,omitempty"`
	ResetAt         *time.Time              `json:"reset_at,omitempty"`
	QuotaUsedPct    *float64                `json:"quota_used_pct,omitempty"`
	RequestID       string                  `json:"provider_request_id,omitempty"`
	ElapsedMS       int64                   `json:"elapsed_ms,omitempty"`
	BytesBeforeFail int64                   `json:"bytes_before_fail,omitempty"`
	DiagnosticRef   string                  `json:"diagnostic_ref,omitempty"`
	Impact          turnpolicy.Impact       `json:"impact,omitempty"`
	NextChoices     []turnpolicy.NextChoice `json:"next_choices,omitempty"`
}

type FailureRoute struct {
	Provider provider.Name     `json:"provider"`
	Auth     provider.AuthMode `json:"auth"`
	Model    string            `json:"model"`
	Account  string            `json:"account,omitempty"`
	Slot     string            `json:"slot,omitempty"`
}

type RecoveredFrom struct {
	FailureReason string `json:"failure_reason"`
	FailureAction string `json:"failure_action"`
	Outcome       string `json:"outcome"`
	Failures      int    `json:"failures"`
}

var diagnosticReasons = []string{"rate_limit_unknown", "bad_request", "unknown", "route_process_failed"}

type credentialRefresher interface {
	Refresh(context.Context, provider.Name, provider.Credential) (provider.Credential, error)
}

var errContextOverflow = errors.New("model context window exceeded")

type generationRetry struct {
	attempt            int
	refreshed, stalled bool
}

type modelTurn struct {
	provider.Turn
	offered map[string]bool
	words   *plainwords.Notes
}

func (e *Engine) generate(ctx context.Context, j *journal, input provider.Input, observation ModelRequest, droppable bool) (modelTurn, error) {
	run, _ := j.state()
	request := run.Request
	backend, err := e.routes.Backend(ctx, request.Provider, request.Auth)
	if err != nil {
		return modelTurn{}, err
	}
	_, ownLogin := backend.(provider.OwnLogin)
	resultImages, err := e.withResultImages(ctx, input)
	if err != nil {
		return modelTurn{}, err
	}
	input.ImageData = resultImages
	refreshed, stalled := false, false
	firstAttempt := 1
	frame, _ := ctx.Value(memoryFrameKey{}).(*memoryFrame)
	if frame != nil && frame.retry != nil {
		firstAttempt, refreshed, stalled = frame.retry.attempt, frame.retry.refreshed, frame.retry.stalled
		frame.retry = nil
	}
	for attempt := firstAttempt; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return modelTurn{}, err
		}
		var err error
		input.Credential, err = e.credentialsForRequest(ctx, request)
		if err != nil {
			return modelTurn{}, err
		}
		if err := ctx.Err(); err != nil {
			return modelTurn{}, err
		}
		call, release, err := e.admitModel(ctx, j, request, "generation")
		if err != nil {
			return modelTurn{}, err
		}
		if err := ctx.Err(); err != nil {
			release()
			return modelTurn{}, err
		}
		callInput, err := e.memoryModelInput(ctx, j, input, memoryInputGenerate, nil)
		if err != nil {
			release()
			if errors.Is(err, errCommonMemoryChanged) && frame != nil {
				frame.retry = &generationRetry{attempt: attempt, refreshed: refreshed, stalled: stalled}
			}
			return modelTurn{}, err
		}
		if callInput, err = picturesLocalInput(e, j, callInput); err == nil {
			err = picturesLocalHeld(j, backend, callInput)
		}
		if err != nil {
			release()
			return modelTurn{}, err
		}
		if err := e.reserveGoalModelCall(run); err != nil {
			release()
			return modelTurn{}, err
		}
		observation.Attempt = attempt
		actual, encoded, err := memoryObservation(callInput, observation)
		if err != nil {
			release()
			return modelTurn{}, err
		}
		if frame != nil {
			actual.CommonMemorySHA256 = frame.callCommon
			actual.PreviousMessagesSHA256, actual.PreviousPrefixRetained, actual.CommonPrefixBytes = "", nil, 0
			actual = actual.withMessages(encoded, frame.previous, callInput.CacheKey)
		}
		if err := j.append(Event{Kind: "model_request", ModelRequest: &actual}); err != nil {
			release()
			return modelTurn{}, err
		}
		if frame != nil {
			frame.state.commonDigest, frame.state.commonObserved = frame.callCommon, true
			frame.commonReset = false
		}
		metrics := ModelMetrics{Turn: observation.Turn, Attempt: attempt}
		started := time.Now()
		emitted := false
		var received atomic.Int64
		var imageStarted atomic.Bool
		callCtx := ctx
		if stalled {
			callCtx = provider.WithStartLimit(ctx, provider.StreamRetryStartLimit)
		}
		progress := newProgressStream(j)
		progress.maskBrowser = maskRun(request)
		callCtx = provider.WithProgress(callCtx, func(update provider.Progress) error {
			if update.Kind == provider.ProgressToolCall && update.Name == "image_generation" {
				imageStarted.Store(true)
			}
			received.Add(int64(len(update.Text)))
			return progress.report(update)
		})
		offered := make(map[string]bool, len(callInput.Tools))
		for _, tool := range callInput.Tools {
			offered[tool.Name] = true
		}
		stopFlush := context.AfterFunc(ctx, func() { j.flush() })
		turn, callErr := backend.Complete(callCtx, callInput, func(text string) error {
			received.Add(int64(len(text)))
			if text != "" {
				emitted = true
				if metrics.FirstTextMS == nil {
					elapsed := time.Since(started).Milliseconds()
					metrics.FirstTextMS = &elapsed
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := progress.flushThinking(); err != nil {
				return err
			}
			return j.stageDelta("text_delta", text)
		})
		stopFlush()
		e.modelBackoff(call, callErr)
		release()
		if err := errors.Join(progress.flushRemaining(), j.flush()); err != nil {
			return modelTurn{}, err
		}
		if err := progress.flushBrowserActs(turn.ToolCalls, (runTools{e, run}).maskedPage(), j.hooks != nil, callErr != nil); err != nil {
			return modelTurn{}, err
		}
		stalled = errors.Is(callErr, provider.ErrStreamIdle)
		callErr = errors.Join(callErr, ctx.Err())
		metrics.DurationMS = time.Since(started).Milliseconds()
		metrics.Succeeded = callErr == nil
		if metrics.Succeeded {
			metrics.Recovered, j.recovering = j.recovering, nil
		}
		if err := j.append(Event{Kind: "model_metrics", ModelMetrics: &metrics}); err != nil {
			return modelTurn{}, err
		}
		if callErr == nil {
			if frame != nil {
				frame.previous = encoded
			}
			var words *plainwords.Notes
			if request.Loop.Version == 1 && turn.Text != "" {
				words, err = prepareReplyWords(ctx, e, j, run, backend, callInput, turn.Text, observation.Turn)
				if err != nil {
					return modelTurn{}, err
				}
			}
			return modelTurn{Turn: turn, offered: offered, words: words}, nil
		}
		report, quotaErr := e.recordQuota(request, provider.QuotaOf(callErr), "failure")
		if quotaErr != nil {
			callErr = errors.Join(callErr, quotaErr)
		}
		if turn.Usage.Known || turn.Usage.Normalized != nil {
			if err := j.append(Event{Kind: "usage", Purpose: "failed_attempt", Usage: &turn.Usage}); err != nil {
				return modelTurn{}, err
			}
		}
		failure := provider.Classify(callErr)
		if run.Attendance == "unattended" && failure.Status == 429 && report.BindingID != "" {
			if w := quota.LimitingWindow([]quota.Status{report}, string(request.Provider), string(request.Auth), request.AuthBindingID, request.Model, e.now()); w != nil && w.UsedPercent >= 100 {
				failure.Reason, failure.Retryable = "plan_window_used", false
				if w.ResetAt != nil {
					failure.ResetAt = *w.ResetAt
				}
			}
		}
		decision := RecoveryDecision{Turn: observation.Turn, Attempt: attempt, Category: failure.Category,
			Action: "stop", Status: failure.Status}
		refresh, canRefresh := e.config.Credentials.(credentialRefresher)
		recoverable := !emitted && !imageStarted.Load() && ctx.Err() == nil
		tree := budgetFrom(ctx)
		maxRetries := request.MaxRetries
		output := emitted || received.Load() != 0 || len(progress.calls) != 0
		uncertain := imageStarted.Load() || len(turn.Hosted) != 0 || failure.Phase == provider.PhaseToolWait
		if failure.Phase == provider.PhaseMidStream && (ownLogin || callInput.ImageGeneration || callInput.WebSearch != nil) {
			uncertain = true
		}
		if tree != nil {
			if tree.serviceRetries {
				maxRetries = turnpolicy.MaxRetries
			}
			uncertain = uncertain || uncertainLoopEffects(e, taskRoot(run))
			recoverable = recoverable && !output && !uncertain
		}
		switch {
		case droppable && failure.StateRejected && recoverable:
			decision.Action = "drop_provider_state"
		case failure.Category == "context_overflow" && recoverable:
			decision.Action = "compact"
		case failure.Refreshable && request.Auth == provider.OAuth && canRefresh && !refreshed && !ownLogin:
			decision.Action = "refresh"
		case failure.Retryable:
			decision.Action = "retry"
		}
		intended, exhausted := decision.Action, false
		if (intended == "refresh" || intended == "retry") && (!recoverable || attempt > maxRetries) {
			decision.Action, exhausted = "stop", recoverable
		}
		if tree != nil && run.Attendance == "unattended" && failure.Reason == "plan_window_used" {
			decision.Action, exhausted = "stop", false
		}
		delay := failure.Delay
		if decision.Action == "retry" && !failure.HasDelay {
			delay = routes.RetryDelay(attempt, e.config.RetryBaseDelay)
		}
		if decision.Action == "retry" {
			if deadline, ok := ctx.Deadline(); delay > routes.MaxRetryDelay || ok && delay >= time.Until(deadline) {
				decision.Action, exhausted = "stop", true
			} else {
				decision.DelayMS = delay.Milliseconds()
			}
		}
		if failure.Reason != "" {
			decision.ElapsedMS = metrics.DurationMS
			if err := e.describeFailure(&decision, failure, run, input, intended, exhausted, received.Load(),
				refreshed || request.Auth != provider.OAuth || !canRefresh || ownLogin); err != nil {
				callErr = errors.Join(callErr, err)
			}
			j.noteRecovery(decision)
		}
		if tree != nil {
			decision.Impact, decision.NextChoices = turnpolicy.Recovery(decision.Action, decision.FailureReason, failure.Retryable, output, uncertain, false)
		}
		if err := j.append(Event{Kind: "model_recovery", Recovery: &decision}); err != nil {
			return modelTurn{}, err
		}
		switch decision.Action {
		case "stop":
			if failure.Code == provider.ClaudeCodeTooOld {
				callErr = fmt.Errorf("the installed Claude Code is too old to run model %q; update it to the latest version and try again: %w", request.Model, callErr)
			} else if failure.Reason == "model_entitlement" && failure.Status != 403 {
				callErr = fmt.Errorf("model %q is not available on this account; pick another with /model: %w", request.Model, callErr)
			}
			return modelTurn{}, &turnFailure{decision: decision, maxTokens: input.MaxTokens, err: callErr}
		case "drop_provider_state":
			return modelTurn{}, errProviderStateRejected
		case "compact":
			return modelTurn{}, &turnFailure{decision: decision, maxTokens: input.MaxTokens, err: errors.Join(errContextOverflow, callErr)}
		case "refresh":
			if _, err := refresh.Refresh(ctx, request.Provider, input.Credential); err != nil {
				return modelTurn{}, err
			}
			refreshed = true
		case "retry":
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return modelTurn{}, ctx.Err()
			case <-timer.C:
			}
		}
	}
}

func prepareReplyWords(ctx context.Context, e *Engine, j *journal, run Run, backend provider.Backend, input provider.Input, text string, round int) (*plainwords.Notes, error) {
	p := plainwords.Policy{Person: make(plainwords.Vocabulary)}
	j.mu.Lock()
	for name := range j.index.loop.files {
		p.Artifact(name)
	}
	j.mu.Unlock()
	ids := p.IDs(text)
	if len(ids) == 0 {
		return nil, nil
	}
	if words, ok := ctx.Value(fileVocabularyKey{}).(plainwords.Vocabulary); ok {
		maps.Copy(p.Person, words)
	}
	if run.ParentRunID == "" && run.Request.Import == nil && run.Request.Goal == nil {
		p.Person.Learn(run.Request.Prompt)
	}
	if err := e.visitInputs(ctx, run, nil, func(src inputSource, body string) {
		if src.Provenance == "owner" || src.Provenance == "user" {
			p.Person.Learn(body)
		}
	}); err != nil {
		return nil, err
	}
	notes := &plainwords.Notes{Known: make(plainwords.Vocabulary)}
	for _, id := range ids {
		if p.Person[id] {
			notes.Known[id] = true
		}
	}
	var recordErr error
	notes.Phrases = p.Prepare(text, func(unknown []string) map[string]string {
		bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		call, release, err := e.admitModel(bounded, j, run.Request, "reply_words")
		if err != nil {
			return nil
		}
		defer release()
		if err := e.reserveGoalModelCall(run); err != nil {
			return nil
		}
		if ok, err := reserveReplyRound(bounded, run.ID, round); !ok || err != nil {
			recordErr = err
			return nil
		}
		words, _ := json.Marshal(struct {
			Choices map[string][]string `json:"choices"`
			Prose   map[string]string   `json:"prose"`
		}{plainwords.Choices(unknown, plainwords.IsKorean(text)), p.Excerpts(text)})
		lang := "English"
		if plainwords.IsKorean(text) {
			lang = "Korean"
		}
		aux := provider.Input{Model: input.Model, Credential: input.Credential, MaxTokens: 512,
			RunID: string(run.ID) + ":words", System: "Return one JSON object mapping each term to its clearest everyday equivalent in " + lang + ". Select exactly one supplied phrase per term. No claims, examples or extra keys.",
			Messages: []provider.Message{{Role: provider.User, Content: string(words)}}}
		if ender, ok := backend.(provider.RunEnder); ok {
			defer ender.EndRun(aux.RunID)
		}
		t, err := backend.Complete(bounded, aux, func(string) error { return bounded.Err() })
		e.modelBackoff(call, err)
		if t.Usage.Known || t.Usage.Normalized != nil {
			recordErr = j.append(Event{Kind: "usage", Purpose: "reply_words", Usage: &t.Usage})
		}
		if t.Quota != nil && recordErr == nil {
			_, recordErr = e.recordQuota(run.Request, t.Quota, "response")
		}
		var phrases map[string]string
		if err != nil || len(t.ToolCalls)+len(t.Hosted) != 0 || len(t.Text) > 16<<10 || json.Unmarshal([]byte(t.Text), &phrases) != nil {
			return nil
		}
		out := make(map[string]string)
		for _, id := range unknown {
			if s := phrases[id]; len(s) > 0 && len(s) <= 200 {
				out[id] = s
			}
		}
		return out
	})
	return notes, recordErr
}

func reserveReplyRound(ctx context.Context, id RunID, round int) (bool, error) {
	b := budgetFrom(ctx)
	if b == nil {
		return ctx.Err() == nil, ctx.Err()
	}
	b.root.mu.Lock()
	defer b.root.mu.Unlock()
	if ctx.Err() != nil {
		return false, nil
	}
	used := b.root.index.recovery.rounds
	if b.limit > 0 && id != b.root.run.ID && used >= b.limit-1 {
		return false, nil
	}
	debit, ok := turnpolicy.NextRound(string(id), round, used, b.limit)
	if !ok {
		return false, nil
	}
	_, err := b.root.appendLocked(Event{Kind: "round_debit", Purpose: "reply_words", RoundDebit: &debit})
	return err == nil, err
}
