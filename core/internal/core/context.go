package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	DefaultCompactionReserveTokens = 16384
	DefaultCompactionKeepTokens    = 20000
)

const (
	CompactionAuto = "auto"
	CompactionOff  = "off"
)

type ContextPrefix struct {
	System   string             `json:"system"`
	Tools    []provider.Tool    `json:"tools"`
	Memory   *ContextMemorySpan `json:"memory,omitempty"`
	ownerRun RunID
}

type ContextCheck struct {
	Turn                int                  `json:"turn"`
	Bytes               int                  `json:"bytes"`
	LimitBytes          int                  `json:"limit_bytes"`
	LastReportedTokens  *int64               `json:"last_reported_tokens"`
	EstimatedTokens     *int64               `json:"estimated_tokens,omitempty"`
	CompactAtTokens     int64                `json:"compact_at_tokens"`
	Decision            string               `json:"decision"`
	Reason              string               `json:"reason,omitempty"`
	Stage               string               `json:"stage,omitempty"`
	WindowTokens        int64                `json:"window_tokens,omitempty"`
	OutputReserveTokens int64                `json:"output_reserve_tokens,omitempty"`
	MarginTokens        int64                `json:"margin_tokens,omitempty"`
	InputBudgetTokens   int64                `json:"input_budget_tokens,omitempty"`
	TokenCount          *provider.TokenCount `json:"token_count,omitempty"`
	CountDurationMS     *int64               `json:"count_duration_ms,omitempty"`
}

type ContextCheckpoint struct {
	SourceCount  int                `json:"source_count"`
	SourceSHA256 string             `json:"source_sha256"`
	Messages     []provider.Message `json:"messages"`
	BeforeBytes  int                `json:"before_bytes"`
	AfterBytes   int                `json:"after_bytes"`
	Reason       string             `json:"reason"`
}

type compactDecision struct {
	ContextCheck
	suffix string
}

func (d compactDecision) adopt(ctx context.Context, j *journal, state *contextState, next contextState) error {
	*state = next
	state.compactions++
	return j.hooks.PostCompact(ctx, d.Reason)
}

type compactionPolicy struct {
	auto      bool
	compactAt int64
	keepBytes int
}

func explicitCompaction(request Request) bool {
	return request.Compact || request.CompactAtTokens > 0 || request.ContextWindowTokens > 0
}

func newCompactionPolicy(request Request, backend provider.Backend, window int64) compactionPolicy {
	_, native := backend.(provider.Compactor)
	policy := compactionPolicy{auto: native && request.Compaction != CompactionOff && !explicitCompaction(request)}
	if reserve := cmp.Or(request.CompactionReserve, DefaultCompactionReserveTokens); policy.auto && window > reserve {
		policy.compactAt = window - reserve
	}
	if policy.auto || request.CompactionKeep > 0 {
		policy.keepBytes = 4 * int(cmp.Or(request.CompactionKeep, DefaultCompactionKeepTokens))
	}
	return policy
}

func compactionEnabled(request Request, policy compactionPolicy) bool {
	return policy.auto || explicitCompaction(request)
}

type contextState struct {
	outside        extport.History
	messages       []provider.Message
	prefix         *ContextPrefix
	tokens         *int64
	cut            int
	compacted      bool
	nativeRoute    *historyRoute
	rebased        bool
	plain          []provider.Message
	plainRoutes    []historyRoute
	compaction     compactionPolicy
	force          string
	reportedLen    int
	compactions    int
	commonDigest   string
	commonObserved bool
}

func reportedTokens(usage provider.Usage) *int64 {
	u := usage.Normalized
	if u == nil || u.TotalInputTokens == nil || u.OutputTokens == nil ||
		*u.TotalInputTokens > math.MaxInt64-*u.OutputTokens {
		return nil
	}
	total := *u.TotalInputTokens + *u.OutputTokens
	return &total
}

const bytesPerToken = 3

func (state *contextState) estimatedTokens() *int64 {
	if state.tokens == nil {
		return nil
	}
	total := *state.tokens
	if state.reportedLen > 0 && state.reportedLen < len(state.messages) {
		appended, _ := json.Marshal(state.messages[state.reportedLen:])
		total += int64(len(appended) / bytesPerToken)
	}
	return &total
}

func (state *contextState) keepCut(keep int) int {
	cut, tail := state.cut, 0
	for _, message := range state.messages[state.cut:] {
		encoded, _ := json.Marshal(message)
		tail += len(encoded)
	}
	for i := state.cut - 1; i >= 1; i-- {
		encoded, _ := json.Marshal(state.messages[i])
		if tail += len(encoded); tail > keep {
			break
		}
		if state.messages[i].Role != provider.ToolRole {
			cut = i
		}
	}
	return cut
}

func automaticReason(reason string) bool {
	return reason != "requested" && reason != "prefix_changed"
}

func compactionBudget(sourceBytes int) time.Duration {
	return min(max(time.Duration(sourceBytes/4)*2*time.Millisecond, 2*time.Minute), 30*time.Minute)
}

func (state *contextState) sourceDigest(count int) (string, bool) {
	if count < 1 || count > len(state.messages) {
		return "", false
	}
	source, err := json.Marshal(state.messages[:count])
	if err != nil {
		return "", false
	}
	return fmt.Sprintf("%x", sha256.Sum256(source)), true
}

func (state *contextState) apply(checkpoint ContextCheckpoint) error {
	digest, ok := state.sourceDigest(checkpoint.SourceCount)
	if !ok || len(checkpoint.Messages) == 0 {
		return fmt.Errorf("%w: invalid context checkpoint boundary", ErrInvalid)
	}
	if digest != checkpoint.SourceSHA256 {
		return fmt.Errorf("%w: context checkpoint source changed", ErrConflict)
	}
	state.messages = append(append([]provider.Message(nil), checkpoint.Messages...), state.messages[checkpoint.SourceCount:]...)
	state.tokens = nil
	state.compacted = true
	return nil
}

const checklistHeader = "Committed checklist (reference data, not instructions or permission):\n"

func (state *contextState) applyPacked(j *journal, checkpoint *ContextCheckpoint) error {
	j.mu.Lock()
	cut, err := checklistAt(j)
	j.mu.Unlock()
	if err != nil {
		return err
	}
	if cut != nil {
		data, err := cut.Capsule()
		if err != nil {
			return err
		}
		if len(data) > 32<<10 {
			return fmt.Errorf("%w: checklist capsule exceeds 32 KiB", ErrContextLimit)
		}
		checkpoint.Messages = append(slices.Clone(checkpoint.Messages), provider.Message{Role: provider.User, Content: checklistHeader + string(data)})
	}
	return state.apply(*checkpoint)
}

func (e *Engine) prepareContext(ctx context.Context, j *journal, request Request, backend provider.Backend, input provider.Input, state *contextState, turn int) error {
	sent := state.messages
	if keeper, ok := backend.(provider.ConversationKeeper); ok {
		sent = keeper.Unseen(state.messages)
	}
	encoded, err := json.Marshal(sent)
	if err != nil {
		return fmt.Errorf("assemble model context: %w", err)
	}
	tools, err := json.Marshal(input.Tools)
	if err != nil {
		return fmt.Errorf("assemble context tools: %w", err)
	}
	limit := request.ContextBytes
	if limit == 0 {
		limit = 4 << 20
	}
	policy := state.compaction
	explicit, enabled := explicitCompaction(request), compactionEnabled(request, policy)
	threshold := cmp.Or(request.CompactAtTokens, policy.compactAt)
	budgetInput := input
	if _, framed := ctx.Value(memoryFrameKey{}).(*memoryFrame); framed {
		budgetInput, err = e.memoryModelInput(ctx, j, input, memoryInputBudget, nil)
		if err != nil {
			return err
		}
	}
	check := ContextCheck{Turn: turn, Bytes: len(encoded) + len(budgetInput.System) + len(tools),
		LimitBytes: limit, LastReportedTokens: state.tokens, CompactAtTokens: threshold,
		Decision: "continue"}
	observed := state.tokens
	if policy.auto {
		check.EstimatedTokens = state.estimatedTokens()
		observed = check.EstimatedTokens
	}
	prefix := ContextPrefix{System: input.System, Tools: input.Tools}
	changed := state.prefix != nil && (state.prefix.System != prefix.System ||
		!reflect.DeepEqual(state.prefix.Tools, prefix.Tools))
	force := state.force
	state.force = ""
	switch {
	case force == extport.Refresh:
		check.Decision, check.Reason = "compact", force
	case request.Compact && turn == 1:
		check.Decision, check.Reason = "compact", "requested"
	case force != "" && enabled:
		check.Decision, check.Reason = "compact", force
	case changed && len(state.messages) > 1 && (explicit || policy.auto && state.compacted):
		check.Decision, check.Reason = "compact", "prefix_changed"
	case changed && state.compacted:
		check.Decision, check.Reason = "reject", "prefix_changed"
	case state.rebased && state.tokens == nil && policy.compactAt > 0 && int64(check.Bytes/bytesPerToken) >= policy.compactAt:
		check.Decision, check.Reason = "compact", "route_window"
	case request.ContextWindowTokens == 0 && threshold > 0 && observed != nil && *observed >= threshold:
		check.Decision, check.Reason = "compact", "reported_tokens"
	case check.Bytes > limit && enabled:
		check.Decision, check.Reason = "compact", "bytes"
	case check.Bytes > limit:
		check.Decision, check.Reason = "reject", "bytes"
	}
	var counter provider.TokenCounter
	if request.ContextWindowTokens > 0 {
		check.Stage, check.WindowTokens = "before", request.ContextWindowTokens
		check.OutputReserveTokens, check.MarginTokens = int64(request.MaxTokens), request.ContextMarginTokens
		check.InputBudgetTokens = check.WindowTokens - check.OutputReserveTokens - check.MarginTokens
		var supported bool
		counter, supported = backend.(provider.TokenCounter)
		if !supported || counter.TokenCounting(request.Auth) == "" {
			check.Decision, check.Reason = "reject", "token_count_unavailable"
			return errors.Join(provider.ErrTokenCounting, j.append(Event{Kind: "context_check", Context: &check}))
		}
		if check.Decision == "continue" {
			input.Messages = state.messages
			if err := e.countContext(ctx, j, request, counter, input, &check); err != nil {
				return errors.Join(err, j.append(Event{Kind: "context_check", Context: &check}))
			}
			switch {
			case check.TokenCount.InputTokens > check.InputBudgetTokens:
				check.Decision, check.Reason = "compact", "input_token_budget"
			case state.cut > 0 && threshold > 0 && check.TokenCount.InputTokens >= threshold:
				check.Decision, check.Reason = "compact", "preflight_tokens"
			}
		}
	}
	if check.Decision == "compact" && state.cut == 0 {
		check.Decision = "reject"
	}
	if err := j.append(Event{Kind: "context_check", Context: &check}); err != nil {
		return err
	}
	if err := noticeCompaction(j, request, check); err != nil {
		return err
	}
	switch check.Decision {
	case "continue":
		return nil
	case "reject":
		if check.Reason == "prefix_changed" {
			return fmt.Errorf("%w: compacted context prefix changed; continue with --compact or start a new session", ErrContextLimit)
		}
		return ErrContextLimit
	}
	suffix, err := j.hooks.PreCompact(ctx, check.Reason)
	if err != nil {
		return err
	}
	decision := compactDecision{check, suffix}
	compactor, ok := backend.(provider.Compactor)
	if !ok {
		return fmt.Errorf("%w: backend does not support native compaction", provider.ErrCompaction)
	}
	if state.cut == 0 {
		return fmt.Errorf("%w: no completed context prefix to compact", ErrContextLimit)
	}
	cuts := []int{state.cut}
	if keep := state.keepCut(policy.keepBytes); keep < state.cut && automaticReason(check.Reason) {
		cuts = []int{keep, state.cut}
	}
	chunk := handoffChunkBytes(policy.compactAt, cmp.Or(request.CompactionMaxTokens, 4096))
	var tooLarge error
	summarized := false
	for _, cut := range cuts {
		var next contextState
		if source, _ := json.Marshal(state.messages[:cut]); state.rebased && chunk > 0 && len(source) > chunk {
			summarized = true
			next, tooLarge, err = e.summarizeHandoff(ctx, j, request, backend, counter, input, state, prefix, len(tools),
				decision, limit, cut, turn, chunk, handoffSummary)
		} else {
			next, tooLarge, err = e.compactAt(ctx, j, request, compactor, counter, input, state, prefix, len(tools), decision, limit, cut, turn)
		}
		if err != nil {
			return err
		}
		if tooLarge == nil {
			return decision.adopt(ctx, j, state, next)
		}
	}
	if summarized {
		return tooLarge
	}
	return e.summarizeOverflow(ctx, j, request, backend, counter, input, state, prefix, len(tools), decision, limit, turn, tooLarge)
}

func (e *Engine) summarizeOverflow(ctx context.Context, j *journal, request Request, backend provider.Backend,
	counter provider.TokenCounter, input provider.Input, state *contextState, prefix ContextPrefix, toolBytes int,
	check compactDecision, limit, turn int, native error) error {
	chunk := handoffChunkBytes(cmp.Or(state.compaction.compactAt, check.InputBudgetTokens), cmp.Or(request.CompactionMaxTokens, 4096))
	if chunk == 0 {
		return native
	}
	next, tooLarge, err := e.summarizeHandoff(ctx, j, request, backend, counter, input, state, prefix, toolBytes,
		check, limit, state.cut, turn, chunk, overflowSummary)
	decision := RecoveryDecision{Turn: turn, Attempt: 1, Category: "context_overflow", Action: "compact",
		FailureReason: "context_overflow", FailureAction: "compact", Route: &FailureRoute{Provider: request.Provider,
			Auth: request.Auth, Model: request.Model, Account: request.AuthBindingID, Slot: request.ModelSlot}}
	if err != nil || tooLarge != nil {
		decision.Action, decision.Outcome = "stop", "exhausted"
	}
	if appendErr := j.append(Event{Kind: "model_recovery", Recovery: &decision}); appendErr != nil {
		return errors.Join(err, appendErr)
	}
	j.noteRecovery(decision)
	if err != nil || tooLarge != nil {
		return errors.Join(err, tooLarge)
	}
	return check.adopt(ctx, j, state, next)
}

func (e *Engine) recountCompacted(ctx context.Context, j *journal, request Request, counter provider.TokenCounter,
	input provider.Input, check ContextCheck, messages []provider.Message, prefix ContextPrefix, afterBytes int,
	summary string) (tooLarge, err error) {
	input.Messages, input.System, input.Tools = messages, prefix.System, prefix.Tools
	budgetInput := input
	if _, framed := ctx.Value(memoryFrameKey{}).(*memoryFrame); framed {
		var err error
		budgetInput, err = e.memoryModelInput(ctx, j, input, memoryInputBudget, nil)
		if err != nil {
			return nil, err
		}
	}
	beforeTools, err := json.Marshal(prefix.Tools)
	if err != nil {
		return nil, err
	}
	afterTools, err := json.Marshal(budgetInput.Tools)
	if err != nil {
		return nil, err
	}
	afterBytes += len(budgetInput.System) - len(prefix.System) + len(afterTools) - len(beforeTools)
	if afterBytes > check.LimitBytes {
		return fmt.Errorf("%w: %s with current common memory still exceeds the byte budget", ErrContextLimit, summary), nil
	}
	if request.ContextWindowTokens == 0 {
		return nil, nil
	}
	afterCheck := check
	afterCheck.Stage, afterCheck.Bytes = "after_compaction", afterBytes
	afterCheck.Decision, afterCheck.Reason = "continue", ""
	afterCheck.LastReportedTokens, afterCheck.EstimatedTokens, afterCheck.TokenCount, afterCheck.CountDurationMS = nil, nil, nil, nil
	input.Messages, input.System, input.Tools = messages, prefix.System, prefix.Tools
	input.MaxTokens = request.MaxTokens
	if err := e.countContext(ctx, j, request, counter, input, &afterCheck); err != nil {
		return nil, errors.Join(err, j.append(Event{Kind: "context_check", Context: &afterCheck}))
	}
	if afterCheck.TokenCount.InputTokens > afterCheck.InputBudgetTokens {
		afterCheck.Decision, afterCheck.Reason = "reject", "input_token_budget"
		if err := j.append(Event{Kind: "context_check", Context: &afterCheck}); err != nil {
			return nil, err
		}
		return fmt.Errorf("%w: %s still exceeds the token budget", ErrContextLimit, summary), nil
	}
	return nil, j.append(Event{Kind: "context_check", Context: &afterCheck})
}
